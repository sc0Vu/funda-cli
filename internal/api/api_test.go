package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/stats"
	"github.com/sc0vu/funda-cli/internal/store"
)

// newTestServer opens a temporary store with five listings and returns an
// HTTP test server for it.
//
//	funda/1  utrecht   rent 3511AB €1500  60m² 2 bed, rental details, lifecycle, price drop, applied
//	funda/2  utrecht   rent 3584CD €2100  85m² 3 bed
//	mvgm/3   utrecht   rent 3512EF €1200  45m² 1 bed
//	funda/4  amsterdam buy  1011AA €450000 70m² 2 bed
//	funda/5  utrecht   rent (not fetched)
func newTestServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	ref := func(source, id, city, cat string) model.ListingRef {
		return model.ListingRef{Source: source, ID: id, URL: "https://example.org/" + id, City: city, TransactionType: cat, FirstSeenAt: now, LastSeenAt: now}
	}
	refs := []model.ListingRef{
		ref("funda", "1", "utrecht", "rent"), ref("funda", "2", "utrecht", "rent"), ref("mvgm", "3", "utrecht", "rent"),
		ref("funda", "4", "amsterdam", "buy"), ref("funda", "5", "utrecht", "rent"),
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	listing := func(r model.ListingRef, pc string, price, area float64, bed int) model.Listing {
		return model.Listing{Source: r.Source, ID: r.ID, URL: r.URL, City: r.City, TransactionType: r.TransactionType, Address: "Street " + r.ID,
			PostalCode: pc, Price: price, LivingArea: area, Bedrooms: bed, Latitude: 52.09, Longitude: 5.12, Status: "available", FetchedAt: now.Format(time.RFC3339)}
	}
	for _, l := range []model.Listing{
		listing(refs[0], "3511AB", 1500, 60, 2), listing(refs[1], "3584CD", 2100, 85, 3),
		listing(refs[2], "3512EF", 1200, 45, 1), listing(refs[3], "1011AA", 450000, 70, 2),
	} {
		if err := s.UpsertListing(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpsertRentalDetails(ctx, model.RentalDetails{Source: "funda", ListingID: "1", Deposit: 3000, RequiredIncome: 54000}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "1", "available", func(string) time.Duration { return time.Hour }); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePriceDrop(ctx, "funda", "1", "1600.00-to-1500.00"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordApplication(ctx, "funda", "1", now); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(Server{Store: s}.Handler())
	t.Cleanup(ts.Close)
	return ts, s
}

func get(t *testing.T, ts *httptest.Server, path string, wantStatus int, out any) *http.Response {
	t.Helper()
	res, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != wantStatus {
		t.Fatalf("GET %s: status %d, want %d", path, res.StatusCode, wantStatus)
	}
	if out != nil {
		if ct := res.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("GET %s: content type %q", path, ct)
		}
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatalf("GET %s: decode: %v", path, err)
		}
	}
	return res
}

func ids(p ListingPage) string {
	var out []string
	for _, l := range p.Items {
		out = append(out, l.Source+"/"+l.ID)
	}
	return strings.Join(out, ",")
}

func TestListListingsFilters(t *testing.T) {
	ts, _ := newTestServer(t)
	cases := []struct {
		query, want string
	}{
		// Sorted by price, unfetched last.
		{"", "mvgm/3,funda/1,funda/2,funda/4,funda/5"},
		{"?city=Utrecht", "mvgm/3,funda/1,funda/2,funda/5"},
		{"?source=funda&category=rent", "funda/1,funda/2,funda/5"},
		{"?category=koop", "funda/4"},
		{"?postcode=3511-3512", "mvgm/3,funda/1"},
		{"?postcode=3584cd", "funda/2"},
		{"?min_price=1300&max_price=2500", "funda/1,funda/2"},
		{"?min_area=60&min_bedrooms=3", "funda/2"},
		{"?details=fetched&category=rent", "mvgm/3,funda/1,funda/2"},
		{"?details=unfetched", "funda/5"},
		{"?city=rotterdam", ""},
	}
	for _, c := range cases {
		var page ListingPage
		get(t, ts, "/api/v1/listings"+c.query, http.StatusOK, &page)
		if got := ids(page); got != c.want {
			t.Errorf("%q: got %s, want %s", c.query, got, c.want)
		}
		if page.Items == nil {
			t.Errorf("%q: items must be [] not null", c.query)
		}
	}
}

func TestListListingsRemoved(t *testing.T) {
	ts, s := newTestServer(t)
	ctx := context.Background()
	// Two 404s confirm funda/2 as removed.
	for i := 0; i < 2; i++ {
		if err := s.RecordFetchFailure(ctx, "funda", "2", 404, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		query, want string
	}{
		{"?city=utrecht", "mvgm/3,funda/1,funda/5"},
		{"?city=utrecht&removed=include", "mvgm/3,funda/1,funda/2,funda/5"},
		{"?city=utrecht&removed=only", "funda/2"},
	}
	for _, c := range cases {
		var page ListingPage
		get(t, ts, "/api/v1/listings"+c.query, http.StatusOK, &page)
		if got := ids(page); got != c.want {
			t.Errorf("%q: got %s, want %s", c.query, got, c.want)
		}
	}
	// The detail page still finds a removed listing.
	get(t, ts, "/api/v1/listings/funda/2", http.StatusOK, nil)
}

func TestListListingsPaging(t *testing.T) {
	ts, _ := newTestServer(t)
	var seen []string
	offset := 0
	for pages := 0; pages < 10; pages++ {
		var page ListingPage
		get(t, ts, "/api/v1/listings?limit=2&offset="+strconv.Itoa(offset), http.StatusOK, &page)
		if page.Limit != 2 || page.Offset != offset {
			t.Fatalf("page meta: %+v", page)
		}
		seen = append(seen, ids(page))
		if page.NextOffset == nil {
			break
		}
		offset = *page.NextOffset
	}
	if got := strings.Join(seen, "|"); got != "mvgm/3,funda/1|funda/2,funda/4|funda/5" {
		t.Fatalf("pages: %s", got)
	}
}

func TestListListingsBadInput(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, q := range []string{
		"source=nope", "category=castle", "postcode=abc", "min_price=cheap", "max_price=-1",
		"min_bedrooms=1.5", "limit=0x", "limit=501", "offset=-1", "details=maybe",
		"details=unfetched&postcode=3511", "removed=yes",
	} {
		var body map[string]string
		get(t, ts, "/api/v1/listings?"+q, http.StatusBadRequest, &body)
		if body["error"] == "" {
			t.Errorf("%s: no error message", q)
		}
	}
}

func TestGetListing(t *testing.T) {
	ts, _ := newTestServer(t)
	var d ListingDetail
	get(t, ts, "/api/v1/listings/funda/1", http.StatusOK, &d)
	if d.ID != "1" || d.Price != 1500 || d.PostalCode != "3511AB" || !d.HasDetails {
		t.Fatalf("listing: %+v", d.ListingRow)
	}
	if d.RentalDetails == nil || d.RentalDetails.RequiredIncome != 54000 {
		t.Fatalf("rental details: %+v", d.RentalDetails)
	}
	if d.Lifecycle == nil || d.Lifecycle.Status != "active" {
		t.Fatalf("lifecycle: %+v", d.Lifecycle)
	}
	if len(d.PriceDrops) != 1 || d.PriceDrops[0].From != 1600 || d.PriceDrops[0].To != 1500 {
		t.Fatalf("price drops: %+v", d.PriceDrops)
	}
	if d.AppliedAt == "" || d.FirstSeenAt == "" {
		t.Fatalf("applied/first seen missing: %+v", d)
	}

	// A listing without extras still has an empty price_drops list.
	var raw map[string]any
	get(t, ts, "/api/v1/listings/funda/5", http.StatusOK, &raw)
	if drops, ok := raw["price_drops"].([]any); !ok || len(drops) != 0 {
		t.Fatalf("price_drops: %v", raw["price_drops"])
	}
	for _, k := range []string{"rental_details", "lifecycle", "applied_at"} {
		if _, ok := raw[k]; ok {
			t.Errorf("%s should be omitted, got %v", k, raw[k])
		}
	}
	if raw["has_details"] != false {
		t.Errorf("has_details: %v", raw["has_details"])
	}

	get(t, ts, "/api/v1/listings/funda/999", http.StatusNotFound, &raw)
	get(t, ts, "/api/v1/listings/mvgm/1", http.StatusNotFound, &raw)
	get(t, ts, "/api/v1/listings/nope/1", http.StatusNotFound, &raw)
}

func TestSourcesAndCities(t *testing.T) {
	ts, _ := newTestServer(t)
	var srcs []SourceInfo
	get(t, ts, "/api/v1/sources", http.StatusOK, &srcs)
	if len(srcs) != len(sources.Keys()) {
		t.Fatalf("sources: got %d, want %d", len(srcs), len(sources.Keys()))
	}
	for i, k := range sources.Keys() {
		if srcs[i].Key != k || len(srcs[i].Categories) == 0 {
			t.Errorf("source %d: %+v, want key %s", i, srcs[i], k)
		}
	}
	var cities []store.CityCount
	get(t, ts, "/api/v1/cities", http.StatusOK, &cities)
	if len(cities) != 2 || cities[0] != (store.CityCount{City: "utrecht", Listings: 4}) || cities[1] != (store.CityCount{City: "amsterdam", Listings: 1}) {
		t.Fatalf("cities: %+v", cities)
	}
}

func TestUIAndUnknownAPI(t *testing.T) {
	ts, _ := newTestServer(t)
	res := get(t, ts, "/", http.StatusOK, nil)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("index content type: %s", res.Header.Get("Content-Type"))
	}
	if cc := res.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("UI files should revalidate, Cache-Control %q", cc)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("missing CSP: %q", csp)
	}
	for _, p := range []string{"/app.js", "/style.css", "/vendor/leaflet/leaflet.js", "/vendor/leaflet/leaflet.css"} {
		get(t, ts, p, http.StatusOK, nil)
	}
	var body map[string]string
	get(t, ts, "/api/v1/nope", http.StatusNotFound, &body)
	if body["error"] == "" {
		t.Fatal("unknown endpoint should return a JSON error")
	}
	res, err := http.Post(ts.URL+"/api/v1/listings", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST listings: %d", res.StatusCode)
	}
}

