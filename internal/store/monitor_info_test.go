package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestNotificationQueries(t *testing.T) {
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
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "1", URL: "https://example.org/1", City: "utrecht", Address: "Street 1", Price: 1500, EnergyLabel: "A+"}); err != nil {
		t.Fatal(err)
	}
	job := func(watch, provider, event string, sendErr error) {
		t.Helper()
		if err := s.QueueJob(ctx, watch, "funda", "1", provider, 0, event, "0"); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.ClaimJob(ctx, watch, "funda", "1", provider, 0, event, "0"); err != nil || !ok {
			t.Fatalf("claim: %v %v", ok, err)
		}
		if err := s.CompleteJob(ctx, watch, "funda", "1", provider, 0, event, "0", sendErr); err != nil {
			t.Fatal(err)
		}
	}
	job("a", "tg", "new_match", nil)
	job("a", "mail", "new_match", errors.New("smtp down"))
	job("b", "tg", "new_match", nil)
	if err := s.QueueJob(ctx, "b", "funda", "1", "tg", 0, "price_drop", "1600.00-to-1500.00"); err != nil {
		t.Fatal(err)
	}

	all, err := s.NotificationJobs(ctx, NotificationQuery{})
	if err != nil || len(all) != 4 {
		t.Fatalf("all: %d %v", len(all), err)
	}
	if all[0].Address != "Street 1" || all[0].Price != 1500 || all[0].EnergyLabel != "A+" || all[0].ListingURL != "https://example.org/1" {
		t.Fatalf("listing join: %+v", all[0])
	}
	failed, err := s.NotificationJobs(ctx, NotificationQuery{Status: "failed"})
	if err != nil || len(failed) != 1 || failed[0].Provider != "mail" || failed[0].LastError != "smtp down" || failed[0].Attempts != 1 {
		t.Fatalf("failed: %+v %v", failed, err)
	}
	page, err := s.NotificationJobs(ctx, NotificationQuery{Watch: "b", Limit: 1, Offset: 1})
	if err != nil || len(page) != 1 || page[0].Watch != "b" {
		t.Fatalf("paged: %+v %v", page, err)
	}

	counts, err := s.NotificationCounts(ctx)
	if err != nil || counts["a"]["sent"] != 1 || counts["a"]["failed"] != 1 || counts["b"]["pending"] != 1 || counts["b"]["sent"] != 1 {
		t.Fatalf("counts: %v %v", counts, err)
	}
	for _, j := range all {
		if _, err := time.Parse(time.RFC3339, j.CreatedAt); err != nil {
			t.Fatalf("created_at %q is not RFC 3339", j.CreatedAt)
		}
	}
	if at, err := s.LastNotified(ctx, "a", "funda", "1"); err != nil || !strings.HasSuffix(at, "Z") {
		t.Fatalf("last notified a: %q %v", at, err)
	}
	if at, err := s.LastNotified(ctx, "c", "funda", "1"); err != nil || at != "" {
		t.Fatalf("last notified c: %q %v", at, err)
	}
}

func TestCurrentCheckLock(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if l, err := s.CurrentCheckLock(ctx); err != nil || l.Held {
		t.Fatalf("free lock: %+v %v", l, err)
	}
	if ok, err := s.AcquireCheckLock(ctx, "me", time.Hour); err != nil || !ok {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	if l, err := s.CurrentCheckLock(ctx); err != nil || !l.Held || l.ExpiresAt == "" {
		t.Fatalf("held lock: %+v %v", l, err)
	}
	if err := s.ReleaseCheckLock(ctx, "me"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AcquireCheckLock(ctx, "old", -time.Minute); err != nil || !ok {
		t.Fatalf("acquire expired: %v %v", ok, err)
	}
	if l, err := s.CurrentCheckLock(ctx); err != nil || l.Held {
		t.Fatalf("expired lock should not count: %+v %v", l, err)
	}
}
