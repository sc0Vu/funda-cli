package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestApplications(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.UpsertRefs(ctx, []model.ListingRef{{Source: "funda", ID: "1", URL: "https://example.org/1", City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "1", URL: "https://example.org/1", City: "Utrecht", Address: "Vaduzdijk 299", TransactionType: "rent", Price: 1450, FetchedAt: now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if at, err := s.AppliedAt(ctx, "funda", "1"); err != nil || at != "" {
		t.Fatalf("before applying: %q, %v", at, err)
	}
	first := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := s.RecordApplication(ctx, "funda", "1", first); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordApplication(ctx, "funda", "1", first.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertRefs(ctx, []model.ListingRef{{Source: "mvgm", ID: "ref-only", URL: "https://example.org/r", City: "Amersfoort", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordApplication(ctx, "mvgm", "ref-only", first.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordApplication(ctx, "mvgm", "gone", first.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if at, err := s.AppliedAt(ctx, "funda", "1"); err != nil || at != "2026-12-10T09:00:00Z" {
		t.Fatalf("AppliedAt keeps the first time: %q, %v", at, err)
	}
	apps, err := s.Applications(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 3 || apps[0].ListingID != "gone" || apps[0].Address != "" || apps[0].URL != "" {
		t.Fatalf("newest first, missing listing allowed: %+v", apps)
	}
	if a := apps[1]; a.ListingID != "ref-only" || a.City != "Amersfoort" || a.URL != "https://example.org/r" {
		t.Fatalf("falls back to the reference: %+v", a)
	}
	if a := apps[2]; a.Address != "Vaduzdijk 299" || a.City != "Utrecht" || a.Price != 1450 || a.URL != "https://example.org/1" {
		t.Fatalf("joined listing: %+v", a)
	}
}
