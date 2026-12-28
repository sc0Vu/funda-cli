package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addRef(t *testing.T, s *Store, id string) {
	t.Helper()
	now := time.Now().UTC()
	r := model.ListingRef{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
	if err := s.UpsertRefs(context.Background(), []model.ListingRef{r}); err != nil {
		t.Fatal(err)
	}
}

func addListing(t *testing.T, s *Store, id string, fetched time.Time) {
	t.Helper()
	addRef(t, s, id)
	l := model.Listing{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", Address: "Street " + id, Price: 1000, FetchedAt: fetched.UTC().Format(time.RFC3339)}
	if err := s.UpsertListing(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

func status(t *testing.T, s *Store, id string) (string, int) {
	t.Helper()
	var st string
	var gen int
	if err := s.db.QueryRow(`SELECT availability_status,generation FROM listing_lifecycle WHERE source='funda' AND listing_id=?`, id).Scan(&st, &gen); err != nil {
		t.Fatal(err)
	}
	return st, gen
}

// New references must not starve behind rechecks of known listings.
func TestRefreshCandidatesKeepsRoomForNewRefs(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	due := func(string) time.Duration { return time.Nanosecond }
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("old%02d", i)
		addListing(t, s, id, time.Now())
		if err := s.RecordFetchSuccess(ctx, "funda", id, "available", due); err != nil {
			t.Fatal(err)
		}
	}
	addRef(t, s, "new")
	time.Sleep(1100 * time.Millisecond) // next_check_at has second resolution
	refs, err := s.RefreshCandidates(ctx, "funda", "utrecht", "rent", time.Now().Add(-time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range refs {
		found = found || r.ID == "new"
	}
	if len(refs) != 50 || !found {
		t.Fatalf("got %d candidates, new ref included: %v", len(refs), found)
	}
}

// The staleness cutoff must compare in UTC whatever the caller's zone.
func TestRefreshCandidatesCutoffInLocalZone(t *testing.T) {
	s := openTestStore(t)
	addListing(t, s, "a", time.Now().Add(-30*time.Minute))
	cet := time.FixedZone("CET", 3600)
	refs, err := s.RefreshCandidates(context.Background(), "funda", "utrecht", "rent", time.Now().Add(-time.Hour).In(cet), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 0 {
		t.Fatalf("listing fetched 30m ago is stale for a 1h cutoff in CET: %v", refs)
	}
}

func TestAccessErrorsKeepLifecycleState(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	iv := func(string) time.Duration { return time.Hour }

	// removed stays removed (and hidden) after a 429.
	addListing(t, s, "r", time.Now())
	for _, code := range []int{410, 429} {
		if err := s.RecordFetchFailure(ctx, "funda", "r", code, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := status(t, s, "r"); st != "removed" {
		t.Errorf("removed after 429: %s", st)
	}
	if items, _ := s.Search(ctx, SearchQuery{}); len(items) != 0 {
		t.Errorf("removed listing back in search after 429: %d", len(items))
	}
	// ...and a later reactivation is a new generation.
	if err := s.RecordFetchSuccess(ctx, "funda", "r", "available", iv); err != nil {
		t.Fatal(err)
	}
	if st, gen := status(t, s, "r"); st != "active" || gen != 1 {
		t.Errorf("reopened: %s gen %d", st, gen)
	}

	// 404, 503, 404 confirms removal.
	addListing(t, s, "x", time.Now())
	for _, code := range []int{404, 503, 404} {
		if err := s.RecordFetchFailure(ctx, "funda", "x", code, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := status(t, s, "x"); st != "removed" {
		t.Errorf("404-503-404: %s", st)
	}

	// under offer -> 503 -> available bumps the generation.
	addListing(t, s, "u", time.Now())
	if err := s.RecordFetchSuccess(ctx, "funda", "u", "under_offer", iv); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchFailure(ctx, "funda", "u", 503, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "u", "available", iv); err != nil {
		t.Fatal(err)
	}
	if _, gen := status(t, s, "u"); gen != 1 {
		t.Errorf("under offer -> 503 -> available: gen %d", gen)
	}

	// An active listing becomes unknown, which blocks alerts.
	addListing(t, s, "a", time.Now())
	if err := s.RecordFetchSuccess(ctx, "funda", "a", "available", iv); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchFailure(ctx, "funda", "a", 429, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, active, _ := s.ActiveGeneration(ctx, "funda", "a"); active {
		t.Error("active listing still alerts after a 429")
	}
}

func TestClassifyOnderOptie(t *testing.T) {
	for _, v := range []string{"onder optie", "Under option", "gereserveerd", "inonderhandeling"} {
		if got := classifyAvailability(v); got != "under_option" {
			t.Errorf("%q -> %s", v, got)
		}
	}
}

func TestRepeatedPriceDropIsNewEvent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	addListing(t, s, "p", time.Now())
	if err := s.RecordFetchSuccess(ctx, "funda", "p", "available", func(string) time.Duration { return time.Hour }); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for i, price := range []float64{1000, 900, 1000, 900} {
		if i == 3 {
			time.Sleep(1100 * time.Millisecond) // keys carry unix seconds
		}
		k, err := s.CurrentPriceEvent(ctx, "funda", "p", price)
		if err != nil {
			t.Fatal(err)
		}
		if k != "" {
			keys = append(keys, k)
			if err := s.SavePriceDrop(ctx, "funda", "p", k); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("keys: %v", keys)
	}
	if from, to, ok := ParsePriceDrop(keys[1]); !ok || from != 1000 || to != 900 {
		t.Errorf("parse %q: %v %v %v", keys[1], from, to, ok)
	}
	if drops, err := s.PriceDrops(ctx, "funda", "p"); err != nil || len(drops) != 2 {
		t.Errorf("drops: %+v %v", drops, err)
	}
	if k, _ := s.LatestPriceDrop(ctx, "funda", "p", 900); k != keys[1] {
		t.Errorf("latest drop at current price: %q", k)
	}
	if k, _ := s.LatestPriceDrop(ctx, "funda", "p", 950); k != "" {
		t.Errorf("drop no longer current should be empty: %q", k)
	}
}

func TestTimestampsCompareAsStrings(t *testing.T) {
	a := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	b := a.Add(500 * time.Millisecond)
	if !(ts(a) < ts(b)) || len(ts(a)) != len(ts(b)) {
		t.Fatalf("%s vs %s", ts(a), ts(b))
	}
}

func TestCitiesSkipRemoved(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	addListing(t, s, "a", time.Now())
	addListing(t, s, "b", time.Now())
	for _, code := range []int{410} {
		if err := s.RecordFetchFailure(ctx, "funda", "b", code, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	cities, err := s.Cities(ctx)
	if err != nil || len(cities) != 1 || cities[0].Listings != 1 {
		t.Fatalf("cities: %+v %v", cities, err)
	}
}

func TestOpenApplications(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c"} {
		addListing(t, s, id, time.Now())
		if err := s.RecordApplication(ctx, "funda", id, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// A removed listing no longer holds a slot.
	if err := s.RecordFetchFailure(ctx, "funda", "c", 410, time.Hour); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenApplications(ctx, "funda")
	if err != nil || len(open) != 2 {
		t.Fatalf("open: %+v %v", open, err)
	}
	if ok, err := s.DeleteApplication(ctx, "funda", "a"); !ok || err != nil {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if ok, _ := s.DeleteApplication(ctx, "funda", "a"); ok {
		t.Error("second delete reported a removal")
	}
	if at, _ := s.AppliedAt(ctx, "funda", "a"); at != "" {
		t.Errorf("still applied: %s", at)
	}
	if open, _ := s.OpenApplications(ctx, "mvgm"); len(open) != 0 {
		t.Errorf("other source: %+v", open)
	}
}

// A changed sitemap lastmod is checked before its scheduled recheck, but
// not during the backoff after a failed fetch.
func TestRefreshCandidatesChangedLastmodSkipsTimer(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	iv := func(string) time.Duration { return time.Hour }
	setLastmod := func(v string) {
		t.Helper()
		now := time.Now().UTC()
		r := model.ListingRef{Source: "funda", ID: "a", URL: "https://example.org/a", City: "Utrecht", TransactionType: "rent", LastMod: v, FirstSeenAt: now, LastSeenAt: now}
		if err := s.UpsertRefs(ctx, []model.ListingRef{r}); err != nil {
			t.Fatal(err)
		}
	}
	candidates := func() int {
		t.Helper()
		refs, err := s.RefreshCandidates(ctx, "funda", "utrecht", "rent", time.Now().Add(-time.Hour), 50)
		if err != nil {
			t.Fatal(err)
		}
		return len(refs)
	}
	addListing(t, s, "a", time.Now())
	setLastmod("2026-01-01")
	if err := s.RecordFetchSuccess(ctx, "funda", "a", "available", iv); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkEnrichedLastmod(ctx, "funda", "a", "2026-01-01"); err != nil {
		t.Fatal(err)
	}
	if n := candidates(); n != 0 {
		t.Fatalf("unchanged listing before its recheck: %d candidates", n)
	}
	setLastmod("2026-01-02")
	if n := candidates(); n != 1 {
		t.Fatalf("changed lastmod waited for the timer: %d candidates", n)
	}
	if err := s.RecordFetchFailure(ctx, "funda", "a", 503, time.Hour); err != nil {
		t.Fatal(err)
	}
	if n := candidates(); n != 0 {
		t.Fatalf("changed lastmod ignored the failure backoff: %d candidates", n)
	}
}

// With a limit of 1 a new reference still gets the slot.
func TestRefreshCandidatesLimitOne(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	addListing(t, s, "old", time.Now().Add(-2*time.Hour))
	addRef(t, s, "new")
	refs, err := s.RefreshCandidates(ctx, "funda", "utrecht", "rent", time.Now().Add(-time.Hour), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0].ID != "new" {
		t.Fatalf("limit 1: %v", refs)
	}
}

// The immediate price-drop event applies the replay's checks: a cut of
// half or more, or one read from a page that was not the listing, is no
// event.
func TestCurrentPriceEventRejectsParseErrors(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	iv := func(string) time.Duration { return time.Hour }
	addListing(t, s, "p", time.Now())
	if err := s.RecordFetchSuccess(ctx, "funda", "p", "available", iv); err != nil {
		t.Fatal(err)
	}
	for _, price := range []float64{10000, 1000} {
		if k, err := s.CurrentPriceEvent(ctx, "funda", "p", price); err != nil || k != "" {
			t.Fatalf("price %v: event %q %v", price, k, err)
		}
	}
	// Not the listing: no address, no living area.
	addRef(t, s, "q")
	l := model.Listing{Source: "funda", ID: "q", URL: "https://example.org/q", City: "Utrecht", TransactionType: "rent", Price: 1000, FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := s.UpsertListing(ctx, l); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "q", "available", iv); err != nil {
		t.Fatal(err)
	}
	for _, price := range []float64{1000, 900} {
		if k, err := s.CurrentPriceEvent(ctx, "funda", "q", price); err != nil || k != "" {
			t.Fatalf("unparsed page, price %v: event %q %v", price, k, err)
		}
	}
	if k, err := s.CurrentPriceEvent(ctx, "funda", "p", 900); err != nil || k == "" {
		t.Fatalf("a real cut after a rejected one: %q %v", k, err)
	}
}
