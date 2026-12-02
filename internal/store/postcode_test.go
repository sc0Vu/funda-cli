package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

func TestSearchByPostcode(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	fetched := now.Format(time.RFC3339)
	var refs []model.ListingRef
	for _, id := range []string{"a", "b", "c", "d"} {
		refs = append(refs, model.ListingRef{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now})
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	for id, pc := range map[string]string{"a": "3511 AB", "b": "3511CD", "c": "3584cs"} {
		if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "Utrecht", TransactionType: "rent", PostalCode: pc, Price: 1000, FetchedAt: fetched}); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(q SearchQuery) map[string]string {
		ls, err := s.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, l := range ls {
			out[l.ID] = l.PostalCode
		}
		return out
	}
	if got := ids(SearchQuery{Postcodes: []string{"3511"}}); len(got) != 2 || got["a"] != "3511AB" || got["b"] != "3511CD" {
		t.Fatalf("3511: %v", got)
	}
	if got := ids(SearchQuery{Postcodes: []string{"3511ab", "3584"}}); len(got) != 2 || got["a"] == "" || got["c"] == "" {
		t.Fatalf("multi: %v", got)
	}
	if got := ids(SearchQuery{City: "utrecht"}); len(got) != 4 {
		t.Fatalf("no postcode filter should include unfetched: %v", got)
	}
	if got := ids(SearchQuery{Postcodes: []string{"3500-3511"}}); len(got) != 2 || got["c"] != "" {
		t.Fatalf("range 3500-3511: %v", got)
	}
	if got := ids(SearchQuery{Postcodes: []string{"3511CA-3584CS"}}); len(got) != 2 || got["b"] == "" || got["c"] == "" {
		t.Fatalf("full range: %v", got)
	}
	if got := ids(SearchQuery{Postcodes: []string{"1012"}}); len(got) != 0 {
		t.Fatalf("1012: %v", got)
	}
}
