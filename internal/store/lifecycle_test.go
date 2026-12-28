package store

import (
	"context"
	"github.com/sc0vu/funda-cli/internal/model"
	"path/filepath"
	"testing"
	"time"
)

func TestLifecycleRemovalAndReopen(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.UpsertRefs(ctx, []model.ListingRef{{Source: "funda", ID: "123", URL: "https://example.org/123", City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}}); err != nil {
		t.Fatal(err)
	}
	interval := func(string) time.Duration { return time.Hour }
	if err := s.RecordFetchSuccess(ctx, "funda", "123", "available", interval); err != nil {
		t.Fatal(err)
	}
	gen, active, err := s.ActiveGeneration(ctx, "funda", "123")
	if err != nil || !active || gen != 0 {
		t.Fatalf("initial: %d %v %v", gen, active, err)
	}
	if err := s.RecordFetchFailure(ctx, "funda", "123", 404, time.Minute); err != nil {
		t.Fatal(err)
	}
	_, active, err = s.ActiveGeneration(ctx, "funda", "123")
	if err != nil || active {
		t.Fatalf("404 should suppress alert: %v %v", active, err)
	}
	if err := s.RecordFetchFailure(ctx, "funda", "123", 404, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "123", "available", interval); err != nil {
		t.Fatal(err)
	}
	gen, active, err = s.ActiveGeneration(ctx, "funda", "123")
	if err != nil || !active || gen != 1 {
		t.Fatalf("reopened: %d %v %v", gen, active, err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "123", "available", interval); err != nil {
		t.Fatal(err)
	}
	gen, _, _ = s.ActiveGeneration(ctx, "funda", "123")
	if gen != 1 {
		t.Fatalf("duplicate generation: %d", gen)
	}
}

// A reopening is judged against the last confirmed status: an unreadable
// status or one 404 in between does not hide it, and a transient 404 on
// an active listing is no reopening.
func TestLifecycleReopenThroughUnconfirmed(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	var refs []model.ListingRef
	for _, id := range []string{"a", "b", "c"} {
		refs = append(refs, model.ListingRef{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now})
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	interval := func(string) time.Duration { return time.Hour }
	step := func(id string, status string, code int) {
		t.Helper()
		var err error
		if code == 0 {
			err = s.RecordFetchSuccess(ctx, "funda", id, status, interval)
		} else {
			err = s.RecordFetchFailure(ctx, "funda", id, code, time.Minute)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(id string, wantGen int) {
		t.Helper()
		gen, active, err := s.ActiveGeneration(ctx, "funda", id)
		if err != nil || !active || gen != wantGen {
			t.Errorf("%s: generation %d active %v (%v), want %d active", id, gen, active, err, wantGen)
		}
	}
	// active -> unavailable -> unknown -> active
	step("a", "available", 0)
	step("a", "verhuurd", 0)
	step("a", "???", 0)
	step("a", "available", 0)
	want("a", 1)
	// active -> unavailable -> suspected_removed (one 404) -> active
	step("b", "available", 0)
	step("b", "verhuurd", 0)
	step("b", "", 404)
	step("b", "available", 0)
	want("b", 1)
	// active -> suspected_removed -> active: no reopening
	step("c", "available", 0)
	step("c", "", 404)
	step("c", "available", 0)
	want("c", 0)
}

func TestClassifyAvailability(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{{"te huur", "active"}, {"verhuurd", "unavailable"}, {"rented_subject_to_conditions", "under_option"}, {"", "unknown"}} {
		if got := classifyAvailability(tc.raw); got != tc.want {
			t.Errorf("%q: got %q want %q", tc.raw, got, tc.want)
		}
	}
}
