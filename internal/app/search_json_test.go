package app

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/store"
)

// captureStdout runs fn and returns what it printed to os.Stdout.
func captureStdout(t *testing.T, fn func() error) []byte {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	if runErr != nil {
		t.Fatal(runErr)
	}
	return out
}

func TestSearchAndViewJSON(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()
	refs := []model.ListingRef{
		{Source: "funda", ID: "1", URL: "https://example.org/1", City: "amstelveen", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
		{Source: "funda", ID: "2", URL: "https://example.org/2", City: "amstelveen", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "1", URL: "https://example.org/1", City: "amstelveen", TransactionType: "rent", PostalCode: "1183AB", Price: 1800, FetchedAt: now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	a := App{DBPath: db}
	var rows []map[string]any
	out := captureStdout(t, func() error {
		return a.Run(ctx, []string{"search", "--postcode", "1181-1189", "--json"})
	})
	if err := json.Unmarshal(out, &rows); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if len(rows) != 1 || rows[0]["id"] != "1" || rows[0]["postal_code"] != "1183AB" || rows[0]["has_details"] != true {
		t.Fatalf("unexpected rows: %v", rows)
	}

	out = captureStdout(t, func() error {
		return a.Run(ctx, []string{"search", "--postcode", "3511", "--json"})
	})
	if string(out) != "[]\n" {
		t.Fatalf("empty result should be [], got %q", out)
	}

	var view map[string]any
	out = captureStdout(t, func() error {
		return a.Run(ctx, []string{"view", "--json", "1"})
	})
	if err := json.Unmarshal(out, &view); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if view["price"] != 1800.0 || view["city"] != "amstelveen" {
		t.Fatalf("unexpected view: %v", view)
	}
}
