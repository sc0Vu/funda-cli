package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestSearchPagingAndNewFilters(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	for i, price := range []float64{900, 1200, 1500, 1800} {
		id := string(rune('a' + i))
		r := model.ListingRef{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
		if err := s.UpsertRefs(ctx, []model.ListingRef{r}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: id, URL: r.URL, City: "Utrecht", TransactionType: "rent", Price: price, Bedrooms: i + 1}); err != nil {
			t.Fatal(err)
		}
	}
	got := func(q SearchQuery) string {
		t.Helper()
		items, err := s.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, l := range items {
			out += l.ID
		}
		return out
	}
	if g := got(SearchQuery{MinPrice: 1200}); g != "bcd" {
		t.Errorf("min price: %s", g)
	}
	if g := got(SearchQuery{MinBedrooms: 3}); g != "cd" {
		t.Errorf("min bedrooms: %s", g)
	}
	if g := got(SearchQuery{Limit: 2, Offset: 1}); g != "bc" {
		t.Errorf("offset: %s", g)
	}
	if g := got(SearchQuery{Limit: 2, Offset: 4}); g != "" {
		t.Errorf("offset past end: %s", g)
	}

	cities, err := s.Cities(ctx)
	if err != nil || len(cities) != 1 || cities[0] != (CityCount{City: "utrecht", Listings: 4}) {
		t.Fatalf("cities: %+v %v", cities, err)
	}
}

func TestLifecycleAndPriceDrops(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.UpsertRefs(ctx, []model.ListingRef{{Source: "funda", ID: "1", URL: "https://example.org/1", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Lifecycle(ctx, "funda", "1"); err != nil || ok {
		t.Fatalf("unchecked listing: ok=%v err=%v", ok, err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "1", "te huur", func(string) time.Duration { return time.Hour }); err != nil {
		t.Fatal(err)
	}
	lc, ok, err := s.Lifecycle(ctx, "funda", "1")
	if err != nil || !ok || lc.Status != "active" || lc.LastCheckedAt == "" || lc.NextCheckAt == "" {
		t.Fatalf("lifecycle: %+v ok=%v err=%v", lc, ok, err)
	}

	// Drops are recorded through CurrentPriceEvent, as the monitor does.
	for _, price := range []float64{1600, 1500, 1550, 1400} {
		key, err := s.CurrentPriceEvent(ctx, "funda", "1", price)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SavePriceDrop(ctx, "funda", "1", key); err != nil {
			t.Fatal(err)
		}
	}
	drops, err := s.PriceDrops(ctx, "funda", "1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[[2]float64]bool{{1600, 1500}: true, {1550, 1400}: true}
	if len(drops) != 2 {
		t.Fatalf("drops: %+v", drops)
	}
	for _, d := range drops {
		if !want[[2]float64{d.From, d.To}] || d.RecordedAt == "" {
			t.Fatalf("unexpected drop: %+v", d)
		}
	}
}

func TestSearchHidesRemoved(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	interval := func(string) time.Duration { return time.Hour }
	for _, id := range []string{"a", "b", "c"} {
		r := model.ListingRef{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
		if err := s.UpsertRefs(ctx, []model.ListingRef{r}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "a", "available", interval); err != nil {
		t.Fatal(err)
	}
	// b: one 404 is only suspected removal; c: two 404s confirm removal.
	for _, f := range []struct {
		id    string
		times int
	}{{"b", 1}, {"c", 2}} {
		for i := 0; i < f.times; i++ {
			if err := s.RecordFetchFailure(ctx, "funda", f.id, 404, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := func(q SearchQuery) string {
		t.Helper()
		items, err := s.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, l := range items {
			out += l.ID
		}
		return out
	}
	if g := got(SearchQuery{}); g != "ab" {
		t.Errorf("default: %q, want removed c hidden", g)
	}
	if g := got(SearchQuery{Removed: RemovedInclude}); g != "abc" {
		t.Errorf("include removed: %q", g)
	}
	if g := got(SearchQuery{Removed: RemovedOnly}); g != "c" {
		t.Errorf("only removed: %q", g)
	}
	if g := got(SearchQuery{ID: "c"}); g != "c" {
		t.Errorf("lookup by ID: %q, want removed listing found", g)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "c", "available", interval); err != nil {
		t.Fatal(err)
	}
	if g := got(SearchQuery{}); g != "abc" {
		t.Errorf("after reopen: %q", g)
	}
}

// Drops recorded from a page that was not the listing (no address, no
// living area: an MVGM redirect read as "€500"), and drops of half the
// price or more, are parse errors: neither listed nor alerted.
func TestPriceDropsSkipParseErrors(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "junk.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, id := range []string{"junk", "big", "ok"} {
		if err := s.UpsertRefs(ctx, []model.ListingRef{{Source: "mvgm", ID: id, URL: "https://example.org/" + id, City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "mvgm", ID: "junk", Price: 500}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"big", "ok"} {
		if err := s.UpsertListing(ctx, model.Listing{Source: "mvgm", ID: id, Address: "Street 1", Price: 900}); err != nil {
			t.Fatal(err)
		}
	}
	for id, key := range map[string]string{"junk": "932.00-to-500.00", "big": "2000.00-to-900.00", "ok": "1000.00-to-900.00"} {
		if err := s.SavePriceDrop(ctx, "mvgm", id, key); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]int{"junk": 0, "big": 0, "ok": 1} {
		drops, err := s.PriceDrops(ctx, "mvgm", id)
		if err != nil || len(drops) != want {
			t.Errorf("%s: drops %+v err %v, want %d", id, drops, err, want)
		}
	}
	if k, _ := s.LatestPriceDrop(ctx, "mvgm", "junk", 500); k != "" {
		t.Errorf("junk drop alerted: %q", k)
	}
	if k, _ := s.LatestPriceDrop(ctx, "mvgm", "big", 900); k != "" {
		t.Errorf("implausible drop alerted: %q", k)
	}
	if k, _ := s.LatestPriceDrop(ctx, "mvgm", "ok", 900); k != "1000.00-to-900.00" {
		t.Errorf("real drop: %q", k)
	}
	rows, err := s.StatRows(ctx, "mvgm", "rent", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if n := len(r.Drops); (r.ID == "ok") != (n == 1) || n > 1 {
			t.Errorf("stat row %s: drops %+v", r.ID, r.Drops)
		}
	}
}
