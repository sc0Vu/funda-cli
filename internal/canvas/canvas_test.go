package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/client"
	"github.com/sc0vu/funda-cli/internal/model"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseSitemap(t *testing.T) {
	body := readFixture(t, "sitemap.xml")
	got, err := ParseSitemap(body, "")
	if err != nil {
		t.Fatal(err)
	}
	const b = "https://www.canvas-world.com/en/locations/netherlands/"
	want := []string{b + "amsterdam/diemen", b + "amsterdam/amsterdam-bullewijk", b + "utrecht/canvas-utrecht", b + "rotterdam/blaak"}
	var urls []string
	for _, g := range got {
		urls = append(urls, g.URL)
		if g.LastMod == "" {
			t.Errorf("%s: no lastmod", g.URL)
		}
	}
	if !reflect.DeepEqual(urls, want) {
		t.Fatalf("buildings:\n got %v\nwant %v", urls, want)
	}
	if got[0].City != "amsterdam" || got[2].City != "utrecht" {
		t.Errorf("cities: %+v", got)
	}

	for city, n := range map[string]int{"Amsterdam": 2, "utrecht": 1, "groningen": 0} {
		got, err := ParseSitemap(body, city)
		if err != nil || len(got) != n {
			t.Errorf("%s: %d buildings (%v), want %d", city, len(got), err, n)
		}
	}
	if _, err := ParseSitemap([]byte(`<urlset><url><loc>https://www.canvas-world.com/en/</loc></url></urlset>`), ""); err == nil {
		t.Error("sitemap without building pages should fail")
	}
}

func TestParseBuilding(t *testing.T) {
	b := ParseBuilding(readFixture(t, "building.html"))
	if b.Address != "Karspeldreef 14-16" || b.PostalCode != "1101CK" || b.Name != "Canvas Living Amsterdam Bullewijk NH" {
		t.Errorf("building: %+v", b)
	}
	// "1-Bed premium" has no numeric floor plan ID and is skipped.
	want := []Plan{
		{ID: "1112433", Name: "Studio", Area: 25, Price: 932, UnitsAvailable: 4},
		{ID: "1112418", Name: "1-bed", Area: 41, Price: 1306, UnitsAvailable: 40},
		{ID: "1112431", Name: "South House 2 Bedroom", Area: 59, Price: 1306, UnitsAvailable: 0},
	}
	if !reflect.DeepEqual(b.Plans, want) {
		t.Fatalf("plans:\n got %+v\nwant %+v", b.Plans, want)
	}
}

func TestParseBuildingMissingFields(t *testing.T) {
	flight := `"overwriteName":{"value":"Studio"},"floorPlanArea":{"value":""},"price":{"value":"000=0"},"unitsAvailable":{"value":null},"url":"/x/Floor-Plan/1234567/Gallery/1"`
	enc, _ := json.Marshal(flight)
	page := []byte(`<script>self.__next_f.push([1,` + string(enc) + `])</script>`)
	b := ParseBuilding(page)
	want := []Plan{{ID: "1234567", Name: "Studio", UnitsAvailable: -1}}
	if !reflect.DeepEqual(b.Plans, want) {
		t.Fatalf("plans: %+v", b.Plans)
	}
	if len(ParseBuilding([]byte("<html></html>")).Plans) != 0 {
		t.Error("page without data should have no plans")
	}
}

