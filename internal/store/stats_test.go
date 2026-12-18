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
