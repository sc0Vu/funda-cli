package vesteda

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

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

var now = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

func TestParseSitemapAllCities(t *testing.T) {
	refs, err := ParseSitemap(readFixture(t, "sitemap.xml"), "", now)
	if err != nil {
		t.Fatal(err)
	}
	type row struct{ id, url, city, lastmod string }
	var got []row
	for _, r := range refs {
		if r.Source != "vesteda" || r.TransactionType != "rent" || !r.FirstSeenAt.Equal(now) || !r.LastSeenAt.Equal(now) {
			t.Errorf("bad ref metadata: %+v", r)
		}
		got = append(got, row{r.ID, r.URL, r.City, r.LastMod})
	}
	const b = "https://www.vesteda.com/nl/"
	want := []row{
		{"32560", b + "huurwoning-utrecht/de-marshall/churchilllaan-249-utrecht-32560", "utrecht", "2026-10-26"},
		{"32599", b + "huurwoning-utrecht/de-marshall/churchilllaan-327-utrecht-32599", "utrecht", "2026-10-26"},
		{"186427", b + "huurwoningen-den-haag/binck-poort/melkwegstraat-41h-s-gravenhage-186427", "den-haag", "2026-10-26"},
		{"186154", b + "huurwoningen-rotterdam/aan-de-dijk/groene-hilledijk-463-c-rotterdam-186154", "rotterdam", "2026-10-26"},
		{"7299", b + "huurwoningen-s-hertogenbosch/de-goudsbloem/goudsbloemvallei-57-s-hertogenbosch-7299", "s-hertogenbosch", "2026-10-26"},
		{"103350", b + "de-regent-ii/van-boecopkade-10e-s-gravenhage-103350", "den-haag", "2026-10-26"},
		{"33567", b + "park-seminarie/park-seminarie-98-driebergen-rijsenburg-33567", "driebergen-rijsenburg", "2026-10-26"},
		{"34001", b + "boeierlaan/de-weer-136-zaandam-34001", "zaandam", "2026-10-26"},
		{"5063", b + "weideborg/molenpolder-142-de-meern-5063", "de-meern", "2026-10-26"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("refs:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseSitemapCityFilter(t *testing.T) {
	body := readFixture(t, "sitemap.xml")
	for city, want := range map[string][]string{
		"utrecht":          {"32560", "32599"},
		"Utrecht":          {"32560", "32599"},
		"Den Haag":         {"186427", "103350"},
		"'s-Gravenhage":    {"186427", "103350"},
		"'s-Hertogenbosch": {"7299"},
		"amsterdam":        nil,
	} {
		refs, err := ParseSitemap(body, city, now)
		if err != nil {
			t.Fatalf("%s: %v", city, err)
		}
		var ids []string
		for _, r := range refs {
			ids = append(ids, r.ID)
		}
		if !reflect.DeepEqual(ids, want) {
			t.Errorf("%s: got %v want %v", city, ids, want)
		}
	}
}

func TestParseSitemapNoUnits(t *testing.T) {
	body := []byte(`<?xml version="1.0" encoding="utf8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` +
		`<url><loc>https://www.vesteda.com/nl/huurwoning-utrecht</loc></url>` +
		`<url><loc>https://www.vesteda.com/nl/huurwoning-utrecht/de-marshall</loc></url>` +
		`<url><loc>https://www.vesteda.com/en/utrecht-houses-for-rent/de-marshall/churchilllaan-249-utrecht-32560</loc></url>` +
		`</urlset>`)
	if _, err := ParseSitemap(body, "", now); err == nil {
		t.Fatal("expected error for sitemap without unit pages")
	}
	if _, err := ParseSitemap([]byte(`<urlset></urlset>`), "", now); err == nil {
		t.Fatal("expected error for empty sitemap")
	}
	if _, err := ParseSitemap([]byte(`not xml`), "", now); err == nil {
		t.Fatal("expected error for invalid sitemap")
	}
}

func TestListingID(t *testing.T) {
	for in, want := range map[string]string{
		"https://www.vesteda.com/nl/huurwoning-utrecht/de-marshall/churchilllaan-249-utrecht-32560":        "32560",
		"https://www.vesteda.com/nl/huurwoning-utrecht/de-marshall/churchilllaan-249-utrecht-32560/?x=1#y": "32560",
		"/nl/huurwoningen-den-haag/binck-poort/melkwegstraat-41h-s-gravenhage-186427":                      "186427",
		"groene-hilledijk-463-c-rotterdam-186154":                                                          "186154",
		"https://www.vesteda.com/nl/huurwoning-utrecht/de-marshall":                                        "",
		"https://www.vesteda.com/nl/huurwoning-utrecht":                                                    "",
		"": "",
	} {
		if got := ListingID(in); got != want {
			t.Errorf("ListingID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseDetailAvailable(t *testing.T) {
	ref := model.ListingRef{
		Source: "vesteda", ID: "32560", City: "utrecht", TransactionType: "rent",
		URL: "https://www.vesteda.com/nl/huurwoning-utrecht/de-marshall/churchilllaan-249-utrecht-32560",
	}
	l, d := ParseDetail(readFixture(t, "unit_available.html"), ref)
	wantL := model.Listing{
		Source: "vesteda", ID: "32560", URL: ref.URL, TransactionType: "rent",
		City: "utrecht", Address: "Churchilllaan 249", Price: 1725, LivingArea: 90,
		Bedrooms: 2, EnergyLabel: "A++", Latitude: 52.07290059, Longitude: 5.09240236,
		Status: "available",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Errorf("listing:\n got %+v\nwant %+v", l, wantL)
	}
	wantD := &model.RentalDetails{
		Source: "vesteda", ListingID: "32560", ServiceCost: 47, AvailableFrom: "2026-12-19",
		IncomeRule:       "bruto € 6037 per maand (één inkomen), € 6900 per maand (tweeverdieners)",
		IncomeMultiplier: 3.5, IncomeBasis: "monthly", RequiredIncome: 6037 * 12,
		RawConditions: "Borg: 1 of 2 maand(en) borg; Inkomen: bruto € 6037 per maand (één inkomen), € 6900 per maand (tweeverdieners)",
	}
	if !reflect.DeepEqual(d, wantD) {
		t.Errorf("details:\n got %+v\nwant %+v", d, wantD)
	}
}

func TestParseDetailRentedSubjectToConditions(t *testing.T) {
	ref := model.ListingRef{
		ID: "186427", City: "den-haag",
		URL: "https://www.vesteda.com/nl/huurwoningen-den-haag/binck-poort/melkwegstraat-41h-s-gravenhage-186427",
	}
	l, d := ParseDetail(readFixture(t, "unit_rented_reserved.html"), ref)
	wantL := model.Listing{
		Source: "vesteda", ID: "186427", URL: ref.URL, TransactionType: "rent",
		City: "den-haag", Address: "Melkwegstraat 41 H", Price: 932, LivingArea: 55,
		Bedrooms: 1, EnergyLabel: "A", Latitude: 52.06651292, Longitude: 4.34779302,
		Status: "rented_subject_to_conditions",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Errorf("listing:\n got %+v\nwant %+v", l, wantL)
	}
	if d == nil {
		t.Fatal("expected details")
	}
	if d.ServiceCost != 85 || d.AvailableFrom != "" || d.Deposit != 0 || d.RequiredIncome != 3262*12 || d.IncomeMultiplier != 3.5 || d.IncomeBasis != "monthly" {
		t.Errorf("details: %+v", d)
	}
}

func TestParseDetailMissingFields(t *testing.T) {
	ref := model.ListingRef{
		ID:  "7299",
		URL: "https://www.vesteda.com/nl/huurwoningen-s-hertogenbosch/de-goudsbloem/goudsbloemvallei-57-s-hertogenbosch-7299",
	}
	l, d := ParseDetail(readFixture(t, "unit_minimal.html"), ref)
	wantL := model.Listing{
		Source: "vesteda", ID: "7299", URL: ref.URL, TransactionType: "rent",
		City: "s-hertogenbosch", Address: "Goudsbloemvallei 57", Price: 1185, LivingArea: 72.5,
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Errorf("listing:\n got %+v\nwant %+v", l, wantL)
	}
	if d != nil {
		t.Errorf("expected nil details, got %+v", d)
	}
}

func TestParseDetailEmptyPage(t *testing.T) {
	ref := model.ListingRef{ID: "1", City: "utrecht", URL: "https://www.vesteda.com/nl/x/y-1-utrecht-1"}
	l, d := ParseDetail([]byte("<html></html>"), ref)
	if d != nil || l.Price != 0 || l.Address != "" || l.Status != "" || l.City != "utrecht" || l.ID != "1" {
		t.Errorf("got %+v %+v", l, d)
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]float64{"€ 1.725,-": 1725, "85,5": 85.5, "€ 932,-": 932, "": 0, "n.v.t.": 0} {
		if got := parseAmount(in); got != want {
			t.Errorf("parseAmount(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[string]float64{"€ 1.500": 1500, "1 of 2 maand(en) borg": 0, "2 maand(en) borg": 2000} {
		if got := parseDeposit(in, 1000); got != want {
			t.Errorf("parseDeposit(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[string]string{"19 december 2026": "2026-12-19", "1 mei 2027": "2027-05-01", "Direct": "Direct", "": ""} {
		if got := parseAvailableFrom(in); got != want {
			t.Errorf("parseAvailableFrom(%q) = %q, want %q", in, got, want)
		}
	}
	for code, want := range map[string]string{"1": "available", "2": "rented", "3": "rented_subject_to_conditions", "4": "under_offer", "5": "available"} {
		raw := "'woning_status':getStatusName('" + code + "')"
		if got := parseStatus(raw, ""); got != want {
			t.Errorf("status %s = %q, want %q", code, got, want)
		}
	}
	if got := parseStatus("", "Verhuurd"); got != "rented" {
		t.Errorf("status fallback = %q", got)
	}
	if got := normalizeCity("  Capelle aan den IJssel "); got != "capelle-aan-den-ijssel" {
		t.Errorf("normalizeCity = %q", got)
	}
}

func TestSourceMetadata(t *testing.T) {
	var s Source
	if s.Key() != "vesteda" || !reflect.DeepEqual(s.Categories(), []string{"rent"}) || s.CityScoped() {
		t.Fatal("unexpected source metadata")
	}
	if _, err := Sync(t.Context(), "chrome", time.Second, "", "buy"); err == nil || !strings.Contains(err.Error(), "only rent") {
		t.Fatalf("expected unsupported category error, got %v", err)
	}
}
