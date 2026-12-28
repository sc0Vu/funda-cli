package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/area"
	"github.com/sc0vu/funda-cli/internal/store"
)

// stubAreaServices points the area client at local services: 3511AB
// (east of 5°) has safety 7, 3011AD (west of it) safety 2. It returns
// the number of Leefbaarometer requests made.
func stubAreaServices(t *testing.T) *atomic.Int32 {
	t.Helper()
	var lbmCalls atomic.Int32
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
	mux.HandleFunc("/reverse", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"docs": []map[string]any{{"buurtcode": "BU0001", "buurtnaam": "Centrum", "afstand": 5}}}})
	})
	mux.HandleFunc("/lbm", func(w http.ResponseWriter, r *http.Request) {
		lbmCalls.Add(1)
		minLon, _ := strconv.ParseFloat(strings.Split(r.URL.Query().Get("bbox"), ",")[0], 64)
		safety := 7
		if minLon < 5 {
			safety = 2
		}
		fmt.Fprintf(w, `{"features":[{"id":"clippedgridscore24.fid-1","properties":{"id":"E1","gemeente":"Utrecht","year":2024,"kscore":8,"konv":%d,"kfys":5,"ksoc":5,"kvrz":5,"kwon":5}}]}`, safety)
	})
	mux.HandleFunc("/figures", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"value":[{"AantalInwoners_5":1000,"GemiddeldeWOZWaardeVanWoningen_39":400,"HuurwoningenTotaal_48":50}]}`)
	})
	mux.HandleFunc("/crime", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"value":[{"SoortMisdrijf":"0.0.0 ","Perioden":"2026MM11","GeregistreerdeMisdrijven_1":30},{"SoortMisdrijf":"1.1.1 ","Perioden":"2026MM11","GeregistreerdeMisdrijven_1":2}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	restore := newAreaClient
	newAreaClient = func(time.Duration) *area.Client {
		return &area.Client{HTTP: srv.Client(), PDOKURL: srv.URL + "/pdok", PDOKReverseURL: srv.URL + "/reverse", LBMURL: srv.URL + "/lbm",
			CrimeURL: srv.URL + "/crime", FiguresURL: srv.URL + "/figures"}
	}
	t.Cleanup(func() { newAreaClient = restore })
	return &lbmCalls
}

func TestMonitorMinSafetyFiltersAndShows(t *testing.T) {
	calls := stubAreaServices(t)
	_, sent := floodCheck(t, ", min_safety: 5", 2)
	if len(sent) != 1 {
		t.Fatalf("want one alert (the safe listing), got %d: %q", len(sent), sent)
	}
	want := "🏘 Neighbourhood: safety 7/9 (above average) · livability 8/9 (very good) · 30 crimes per 1,000 residents a year, 2 burglaries · avg WOZ €400k · 50% rented"
	if !strings.Contains(sent[0], "example.org/dry") || !strings.Contains(sent[0], want) {
		t.Fatalf("alert: %s", sent[0])
	}
	// Two postcodes, two lookups; the second cycle reads the cache.
	if n := calls.Load(); n != 2 {
		t.Fatalf("Leefbaarometer calls: %d, want 2", n)
	}
}

func TestMonitorWithoutAreaMakesNoLookups(t *testing.T) {
	calls := stubAreaServices(t)
	_, sent := floodCheck(t, "", 1)
	if len(sent) != 2 || strings.Contains(strings.Join(sent, ""), "Neighbourhood:") {
		t.Fatalf("alerts: %q", sent)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("Leefbaarometer calls: %d, want 0", n)
	}
}

func TestRunAreaPostcode(t *testing.T) {
	calls := stubAreaServices(t)
	s, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	out := string(captureStdout(t, func() error { return runArea(ctx, s, []string{"3511ab"}) }))
	for _, want := range []string{"Location: 3511 AB", "Neighbourhood: Centrum (BU0001), Utrecht", "Safety: 7/9 (above average)",
		"Crime: 30 registered from 2026-11 to 2026-11, 2 home burglaries; 30.0 per 1,000 residents", "avg WOZ €400,000"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// Cached: JSON output makes no new request.
	raw := captureStdout(t, func() error { return runArea(ctx, s, []string{"--json", "3511AB"}) })
	var got struct {
		Safety        int     `json:"safety"`
		CrimesPer1000 float64 `json:"crimes_per_1000"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Safety != 7 || got.CrimesPer1000 != 30 {
		t.Fatalf("json: %s %v", raw, err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("Leefbaarometer calls: %d, want 1", n)
	}
	if err := runArea(ctx, s, nil); err == nil {
		t.Error("no arguments accepted")
	}
}
