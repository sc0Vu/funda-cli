package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestStatusHistory(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ref := model.ListingRef{Source: "funda", ID: "1", URL: "https://example.test/1", City: "utrecht", TransactionType: "rent"}
	if err := s.UpsertRefs(ctx, []model.ListingRef{ref}); err != nil {
		t.Fatal(err)
	}
	iv := func(string) time.Duration { return time.Hour }
	for _, st := range []string{"available", "available", "onder optie"} {
		if err := s.RecordFetchSuccess(ctx, "funda", "1", st, iv); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordFetchFailure(ctx, "funda", "1", 503, time.Hour); err != nil {
		t.Fatal(err)
	}
	rows, err := s.StatRows(ctx, "funda", "rent", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].Events) != 2 || rows[0].Events[0].Status != "active" || rows[0].Events[1].Status != "under_option" {
		t.Fatalf("events: %+v", rows)
	}
	// Checked just now: not a candidate for a day; a never-checked one is.
	ref2 := ref
	ref2.ID, ref2.URL = "2", "https://example.test/2"
	if err := s.UpsertRefs(ctx, []model.ListingRef{ref2}); err != nil {
		t.Fatal(err)
	}
	got, err := s.StatusCandidates(ctx, "all", "Utrecht", "rent", time.Now().Add(-24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "2" {
		t.Fatalf("candidates: %+v", got)
	}
}

func TestStatusHistorySince(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.StatusHistorySince(context.Background())
	s.Close()
	if err != nil || first == "" {
		t.Fatalf("since = %q, %v", first, err)
	}
	s, err = Open(path) // reopening keeps the first start
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if again, _ := s.StatusHistorySince(context.Background()); again != first {
		t.Fatalf("since changed: %q then %q", first, again)
	}
}

// StatRows carries the details the segments and rental costs need, and the
// listing's price drops (a raise or junk key is skipped).
func TestStatRowsDetailsAndDrops(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ref := model.ListingRef{Source: "funda", ID: "1", URL: "https://example.test/1", City: "utrecht", TransactionType: "rent"}
	if err := s.UpsertRefs(ctx, []model.ListingRef{ref}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "1", Address: "Oudegracht 1", Price: 1500, LivingArea: 50, Bedrooms: 2, EnergyLabel: "A++"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertRentalDetails(ctx, model.RentalDetails{Source: "funda", ListingID: "1", ServiceCost: 80, Deposit: 3000, RequiredIncome: 54000}); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"1600.00-to-1500.00", "1500.00-to-1550.00", "junk"} {
		if err := s.SavePriceDrop(ctx, "funda", "1", k); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.StatRows(ctx, "funda", "rent", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows: %+v", rows)
	}
	r := rows[0]
	if r.Bedrooms != 2 || r.EnergyLabel != "A++" || r.ServiceCost != 80 || r.Deposit != 3000 || r.RequiredIncome != 54000 {
		t.Fatalf("details: %+v", r)
	}
	if len(r.Drops) != 1 || r.Drops[0].From != 1600 || r.Drops[0].To != 1500 || r.Drops[0].RecordedAt == "" {
		t.Fatalf("drops: %+v", r.Drops)
	}
}

func TestAreaCache(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok, err := s.Area(ctx, "pc:3511AB"); err != nil || ok {
		t.Fatalf("empty cache: ok=%v err=%v", ok, err)
	}
	in := model.AreaInfo{Key: "pc:3511AB", Found: true, Safety: 3, BuurtCode: "BU0001", Crimes: 12, CheckedAt: "2026-12-28T00:00:00Z"}
	if err := s.SaveArea(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Safety = 4 // replaced, not duplicated
	if err := s.SaveArea(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Area(ctx, "pc:3511AB")
	if err != nil || !ok || got.Safety != 4 || got.BuurtCode != "BU0001" || got.Crimes != 12 || got.Key != "pc:3511AB" {
		t.Fatalf("got %+v ok=%v err=%v", got, ok, err)
	}
	if err := s.SaveArea(ctx, model.AreaInfo{}); err == nil {
		t.Error("saved without key")
	}
}
