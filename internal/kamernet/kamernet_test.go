package kamernet

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

func TestSourceContract(t *testing.T) {
	var s Source
	if s.Key() != "kamernet" {
		t.Fatalf("Key = %q", s.Key())
	}
	if !reflect.DeepEqual(s.Categories(), []string{"rent"}) {
		t.Fatalf("Categories = %v", s.Categories())
	}
	if s.CityScoped() {
		t.Fatal("CityScoped = true, want false (one nationwide listings sitemap)")
	}
}

func TestParseSitemapIndex(t *testing.T) {
	got, err := parseSitemapIndex(readFixture(t, "sitemap_index.xml"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://kamernet.nl/sitemap/listings"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseSitemapIndexWithoutListings(t *testing.T) {
	body := []byte(`<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>https://kamernet.nl/sitemap/amsterdam/1</loc></sitemap></sitemapindex>`)
	if _, err := parseSitemapIndex(body); err == nil {
		t.Fatal("expected error for index without listings sitemap")
	}
}

func TestParseListingsSitemap(t *testing.T) {
	refs, err := parseListingsSitemap(readFixture(t, "sitemap_listings.xml"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	ref := func(id, u, city, lastmod string) model.ListingRef {
		return model.ListingRef{Source: "kamernet", ID: id, URL: u, City: city, TransactionType: "rent", LastMod: lastmod, FirstSeenAt: testNow, LastSeenAt: testNow}
	}
	want := []model.ListingRef{
		ref("1937901", "https://kamernet.nl/huren/appartement-nijmegen/tubastraat/appartement-1937901", "nijmegen", "2026-11-23T17:28:27Z"),
		ref("2040253", "https://kamernet.nl/huren/kamer-amsterdam/nieuwe-laan/kamer-2040253", "amsterdam", "2026-11-25T08:21:15Z"),
		ref("2417933", "https://kamernet.nl/huren/anti-kraak-rotterdam/joost-van-geelstraat/anti-kraak-2417933", "rotterdam", "2026-11-11T14:32:41Z"),
		ref("2351151", "https://kamernet.nl/huren/kamer-den-bosch/beatrixpark/kamer-2351151", "den-bosch", "2026-11-28T08:33:03Z"),
	}
	if !reflect.DeepEqual(refs, want) {
		t.Fatalf("refs mismatch\n got %+v\nwant %+v", refs, want)
	}
	for _, r := range refs {
		if r.LastMod == "" {
			t.Errorf("%s: LastMod empty", r.ID)
		}
	}
}

func TestParseListingsSitemapEmpty(t *testing.T) {
	cases := map[string]string{
		"no urls":         `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"></urlset>`,
		"only city pages": `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://kamernet.nl/huren/kamer-diemen</loc></url><url><loc>https://kamernet.nl/huren/studio-diemen/diemerkade</loc></url></urlset>`,
	}
	for name, body := range cases {
		if _, err := parseListingsSitemap([]byte(body), testNow); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestListingID(t *testing.T) {
	cases := map[string]string{
		"https://kamernet.nl/huren/kamer-amsterdam/nieuwe-laan/kamer-2040253":                    "2040253",
		"https://kamernet.nl/huren/kamer-amsterdam/nieuwe-laan/kamer-2040253/?utm=x#top":         "2040253",
		"https://www.kamernet.nl/huren/kamer-den-bosch/beatrixpark/kamer-2351151":                "2351151",
		"https://kamernet.nl/huren/anti-kraak-rotterdam/joost-van-geelstraat/anti-kraak-2417933": "2417933",
		"https://kamernet.nl/en/for-rent/apartment-nijmegen/tubastraat/apartment-1937901":        "",
		"https://kamernet.nl/huren/kamer-diemen":                                                 "",
		"https://kamernet.nl/huren/studio-diemen/diemerkade":                                     "",
		"https://kamernet.nl/huren/kamer-amsterdam/nieuwe-laan/kamer-abc":                        "",
		"https://kamernet.nl/huren/studio-amsterdam/nieuwe-laan/kamer-2040253":                   "",
		"https://example.com/huren/kamer-amsterdam/nieuwe-laan/kamer-2040253":                    "",
	}
	for in, want := range cases {
		if got := ListingID(in); got != want {
			t.Errorf("ListingID(%q) = %q, want %q", in, got, want)
		}
	}
	_, city, canonical, ok := parseListingURL("https://kamernet.nl/huren/kamer-den-bosch/beatrixpark/kamer-2351151?x=1")
	if !ok || city != "den-bosch" || canonical != "https://kamernet.nl/huren/kamer-den-bosch/beatrixpark/kamer-2351151" {
		t.Fatalf("parseListingURL = %q %q %v", city, canonical, ok)
	}
}

func detailRef(id, u, city string) model.ListingRef {
	return model.ListingRef{Source: "kamernet", ID: id, URL: u, City: city, TransactionType: "rent"}
}

func TestParseDetailAntiSquat(t *testing.T) {
	ref := detailRef("2417933", "https://kamernet.nl/huren/anti-kraak-rotterdam/joost-van-geelstraat/anti-kraak-2417933", "rotterdam")
	l, d, err := parseDetail(readFixture(t, "detail_antisquat_rotterdam.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	wantL := model.Listing{
		Source: "kamernet", ID: "2417933", URL: ref.URL, TransactionType: "rent",
		City: "rotterdam", Address: "Joost van Geelstraat", PostalCode: "3021VK",
		Price: 3000, LivingArea: 120, EnergyLabel: "B",
		Latitude: 51.916824, Longitude: 4.458159, Status: "available",
		FetchedAt: "2026-12-03T10:00:00Z",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Fatalf("listing mismatch\n got %+v\nwant %+v", l, wantL)
	}
	wantD := &model.RentalDetails{
		Source: "kamernet", ListingID: "2417933", Deposit: 1500, AvailableFrom: "2026-12-31",
		RawConditions: "huur € 3000 per maand exclusief vaste lasten (excl. G/W/E); borg € 1500; extra kosten € 300 (Gas/water/licht); beschikbaar vanaf 2026-12-31 tot 2027-01-25",
	}
	if !reflect.DeepEqual(d, wantD) {
		t.Fatalf("details mismatch\n got %+v\nwant %+v", d, wantD)
	}
}

func TestParseDetailRoomInclusive(t *testing.T) {
	ref := detailRef("2040253", "https://kamernet.nl/huren/kamer-amsterdam/nieuwe-laan/kamer-2040253", "amsterdam")
	l, d, err := parseDetail(readFixture(t, "detail_room_amsterdam.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	wantL := model.Listing{
		Source: "kamernet", ID: "2040253", URL: ref.URL, TransactionType: "rent",
		City: "amsterdam", Address: "Nieuwe Laan", PostalCode: "1068BZ",
		Price: 600, LivingArea: 25, EnergyLabel: "A",
		Latitude: 52.362485, Longitude: 4.79987, Status: "available",
		FetchedAt: "2026-12-03T10:00:00Z",
	}
	if !reflect.DeepEqual(l, wantL) {
		t.Fatalf("listing mismatch\n got %+v\nwant %+v", l, wantL)
	}
	if d == nil || d.RawConditions != "huur € 600 per maand inclusief vaste lasten (incl. G/W/E); borg € 600; beschikbaar vanaf 2026-12-01 tot 2027-02-28" {
		t.Fatalf("details = %+v", d)
	}
}

func TestParseDetailApartmentBedroomsNoEnergy(t *testing.T) {
	ref := detailRef("1937901", "https://kamernet.nl/huren/appartement-nijmegen/tubastraat/appartement-1937901", "nijmegen")
	l, d, err := parseDetail(readFixture(t, "detail_apartment_nijmegen.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if l.Bedrooms != 3 || l.Rooms != 0 || l.EnergyLabel != "" || l.Price != 1800 || l.LivingArea != 108 || l.PostalCode != "6544NH" {
		t.Fatalf("listing = %+v", l)
	}
	if d == nil || d.Deposit != 1800 || d.AvailableFrom != "2026-12-01" || d.ServiceCost != 0 {
		t.Fatalf("details = %+v", d)
	}
}

func TestParseDetailMissingOptionalFields(t *testing.T) {
	ref := detailRef("1234567", "https://kamernet.nl/huren/studio-utrecht/voorbeeldstraat/studio-1234567", "")
	l, d, err := parseDetail(readFixture(t, "detail_minimal.html"), ref, testNow)
	if err != nil {
		t.Fatal(err)
	}
	want := model.Listing{
		Source: "kamernet", ID: "1234567", URL: ref.URL, TransactionType: "rent",
		City: "utrecht", Address: "Voorbeeldstraat", Status: "available",
		FetchedAt: "2026-12-03T10:00:00Z",
	}
	if !reflect.DeepEqual(l, want) {
		t.Fatalf("listing mismatch\n got %+v\nwant %+v", l, want)
	}
	if d != nil {
		t.Fatalf("details = %+v, want nil", d)
	}
}

func TestParseDetailInactive(t *testing.T) {
	body := []byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"hasError404":false,"targetPageProps":{"listingDetails":{"listingId":42,"isActive":false,"isBlocked":false,"rentalPrice":900}}}}}</script>`)
	l, _, err := parseDetail(body, detailRef("42", "https://kamernet.nl/huren/kamer-utrecht/a/kamer-42", "utrecht"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if l.Status != "unavailable" || l.Price != 900 {
		t.Fatalf("listing = %+v", l)
	}
}

func TestParseDetailErrors(t *testing.T) {
	ref := detailRef("42", "https://kamernet.nl/huren/kamer-utrecht/a/kamer-42", "utrecht")

	notFound := []byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"hasError404":true,"targetPageProps":{}}}}</script>`)
	_, _, err := parseDetail(notFound, ref, testNow)
	var he *client.HTTPStatusError
	if !errors.As(err, &he) || he.Code != 404 {
		t.Fatalf("404 page: err = %v", err)
	}

	if _, _, err := parseDetail([]byte(`<html><body>Just a moment...</body></html>`), ref, testNow); err == nil {
		t.Fatal("page without __NEXT_DATA__: expected error")
	}

	other := []byte(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"targetPageProps":{"listingDetails":{"listingId":43,"isActive":true}}}}}</script>`)
	if _, _, err := parseDetail(other, ref, testNow); err == nil {
		t.Fatal("mismatched listing id: expected error")
	}
}
