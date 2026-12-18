package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/flood"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// floodSource offers two Utrecht rentals: "dry" in 3511AB and "wet" in
// 3011AD.
type floodSource struct{ fakeSource }

func (f *floodSource) Sync(_ context.Context, _ string, _ time.Duration, _, _ string) ([]model.ListingRef, error) {
	now := time.Now().UTC()
	return []model.ListingRef{
		{Source: f.key, ID: "dry", URL: "https://example.org/dry", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
		{Source: f.key, ID: "wet", URL: "https://example.org/wet", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
	}, nil
}

func (f *floodSource) Fetch(_ context.Context, _ string, _ time.Duration, r model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	pc := map[string]string{"dry": "3511AB", "wet": "3011AD"}[r.ID]
	return model.Listing{Source: f.key, ID: r.ID, URL: r.URL, City: r.City, PostalCode: pc, TransactionType: "rent", Price: 1000,
		Status: "available", FetchedAt: time.Now().UTC().Format(time.RFC3339)}, nil, nil
}

// stubFloodServices points the flood client at a local PDOK and LIWO:
// 3511AB stays dry, 3011AD floods 0.64 m in the extremely-low class. It
// returns the number of LIWO requests made.
func stubFloodServices(t *testing.T) *atomic.Int32 {
	t.Helper()
	var liwoCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/pdok", func(w http.ResponseWriter, r *http.Request) {
		points := map[string]string{"3511AB": "POINT(5.116 52.095)", "3011AD": "POINT(4.479 51.922)"}
		var docs []map[string]string
		for pc, pt := range points {
			if strings.Contains(r.URL.Query().Get("q"), pc) {
				docs = append(docs, map[string]string{"postcode": pc, "centroide_ll": pt})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"docs": docs}})
	})
	mux.HandleFunc("/liwo", func(w http.ResponseWriter, r *http.Request) {
		liwoCalls.Add(1)
		minLon, _ := strconv.ParseFloat(strings.Split(r.URL.Query().Get("bbox"), ",")[0], 64)
		last := -9999.0
		if minLon < 5 {
			last = 0.64
		}
		fmt.Fprintf(w, `{"features":[{"properties":{"GRAY_INDEX":-9999}},{"properties":{"GRAY_INDEX":-9999}},{"properties":{"GRAY_INDEX":-9999}},{"properties":{"GRAY_INDEX":-9999}},{"properties":{"GRAY_INDEX":%g}}]}`, last)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	restore := newFloodClient
	newFloodClient = func(time.Duration) *flood.Client {
		return &flood.Client{HTTP: srv.Client(), PDOKURL: srv.URL + "/pdok", LIWOURL: srv.URL + "/liwo", OverstroomikURL: srv.URL + "/ooi"}
	}
	t.Cleanup(func() { newFloodClient = restore })
	return &liwoCalls
}

func floodCheck(t *testing.T, watchExtra string, cycles int) (*store.Store, []string) {
	t.Helper()
	src := &floodSource{fakeSource{key: "fakeflood", cityScoped: true}}
	t.Cleanup(sources.Replace(src))
	var sent []string
	restoreSend := sendNotification
	sendNotification = func(_ context.Context, _ monitor.Provider, msg string) error { sent = append(sent, msg); return nil }
	t.Cleanup(func() { sendNotification = restoreSend })
	dir := t.TempDir()
	path := filepath.Join(dir, "monitor.yaml")
	cfg := "providers:\n  tg: {type: telegram}\nwatches:\n  - {name: w, source: fakeflood, city: utrecht, category: rent, notify: [tg]" + watchExtra + "}\n"
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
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
	for i := 0; i < cycles; i++ {
		if err := checkCycle(context.Background(), s, c, false); err != nil {
			t.Fatal(err)
		}
	}
	return s, sent
}

func TestMonitorMaxFloodDepthFiltersAndShows(t *testing.T) {
	calls := stubFloodServices(t)
	_, sent := floodCheck(t, ", max_flood_depth: 0.5", 2)
	if len(sent) != 1 {
		t.Fatalf("want one alert (the dry listing), got %d: %q", len(sent), sent)
	}
	if !strings.Contains(sent[0], "example.org/dry") || !strings.Contains(sent[0], "🌊 Flood: stays dry") {
		t.Fatalf("alert: %s", sent[0])
	}
	// Two postcodes, two lookups; the second cycle reads the cache.
	if n := calls.Load(); n != 2 {
		t.Fatalf("LIWO calls: %d, want 2", n)
	}
}

func TestMonitorShowFloodKeepsAllMatches(t *testing.T) {
	stubFloodServices(t)
	_, sent := floodCheck(t, ", show_flood: true", 1)
	if len(sent) != 2 {
		t.Fatalf("want two alerts, got %d", len(sent))
	}
	joined := strings.Join(sent, "\n---\n")
	if !strings.Contains(joined, "🌊 Flood: up to 0.6 m if flood defences fail (extremely low probability)") {
		t.Fatalf("alerts: %s", joined)
	}
}

func TestMonitorWithoutFloodMakesNoLookups(t *testing.T) {
	calls := stubFloodServices(t)
	_, sent := floodCheck(t, "", 1)
	if len(sent) != 2 || strings.Contains(strings.Join(sent, ""), "Flood") {
		t.Fatalf("alerts: %q", sent)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("LIWO calls: %d, want 0", n)
	}
}