func TestListingFromBuilding(t *testing.T) {
	b := ParseBuilding(readFixture(t, "building.html"))
	ref := func(id string) model.ListingRef {
		return model.ListingRef{Source: Key, ID: id, URL: "https://www.canvas-world.com/en/locations/netherlands/amsterdam/amsterdam-bullewijk#floorplan-" + id, City: "amsterdam", TransactionType: "rent"}
	}
	l, ok := ListingFromBuilding(b, ref("1112418"))
	want := model.Listing{Source: Key, ID: "1112418", URL: ref("1112418").URL, TransactionType: "rent", City: "amsterdam",
		Address: "Karspeldreef 14-16 – 1-bed", PostalCode: "1101CK", Price: 1306, LivingArea: 41, Bedrooms: 1, Status: "available"}
	if !ok || !reflect.DeepEqual(l, want) {
		t.Fatalf("listing:\n got %+v\nwant %+v", l, want)
	}
	if l, _ := ListingFromBuilding(b, ref("1112431")); l.Status != "rented" || l.Bedrooms != 2 {
		t.Errorf("sold-out plan: %+v", l)
	}
	if l, _ := ListingFromBuilding(b, ref("1112433")); l.Bedrooms != 0 {
		t.Errorf("studio bedrooms: %d", l.Bedrooms)
	}
	if _, ok := ListingFromBuilding(b, ref("999")); ok {
		t.Error("unknown floor plan should not be found")
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]float64{"000=1043": 1043, "000=1114.99": 1114.99, "000=0": 0, "": 0, "19.6 - 27.8": 19.6, "41 – 49": 41,
		"000=1,306.50": 1306.5, "000=1.306": 1306, "000=1,306": 1306, "000=1.306,50": 1306.5, "19,6": 19.6, "25 - 27": 25} {
		got := firstNumber(in)
		if in != "" && in[0] == '0' {
			got = planPrice(in)
		}
		if got != want {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
	for name, want := range map[string]int{"1-bed M": 1, "2-bed L": 2, "4-bed Duplex": 4, "1 Bedroom standard": 1, "Studio M": 0, "ONE BEDROOM APARTMENT LOW RISE": 1} {
		if got := bedrooms(name, ""); got != want {
			t.Errorf("bedrooms(%q) = %d, want %d", name, got, want)
		}
	}
}

// flightPage wraps flight data in a server-component script chunk.
func flightPage(flight string) []byte {
	enc, _ := json.Marshal(flight)
	return []byte(`<script>self.__next_f.push([1,` + string(enc) + `])</script>`)
}

// Plan fields must come from the plan's own object, whatever the key order,
// and a trailing manual card must not pick up an unrelated ID.
func TestParseBuildingKeyOrder(t *testing.T) {
	flight := `{"plans":[` +
		`{"url":"/x/Floor-Plan/1111111/Gallery/1","overwriteName":{"value":"Studio"},"floorPlanArea":{"value":"19.6 - 27.8"},"price":{"value":"000=1,043.50"},"unitsAvailable":{"value":2}},` +
		`{"overwriteName":{"value":"1-bed"},"url":"/x/Floor-Plan/2222222/Gallery/1","floorPlanArea":{"value":"41"},"price":{"value":"000=1306"},"unitsAvailable":{"value":0}},` +
		`{"overwriteName":{"value":"Manual card"},"floorPlanArea":{"value":"44"},"url":"/x/Floor-Plan/Manual-card/Gallery/1"}` +
		`]},{"related":{"url":"/y/Floor-Plan/9999999/Gallery/1","note":"a { brace in a string"}}`
	b := ParseBuilding(flightPage(flight))
	want := []Plan{
		{ID: "1111111", Name: "Studio", Area: 19.6, Price: 1043.5, UnitsAvailable: 2},
		{ID: "2222222", Name: "1-bed", Area: 41, Price: 1306, UnitsAvailable: 0},
	}
	if !reflect.DeepEqual(b.Plans, want) {
		t.Fatalf("plans:\n got %+v\nwant %+v", b.Plans, want)
	}
}

func TestParseSitemapCityName(t *testing.T) {
	body := []byte(`<urlset><url><loc>https://www.canvas-world.com/en/locations/netherlands/den-haag/canvas-den-haag</loc></url></urlset>`)
	for city, want := range map[string]string{"": "den haag", "Den Haag ": "den haag", "den-haag": "den-haag"} {
		got, err := ParseSitemap(body, city)
		if err != nil || len(got) != 1 || got[0].City != want {
			t.Errorf("%q: %+v %v, want city %q", city, got, err, want)
		}
	}
}

func TestCollectRefsSkipsFailedBuilding(t *testing.T) {
	ok := flightPage(`{"overwriteName":{"value":"Studio"},"url":"/x/Floor-Plan/1234567/Gallery/1"}`)
	buildings := []Building{{URL: "https://b/one", City: "amsterdam"}, {URL: "https://b/two", City: "amsterdam"}}
	unavailable := &client.HTTPStatusError{Code: http.StatusServiceUnavailable, Status: "503 Service Unavailable"}
	get := func(_ context.Context, u string) ([]byte, error) {
		if u == "https://b/one" {
			return nil, unavailable
		}
		return ok, nil
	}
	refs, err := collectRefs(context.Background(), buildings, get, time.Time{})
	if err != nil || len(refs) != 1 || refs[0].ID != "1234567" || refs[0].URL != "https://b/two#floorplan-1234567" {
		t.Fatalf("one failed building: %+v %v", refs, err)
	}

	allFail := func(context.Context, string) ([]byte, error) { return nil, unavailable }
	_, err = collectRefs(context.Background(), buildings, allFail, time.Time{})
	var he *client.HTTPStatusError
	if !errors.As(err, &he) || he.Code != http.StatusServiceUnavailable {
		t.Errorf("all failed: err = %v, want the HTTP error", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancelling := func(context.Context, string) ([]byte, error) { cancel(); return nil, errors.New("aborted") }
	if _, err := collectRefs(ctx, buildings, cancelling, time.Time{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v, want context.Canceled", err)
	}
}

func TestListingFromPage(t *testing.T) {
	const page = "https://www.canvas-world.com/en/locations/netherlands/amsterdam/amsterdam-bullewijk"
	ref := model.ListingRef{Source: Key, ID: "1112418", URL: page + "#floorplan-1112418", City: "amsterdam"}
	if l, err := listingFromPage(readFixture(t, "building.html"), page, ref); err != nil || l.ID != ref.ID {
		t.Fatalf("listing: %+v %v", l, err)
	}
	var he *client.HTTPStatusError
	gone := ref
	gone.ID = "999"
	if _, err := listingFromPage(readFixture(t, "building.html"), page, gone); !errors.As(err, &he) || he.Code != http.StatusNotFound {
		t.Errorf("missing plan: err = %v, want HTTP 404", err)
	}
	// An interstitial or redesigned page has no plans: unknown, not removed.
	_, err := listingFromPage([]byte("<html><title>Just a moment...</title></html>"), page, ref)
	if err == nil || errors.As(err, &he) || !strings.Contains(err.Error(), "no floor plans") {
		t.Errorf("page without plans: err = %v, want a non-404 error", err)
	}
}
