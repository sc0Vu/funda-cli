package housinganywhere

import (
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

var testNow = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func refIDs(refs []model.ListingRef) []string {
	ids := make([]string, 0, len(refs))
	for _, r := range refs {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestSourceMetadata(t *testing.T) {
	s := Source{}
	if s.Key() != "housinganywhere" {
		t.Fatalf("Key = %q", s.Key())
	}
	if !reflect.DeepEqual(s.Categories(), []string{"rent"}) {
		t.Fatalf("Categories = %v", s.Categories())
	}
	if !s.CityScoped() {
		t.Fatal("CityScoped = false, want true")
	}
}

func TestParseSearchCityFilter(t *testing.T) {
	refs, err := ParseSearch(readFixture(t, "search-utrecht.html"), "Utrecht", testNow)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ut1755788", "ut1745103", "ut1756330", "ut1637622"}
	if got := refIDs(refs); !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	wantRef := model.ListingRef{
		Source:          "housinganywhere",
		ID:              "ut1755788",
		URL:             "https://housinganywhere.com/room/ut1755788/nl/Utrecht/oudegracht",
		City:            "utrecht",
		TransactionType: "rent",
		FirstSeenAt:     testNow,
		LastSeenAt:      testNow,
	}
	if !reflect.DeepEqual(refs[0], wantRef) {
		t.Fatalf("ref = %+v, want %+v", refs[0], wantRef)
	}
}

func TestParseSearchAllNLDedupe(t *testing.T) {
	refs, err := ParseSearch(readFixture(t, "search-utrecht.html"), "", testNow)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture repeats ut1680076 and includes a Berlin listing and an
	// entry without a path; both must be dropped.
	want := []string{"ut1680076", "ut1755788", "ut1745103", "ut1746322", "ut1756330", "ut1637622"}
	if got := refIDs(refs); !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for _, r := range refs {
		if !strings.Contains(r.URL, "/nl/") || strings.Contains(r.URL, "?") {
			t.Fatalf("unexpected URL %q", r.URL)
		}
	}
}

func TestParseSearchCityWithSpace(t *testing.T) {
	refs, err := ParseSearch(readFixture(t, "search-utrecht.html"), "de-bilt", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 {
		t.Fatalf("got %d refs, want 1", len(refs))
	}
	if refs[0].URL != "https://housinganywhere.com/room/ut1746322/nl/De%20Bilt/waterweg" || refs[0].City != "de-bilt" {
		t.Fatalf("ref = %+v", refs[0])
	}
}

func TestParseSearchErrors(t *testing.T) {
	cases := map[string][]byte{
		"empty listings": readFixture(t, "search-empty.html"),
		"no hydration":   []byte("<html><body>nothing</body></html>"),
		"challenge":      []byte("<html><head><title>Just a moment...</title></head></html>"),
	}
	for name, body := range cases {
		if _, err := ParseSearch(body, "utrecht", testNow); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestParseDetailApartment(t *testing.T) {
	ref := model.ListingRef{Source: "housinganywhere", ID: "ut1755788", URL: "https://housinganywhere.com/room/ut1755788/nl/Utrecht/oudegracht?utm=x", City: "utrecht", TransactionType: "rent"}
	l, d, err := ParseDetail(readFixture(t, "detail-apartment.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	wantL := model.Listing{
		Source:          "housinganywhere",
		ID:              "ut1755788",
		URL:             "https://housinganywhere.com/room/ut1755788/nl/Utrecht/oudegracht",
		TransactionType: "rent",
		City:            "utrecht",
		Address:         "Oudegracht",
		PostalCode:      "3511AV",
		Price:           2200,
		LivingArea:      72,
		Bedrooms:        0,
		EnergyLabel:     "A+",
		Latitude:        52.0940184,
		Longitude:       5.1170985,
		Status:          "available",
		FetchedAt:       "2026-12-03T10:00:00Z",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Fatalf("listing =\n%+v\nwant\n%+v", l, wantL)
	}
	wantD := &model.RentalDetails{
		Source:        "housinganywhere",
		ListingID:     "ut1755788",
		ServiceCost:   50,
		Deposit:       2200,
		AvailableFrom: "2026-12-02",
		RawConditions: "utilities: included in rent; contract: monthly; minimum stay: 1 month(s); maximum stay: 4 month(s); cancellation: 30d-movein-flexible; deposit policy: classical deposit; other fees: administration-fee €150 (move-in)",
	}
	if !reflect.DeepEqual(d, wantD) {
		t.Fatalf("details =\n%+v\nwant\n%+v", d, wantD)
	}
}

func TestParseDetailRoom(t *testing.T) {
	ref := model.ListingRef{Source: "housinganywhere", ID: "ut1637622", URL: "https://housinganywhere.com/room/ut1637622/nl/Utrecht/vlijtstraat", City: "utrecht"}
	l, d, err := ParseDetail(readFixture(t, "detail-room.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	wantL := model.Listing{
		Source:          "housinganywhere",
		ID:              "ut1637622",
		URL:             "https://housinganywhere.com/room/ut1637622/nl/Utrecht/vlijtstraat",
		TransactionType: "rent",
		City:            "utrecht",
		Address:         "Vlijtstraat",
		PostalCode:      "3513", // the page gives only the 4-digit area
		Price:           1660,
		LivingArea:      10, // private bedroom, not the 50 m² shared home
		Bedrooms:        1,
		Latitude:        52.0954476,
		Longitude:       5.106559,
		Status:          "available",
		FetchedAt:       "2026-12-03T10:00:00Z",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Fatalf("listing =\n%+v\nwant\n%+v", l, wantL)
	}
	wantD := &model.RentalDetails{
		Source:        "housinganywhere",
		ListingID:     "ut1637622",
		Deposit:       134,
		AvailableFrom: "2026-12-02",
		RawConditions: "utilities: included in rent; contract: daily; maximum stay: 3 month(s); cancellation: strict; deposit policy: classical deposit; calendar-month price: €1550",
	}
	if !reflect.DeepEqual(d, wantD) {
		t.Fatalf("details =\n%+v\nwant\n%+v", d, wantD)
	}
}

func TestParseDetailMissingFields(t *testing.T) {
	ref := model.ListingRef{Source: "housinganywhere", ID: "ut1637622", URL: "https://housinganywhere.com/room/ut1637622/nl/Utrecht/vlijtstraat", City: "utrecht"}
	l, d, err := ParseDetail(readFixture(t, "detail-minimal.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	wantL := model.Listing{
		Source:          "housinganywhere",
		ID:              "ut1637622",
		URL:             "https://housinganywhere.com/room/ut1637622/nl/Utrecht/vlijtstraat",
		TransactionType: "rent",
		City:            "utrecht",
		Status:          "unpublished",
		FetchedAt:       "2026-12-03T10:00:00Z",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Fatalf("listing =\n%+v\nwant\n%+v", l, wantL)
	}
	if d != nil {
		t.Fatalf("details = %+v, want nil", d)
	}
}

func TestParseDetailErrors(t *testing.T) {
	ref := model.ListingRef{ID: "ut1000", URL: "https://housinganywhere.com/room/ut1000/nl/Utrecht/x"}
	cases := map[string][]byte{
		"not found": readFixture(t, "detail-notfound.html"),
		"no state":  []byte("<html></html>"),
		"challenge": []byte(`<html><script src="https://challenges.cloudflare.com/x.js"></script></html>`),
	}
	for name, body := range cases {
		if _, _, err := ParseDetail(body, ref, testNow); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestListingID(t *testing.T) {
	cases := map[string]string{
		"https://housinganywhere.com/room/ut1755788/nl/Utrecht/oudegracht":        "ut1755788",
		"/room/ut1746322/nl/De Bilt/waterweg":                                     "ut1746322",
		"https://housinganywhere.com/room/ut42?x=1":                               "ut42",
		"https://housinganywhere.com/s/Utrecht--Netherlands":                      "",
		"https://housinganywhere.com/room/abc/nl/Utrecht/x":                       "",
		"https://housinganywhere.com/nl/s/Utrecht--Nederland/studentenwoningen/x": "",
	}
	for in, want := range cases {
		if got := ListingID(in); got != want {
			t.Errorf("ListingID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchURL(t *testing.T) {
	cases := map[string]string{
		"utrecht":               "https://housinganywhere.com/s/Utrecht--Netherlands",
		"Amsterdam":             "https://housinganywhere.com/s/Amsterdam--Netherlands",
		"de bilt":               "https://housinganywhere.com/s/De-Bilt--Netherlands",
		"den-haag":              "https://housinganywhere.com/s/The-Hague--Netherlands",
		"driebergen-rijsenburg": "https://housinganywhere.com/s/Driebergen-Rijsenburg--Netherlands",
	}
	for in, want := range cases {
		if got := SearchURL(in); got != want {
			t.Errorf("SearchURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCanonicalURL(t *testing.T) {
	got := CanonicalURL("https://housinganywhere.com/room/ut1755788/nl/Utrecht/oudegracht?utm_source=x#photos")
	if got != "https://housinganywhere.com/room/ut1755788/nl/Utrecht/oudegracht" {
		t.Fatalf("CanonicalURL = %q", got)
	}
}

// The store matches LOWER(city) exactly against the watch city, so refs
// must carry the requested city, not the site's spelling ("The Hague").
func TestParseSearchStoresRequestedCity(t *testing.T) {
	page := []byte(`<html><script>window.__staticRouterHydrationData = JSON.parse("{\"loaderData\": {\"0-1\": {\"listings\": [` +
		`{\"listingPath\": \"/room/ut1/nl/The-Hague/x\", \"city\": \"The Hague\", \"countryCode\": \"NL\"}]}}}");</script></html>`)
	for city, want := range map[string]string{"den haag": "den haag", " Den-Haag ": "den-haag", "the hague": "the hague", "": "the hague"} {
		refs, err := ParseSearch(page, city, testNow)
		if err != nil {
			t.Fatalf("%q: %v", city, err)
		}
		if len(refs) != 1 || refs[0].City != want {
			t.Errorf("%q: refs %+v, want city %q", city, refs, want)
		}
	}
}

func TestParseDetailNotFoundIs404(t *testing.T) {
	ref := model.ListingRef{ID: "ut1637622", URL: "https://housinganywhere.com/room/ut1637622/nl/Utrecht/vlijtstraat", City: "utrecht"}
	deleted := []byte(strings.Replace(string(readFixture(t, "detail-minimal.html")), `isDeleted": false`, `isDeleted": true`, 1))
	for name, body := range map[string][]byte{"not found": readFixture(t, "detail-notfound.html"), "deleted": deleted} {
		_, _, err := ParseDetail(body, ref, testNow)
		var he *client.HTTPStatusError
		if !errors.As(err, &he) || he.Code != http.StatusNotFound {
			t.Errorf("%s: err = %v, want HTTP 404", name, err)
		}
	}
	hidden := []byte(strings.Replace(string(readFixture(t, "detail-minimal.html")), `isHidden": false`, `isHidden": true`, 1))
	l, _, err := ParseDetail(hidden, ref, testNow)
	if err != nil || l.Status != "unavailable" {
		t.Errorf("hidden: status %q, err %v; want unavailable", l.Status, err)
	}
}

func TestParseDetailKeepsRefCity(t *testing.T) {
	ref := model.ListingRef{ID: "ut1637622", URL: "https://housinganywhere.com/room/ut1637622/nl/Utrecht/vlijtstraat", City: "den haag"}
	l, _, err := ParseDetail(readFixture(t, "detail-minimal.html"), ref, testNow)
	if err != nil || l.City != "den haag" {
		t.Errorf("city %q, err %v; want den haag", l.City, err)
	}
}