// TestHostCheck rejects requests addressed to a foreign host name, as a DNS
// rebinding page would send, and accepts loopback names.
func TestHostCheck(t *testing.T) {
	ts, _ := newTestServer(t)
	try := func(host string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/sources", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	for _, host := range []string{"attacker.example:8787", "attacker.example", "localhost.attacker.example:8787", "127.0.0.1.nip.io:8787"} {
		if res := try(host); res.StatusCode != http.StatusMisdirectedRequest {
			t.Errorf("Host %q: status %d, want 421", host, res.StatusCode)
		}
	}
	for _, host := range []string{"127.0.0.1:8787", "localhost:8787", "LOCALHOST", "[::1]:8787", "127.3.2.1:8787"} {
		if res := try(host); res.StatusCode != http.StatusOK {
			t.Errorf("Host %q: status %d, want 200", host, res.StatusCode)
		}
	}

	srv := Server{AllowedHosts: []string{"192.168.1.5"}}
	if !srv.hostAllowed("192.168.1.5:8787") || srv.hostAllowed("192.168.1.6:8787") || !srv.hostAllowed("::1") {
		t.Fatal("AllowedHosts not applied")
	}
}

func TestStats(t *testing.T) {
	ts, _ := newTestServer(t)
	var rep stats.Report
	get(t, ts, "/api/v1/stats?category=rent&city=utrecht&by=year", http.StatusOK, &rep)
	if rep.By != "year" || rep.Listings != 4 || len(rep.Periods) != 1 || rep.Periods[0].OnMarket != 4 {
		t.Fatalf("report: %+v", rep)
	}
	get(t, ts, "/api/v1/stats?category=rent&postcode=3511", http.StatusOK, &rep)
	if rep.Listings != 1 {
		t.Fatalf("postcode filter: %+v", rep)
	}
	get(t, ts, "/api/v1/stats?category=rent&city=utrecht&segment=postcode", http.StatusOK, &rep)
	if rep.SegmentBy != "postcode" || len(rep.Segments) == 0 {
		t.Fatalf("segments: %+v", rep)
	}
	for _, q := range []string{"segment=price", "segment=colour", "by=week", "from=yesterday", "category=castle", "source=nope", "postcode=abc", "from=2026-12&to=2026-11"} {
		var body map[string]string
		get(t, ts, "/api/v1/stats?"+q, http.StatusBadRequest, &body)
		if body["error"] == "" {
			t.Errorf("%s: no error message", q)
		}
	}
}
