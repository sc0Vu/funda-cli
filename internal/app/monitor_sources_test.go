package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// fakeSource is a rent source whose Sync returns one listing per city (or
// fails), recording the cities it was asked for.
type fakeSource struct {
	key        string
	cityScoped bool
	fail       bool
	mu         sync.Mutex
	syncCities []string
}

func (f *fakeSource) Key() string          { return f.key }
func (f *fakeSource) Categories() []string { return []string{"rent"} }
func (f *fakeSource) CityScoped() bool     { return f.cityScoped }

func (f *fakeSource) Sync(_ context.Context, _ string, _ time.Duration, city, _ string) ([]model.ListingRef, error) {
	f.mu.Lock()
	f.syncCities = append(f.syncCities, city)
	f.mu.Unlock()
	if f.fail {
		return nil, errors.New("site redesigned")
	}
	now := time.Now().UTC()
	var refs []model.ListingRef
	for _, c := range []string{"utrecht", "amsterdam"} {
		if city != "" && city != c {
			continue // like Vesteda: a city narrows the result
		}
		refs = append(refs, model.ListingRef{Source: f.key, ID: c + "-1", URL: "https://example.org/" + c, City: c, TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now})
	}
	return refs, nil
}

func (f *fakeSource) Fetch(_ context.Context, _ string, _ time.Duration, r model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	return model.Listing{Source: f.key, ID: r.ID, URL: r.URL, City: r.City, TransactionType: "rent", Price: 1000, Status: "available",
		FetchedAt: time.Now().UTC().Format(time.RFC3339)}, nil, nil
}

func testCheck(t *testing.T, srcs ...*fakeSource) (*store.Store, error) {
	t.Helper()
	var watches strings.Builder
	for _, f := range srcs {
		t.Cleanup(sources.Replace(f))
		watches.WriteString("  - {name: w-" + f.key + ", source: " + f.key + ", cities: [utrecht, amsterdam], category: rent, notify: [tg]}\n")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "monitor.yaml")
	if err := os.WriteFile(path, []byte("providers:\n  tg: {type: telegram}\nwatches:\n"+watches.String()), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := monitor.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, checkCycle(context.Background(), s, c, true)
}

// A nationwide source is synced once, with no city, so every watch city is
// discovered (a Vesteda watch for utrecht and amsterdam used to find only
// utrecht).
func TestCheckSyncsNationwideSourceWithoutCity(t *testing.T) {
	nation := &fakeSource{key: "fakenation"}
	scoped := &fakeSource{key: "fakecity", cityScoped: true}
	s, err := testCheck(t, nation, scoped)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(nation.syncCities, ",") != "" || len(nation.syncCities) != 1 {
		t.Errorf("nationwide source synced with cities %q, want one sync with none", nation.syncCities)
	}
	if strings.Join(scoped.syncCities, ",") != "utrecht,amsterdam" {
		t.Errorf("city-scoped source synced with %q", scoped.syncCities)
	}
	for _, src := range []string{"fakenation", "fakecity"} {
		if items, err := s.Search(context.Background(), store.SearchQuery{Source: src}); err != nil || len(items) != 2 {
			t.Errorf("%s: %d listings stored, want 2 (%v)", src, len(items), err)
		}
	}
}

// One failing source is skipped; the others still sync and refresh. The
// check fails only when every sync failed.
func TestCheckSkipsFailingSource(t *testing.T) {
	bad := &fakeSource{key: "fakebad", fail: true}
	good := &fakeSource{key: "fakegood", cityScoped: true}
	s, err := testCheck(t, bad, good)
	if err != nil {
		t.Fatalf("check failed because one source failed: %v", err)
	}
	if items, _ := s.Search(context.Background(), store.SearchQuery{Source: "fakegood"}); len(items) != 2 {
		t.Errorf("good source: %d listings, want 2", len(items))
	}

	if _, err := testCheck(t, &fakeSource{key: "fakebad2", fail: true}); err == nil || !strings.Contains(err.Error(), "site redesigned") {
		t.Errorf("all sources failed: got %v", err)
	}
}

// status_check checks listings in cities no watch covers, up to its limit,
// skipping listings the cycle already refreshed.
func TestStatusCheck(t *testing.T) {
	ctx := context.Background()
	src := &fakeSource{key: "fakestatus"}
	t.Cleanup(sources.Replace(src))
	s, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UTC()
	var refs []model.ListingRef
	for _, id := range []string{"r1", "r2", "r3"} {
		refs = append(refs, model.ListingRef{Source: "fakestatus", ID: id, URL: "https://example.org/" + id, City: "rotterdam", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now})
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	c := monitor.Config{StatusRefresh: monitor.DefaultStatusRefresh(), StatusCheck: &monitor.StatusCheck{
		Cities: []string{"rotterdam"}, Source: "all", Category: "rent", Limit: 1, OlderThan: "24h"}}
	refreshed := map[string]bool{"fakestatus|r1": true}
	if err := runStatusCheck(ctx, s, c, refreshed); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, id := range []string{"r1", "r2", "r3"} {
		if lc, ok, _ := s.Lifecycle(ctx, "fakestatus", id); ok && lc.Status == "active" {
			checked++
			if id == "r1" {
				t.Error("checked a listing the cycle already refreshed")
			}
		}
	}
	if checked != 1 {
		t.Fatalf("checked %d listings, want 1 (the limit)", checked)
	}
}
