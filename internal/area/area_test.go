package area

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeServices serves PDOK (search and reverse), the Leefbaarometer WMS
// and the two CBS tables. PDOK knows 3511AB only; the reverse geocoder
// finds an address near every point east of 5° (BU0001), and none west of
// it, where the Leefbaarometer's own neighbourhood layer (BU0002) answers.
// Crime runs from 2025-01 to 2026-11, 10 a month with 1 burglary.
func fakeServices(t *testing.T, failCrime *atomic.Bool) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/pdok", func(w http.ResponseWriter, r *http.Request) {
		var docs []map[string]string
		if strings.Contains(r.URL.Query().Get("q"), "postcode:3511AB") {
			docs = append(docs, map[string]string{"postcode": "3511AB", "centroide_ll": "POINT(5.116 52.095)"})
		}
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"docs": docs}})
	})
	mux.HandleFunc("/reverse", func(w http.ResponseWriter, r *http.Request) {
		lon, _ := strconv.ParseFloat(r.URL.Query().Get("lon"), 64)
		docs := []map[string]any{{"buurtcode": "BU0001", "buurtnaam": "Centrum", "afstand": 12.5}}
		if lon < 5 {
			docs = []map[string]any{{"buurtcode": "BU0009", "buurtnaam": "Far", "afstand": 900.0}}
		}
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"docs": docs}})
	})
	mux.HandleFunc("/lbm", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("query_layers"); got != lbmGridLayer+","+lbmBuurtLyr {
			t.Errorf("LBM query_layers = %q", got)
		}
		fmt.Fprintf(w, `{"features":[
 {"id":"clippedgridscore24.fid-1","properties":{"id":"E1","gemeente":"Utrecht","year":2024,"kscore":7,"konv":3,"kfys":5,"ksoc":6,"kvrz":8,"kwon":4}},
 {"id":"buurtscore24_onv.fid-2","properties":{"code":"BU0002","waarde":-0.1}}]}`)
	})
	mux.HandleFunc("/figures", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("$filter"), "'BU0001'") {
			fmt.Fprint(w, `{"value":[]}`)
			return
		}
		fmt.Fprint(w, `{"value":[{"AantalInwoners_5":2000,"GemiddeldeWOZWaardeVanWoningen_39":450,"HuurwoningenTotaal_48":60}]}`)
	})
	mux.HandleFunc("/crime", func(w http.ResponseWriter, r *http.Request) {
		if failCrime != nil && failCrime.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		var rows []string
		for _, y := range []int{2025, 2026} {
			for m := 1; m <= 12; m++ {
				if y == 2026 && m > 11 {
					break
				}
				p := fmt.Sprintf("%dMM%02d", y, m)
				rows = append(rows, fmt.Sprintf(`{"SoortMisdrijf":"0.0.0 ","Perioden":"%s","GeregistreerdeMisdrijven_1":10}`, p),
					fmt.Sprintf(`{"SoortMisdrijf":"1.1.1 ","Perioden":"%s","GeregistreerdeMisdrijven_1":1}`, p))
			}
		}
		rows = append(rows, `{"SoortMisdrijf":"0.0.0 ","Perioden":"2026JJ00","GeregistreerdeMisdrijven_1":999}`)
		fmt.Fprintf(w, `{"value":[%s]}`, strings.Join(rows, ","))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Client{HTTP: srv.Client(), PDOKURL: srv.URL + "/pdok", PDOKReverseURL: srv.URL + "/reverse", LBMURL: srv.URL + "/lbm",
		CrimeURL: srv.URL + "/crime", FiguresURL: srv.URL + "/figures",
		Now: func() time.Time { return time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC) }}
}

func TestLookupByPostcode(t *testing.T) {
	c := fakeServices(t, nil)
	a, err := c.Lookup(context.Background(), Query{Postcode: "3511 ab"})
	if err != nil {
		t.Fatal(err)
	}
	if !a.Found || a.Latitude != 52.095 || a.Longitude != 5.116 {
		t.Fatalf("location: %+v", a)
	}
	if a.Livability != 7 || a.Safety != 3 || a.Physical != 5 || a.Social != 6 || a.Amenities != 8 || a.Housing != 4 || a.GridCode != "E1" || a.LivabilityYear != 2024 {
		t.Fatalf("livability: %+v", a)
	}
	// The nearby address names the neighbourhood, not the LBM layer.
	if a.BuurtCode != "BU0001" || a.BuurtName != "Centrum" || a.Municipality != "Utrecht" {
		t.Fatalf("neighbourhood: %+v", a)
	}
	if a.Residents != 2000 || a.AvgWOZ != 450000 || a.RentedPct != 60 || a.FiguresYear != 2025 {
		t.Fatalf("figures: %+v", a)
	}
	// The 12 most recent months with data: 2025-12 to 2026-11; the yearly
	// total row is ignored.
	if a.CrimeFrom != "2025-12" || a.CrimeTo != "2026-11" || a.Crimes != 120 || a.Burglaries != 12 {
		t.Fatalf("crime: %+v", a)
	}
	if got := a.CrimesPer1000(); got != 60 {
		t.Fatalf("crimes per 1000 = %v", got)
	}
}

// Far from any address the Leefbaarometer neighbourhood is used; CBS has
// no figures for it, which leaves them zero.
func TestLookupByCoordinatesFallsBackToLBMNeighbourhood(t *testing.T) {
	c := fakeServices(t, nil)
	a, err := c.Lookup(context.Background(), Query{Latitude: 51.9, Longitude: 4.4})
	if err != nil {
		t.Fatal(err)
	}
	if a.BuurtCode != "BU0002" || a.BuurtName != "" || a.Residents != 0 || a.CrimesPer1000() != 0 || a.Crimes != 120 {
		t.Fatalf("fallback: %+v", a)
	}
}

func TestLookupNotFoundAndFailures(t *testing.T) {
	var fail atomic.Bool
	c := fakeServices(t, &fail)
	a, err := c.Lookup(context.Background(), Query{Postcode: "9999ZZ"})
	if err != nil || a.Found {
		t.Fatalf("unknown postcode: %+v %v", a, err)
	}
	if a, err := c.Lookup(context.Background(), Query{}); err != nil || a.Found {
		t.Fatalf("nothing to look up: %+v %v", a, err)
	}
	fail.Store(true)
	// A failing service is an error, so the caller does not cache it.
	if _, err := c.Lookup(context.Background(), Query{Postcode: "3511AB"}); err == nil || !strings.Contains(err.Error(), "cbs crime") {
		t.Fatalf("failing service: %v", err)
	}
}
