package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/store"
)

// TestServeMatchesSearchJSON checks that the API's listing rows have the
// same fields and values as `funda search --json`, and that serve stops
// when its context ends.
func TestServeMatchesSearchJSON(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	refs := []model.ListingRef{
		{Source: "funda", ID: "1", URL: "https://example.org/1", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
		{Source: "mvgm", ID: "2", URL: "https://example.org/2", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "1", URL: "https://example.org/1", City: "utrecht", TransactionType: "rent",
		PostalCode: "3511AB", Price: 1500, LivingArea: 60, Bedrooms: 2, EnergyLabel: "A", ContactURL: "https://example.org/1/contact", FetchedAt: now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}

	var cli []map[string]any
	out := captureStdout(t, func() error {
		return App{DBPath: db}.Run(ctx, []string{"search", "--city", "utrecht", "--json"})
	})
	if err := json.Unmarshal(out, &cli); err != nil {
		t.Fatal(err)
	}

	srvCtx, cancel := context.WithCancel(ctx)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	urlc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(srvCtx, s, ln, func(u string) { urlc <- u }) }()
	base := <-urlc

	res, err := http.Get(base + "/api/v1/listings?city=utrecht")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	err = json.NewDecoder(res.Body).Decode(&page)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(cli) != 2 || !reflect.DeepEqual(cli, page.Items) {
		t.Fatalf("API rows differ from search --json:\ncli: %v\napi: %v", cli, page.Items)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop after cancel")
	}
}

func TestServeDefaults(t *testing.T) {
	host, _, err := net.SplitHostPort(defaultServeAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatalf("default address %q must be loopback", defaultServeAddr)
	}
	if isLoopback(&net.TCPAddr{IP: net.IPv4zero}) || !isLoopback(&net.TCPAddr{IP: net.IPv6loopback}) {
		t.Fatal("isLoopback misclassifies addresses")
	}
	if err := runServe(context.Background(), nil, []string{"extra"}); err == nil {
		t.Fatal("serve with arguments should fail")
	}
}
