package flood

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeServices serves PDOK, LIWO and overstroomik.nl on one test server.
// PDOK knows 3011AD only; LIWO answers depths; overstroomik needs its
// session cookie and floods 0,5 m except for search "unknown".
func fakeServices(t *testing.T, depths []float64) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/pdok", func(w http.ResponseWriter, r *http.Request) {
		var docs []map[string]string
		if strings.Contains(r.URL.Query().Get("q"), "postcode:3011AD") {
			docs = append(docs, map[string]string{"postcode": "3011AD", "centroide_ll": "POINT(4.479 51.922)"})
		}
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"docs": docs}})
	})
	mux.HandleFunc("/liwo", func(w http.ResponseWriter, r *http.Request) {
		if got := strings.Count(r.URL.Query().Get("query_layers"), "MaximaleWaterdiepte"); got != 5 {
			t.Errorf("LIWO query_layers has %d layers, want 5", got)
		}
		var features []string
		for _, d := range depths {
			features = append(features, fmt.Sprintf(`{"properties":{"GRAY_INDEX":%g}}`, d))
		}
		fmt.Fprintf(w, `{"type":"FeatureCollection","features":[%s]}`, strings.Join(features, ","))
	})
	mux.HandleFunc("/ooi/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sess", Value: "1", Path: "/"})
	})
	mux.HandleFunc("/ooi/nl/location-situation", func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("sess"); err != nil {
			http.Error(w, "no session", http.StatusForbidden)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["searchString"] == "unknown, nowhere" {
			http.Error(w, "error", http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, `"\/nl\/jouw-situatie"`)
	})
	mux.HandleFunc("/ooi/nl/jouw-situatie", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<script type="application/json">{"t":"Je overstroomt maximaal %water_height% meter","n":"Je overstroomt waarschijnlijk niet"}</script>
<h1 class="x"><span>Je overstroomt maximaal </span>
<span class="y">0,5 meter</span></h1>`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Client{HTTP: &http.Client{Timeout: 5 * time.Second}, PDOKURL: srv.URL + "/pdok", LIWOURL: srv.URL + "/liwo", OverstroomikURL: srv.URL + "/ooi"}
}

func TestLookupPostcodeUsesLIWO(t *testing.T) {
	c := fakeServices(t, []float64{-9999, -9999, 1.234, 2.1, 2.37})
	r, err := c.Lookup(context.Background(), Query{Postcode: "3011 ad"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != "liwo" || !r.Found || r.MaxDepth != 2.37 || r.Latitude != 51.922 || r.Longitude != 4.479 {
		t.Fatalf("got %+v", r)
	}
	if want := []float64{0, 0, 1.23, 2.1, 2.37}; fmt.Sprint(r.Depths) != fmt.Sprint(want) {
		t.Fatalf("depths %v, want %v", r.Depths, want)
	}
	if r.Class() != "low" {
		t.Fatalf("class %q", r.Class())
	}
}

func TestLookupUnknownPostcodeFallsBackToOverstroomik(t *testing.T) {
	c := fakeServices(t, nil)
	r, err := c.Lookup(context.Background(), Query{Postcode: "1234AB", Address: "Kerkstraat 1", City: "Utrecht"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != "overstroomik" || !r.Found || r.MaxDepth != 0.5 || len(r.Depths) != 0 {
		t.Fatalf("got %+v", r)
	}
}

func TestLookupNotFoundAnywhere(t *testing.T) {
	c := fakeServices(t, nil)
	r, err := c.Lookup(context.Background(), Query{Postcode: "1234AB", Address: "unknown", City: "nowhere"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Found {
		t.Fatalf("got %+v, want not found", r)
	}
}

func TestLookupLIWOFailureIsAnError(t *testing.T) {
	c := fakeServices(t, []float64{1, 2}) // two layers instead of five
	if _, err := c.Lookup(context.Background(), Query{Postcode: "3011AD"}); err == nil {
		t.Fatal("want error")
	}
}

func TestParseOverstroomik(t *testing.T) {
	templates := `<script>{"a":"Je overstroomt maximaal %water_height% meter","b":"Je overstroomt waarschijnlijk niet"}</script>`
	for _, tc := range []struct {
		page  string
		depth float64
		err   bool
	}{
		{templates + `<h1><span>Je overstroomt maximaal </span><span>1,25 meter</span></h1>`, 1.25, false},
		{templates + `<h1>Je overstroomt waarschijnlijk niet</h1>`, 0, false},
		{templates + `<h1>Hoe hoog komt het water bij jou?</h1>`, 0, true},
	} {
		d, err := parseOverstroomik(tc.page)
		if (err != nil) != tc.err || d != tc.depth {
			t.Errorf("parse(%.40q…) = %v, %v; want %v, err %v", tc.page[len(templates):], d, err, tc.depth, tc.err)
		}
	}
}
