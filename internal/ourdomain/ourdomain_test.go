package ourdomain

import (
	"os"
	"path/filepath"
	"reflect"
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

var now = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func TestParseCards(t *testing.T) {
	got := ParseCards(readFixture(t, "book-now.html"))
	const b = "https://www.thisisourdomain.nl"
	want := []Card{
		{ID: "2-bedroom-2-bathroom-superior", URL: b + "/amsterdam-south-east-apartments/2-bedroom-2-bathroom-superior", Name: "2 Bedroom (2 Bathroom) Superior",
			Building: "Amsterdam South East", City: "amsterdam", Kind: "2 Bedroom", Price: 2207.56, ServiceCost: 213.27, Label: "Available Now"},
		{ID: "executive-studio-diemen---short-stay", URL: b + "/amsterdam-diemen-apartments/executive-studio-diemen---short-stay", Name: "Studios",
			Building: "Amsterdam Diemen", City: "amsterdam", Kind: "Studio", Price: 1090, ServiceCost: 200, Label: "Available Now"},
		{ID: "penthouse-collection", URL: b + "/apartments-bullewijk/penthouse-collection", Name: "Penthouse Collection",
			Building: "Amsterdam Bullewijk", City: "amsterdam", Kind: "Penthouse", Price: 3500, ServiceCost: 145, Label: "Coming soon"},
		{ID: "1-bedroom-apartment", URL: b + "/amsterdam-south-east-apartments/1-bedroom-apartment", Name: "1 Bedroom Apartment",
			Building: "Amsterdam South East", City: "amsterdam", Kind: "1 Bedroom", Price: 1083.88, ServiceCost: 195.68, Label: "Check Availability"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cards:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseBookNow(t *testing.T) {
	body := readFixture(t, "book-now.html")
	refs, err := ParseBookNow(body, "", now)
	if err != nil || len(refs) != 4 {
		t.Fatalf("refs: %d %v", len(refs), err)
	}
	r := refs[0]
	if r.Source != Key || r.TransactionType != "rent" || r.City != "amsterdam" || !r.FirstSeenAt.Equal(now) || r.URL == "" {
		t.Errorf("ref: %+v", r)
	}
	if refs, _ := ParseBookNow(body, "Rotterdam", now); len(refs) != 0 {
		t.Errorf("rotterdam: %d refs", len(refs))
	}
	if _, err := ParseBookNow([]byte("<html><body>redesign</body></html>"), "", now); err == nil {
		t.Error("page without cards should fail")
	}
}

func TestParseDetail(t *testing.T) {
	ref := model.ListingRef{Source: Key, ID: "1-bedroom-apartment", URL: "https://www.thisisourdomain.nl/amsterdam-south-east-apartments/1-bedroom-apartment", City: "amsterdam", TransactionType: "rent"}
	card := Card{ID: ref.ID, Label: "Available Now", Kind: "1 Bedroom"}
	l, d := ParseDetail(readFixture(t, "unit.html"), ref, &card, nil)
	want := model.Listing{Source: Key, ID: ref.ID, URL: ref.URL, TransactionType: "rent", City: "amsterdam",
		Address: "Markelerbergpad 5 – 1 Bedroom Apartment", PostalCode: "1105AW", Latitude: 52.2975543, Longitude: 4.9577988,
		Price: 1083.88, LivingArea: 37, Bedrooms: 1, Status: "available"}
	if !reflect.DeepEqual(l, want) {
		t.Fatalf("listing:\n got %+v\nwant %+v", l, want)
	}
	if d == nil || d.ServiceCost != 195.68 || d.RawConditions != "Unfurnished" || d.ListingID != ref.ID {
		t.Errorf("details: %+v", d)
	}

	// Without a card the status is unknown; a page without specs falls back
	// to the card.
	if l, _ := ParseDetail(readFixture(t, "unit.html"), ref, nil, nil); l.Status != "" {
		t.Errorf("status without card: %q", l.Status)
	}
	l, d = ParseDetail([]byte("<html><title>x</title></html>"), ref, &Card{Name: "Studio", Building: "Amsterdam Diemen", Price: 1090, ServiceCost: 200, Label: "Check Availability"}, nil)
	if l.Price != 1090 || l.Status != "" || d == nil || d.ServiceCost != 200 || l.PostalCode != "" || l.Address != "Studio, Amsterdam Diemen" {
		t.Errorf("fallback: %+v %+v", l, d)
	}

	// A unit page without a footer address takes it from the building page.
	l, _ = ParseDetail([]byte("<html><title>Rent One Bedroom Standard | OurDomain Amsterdam Bullewijk</title></html>"), ref, nil, readFixture(t, "building-home.html"))
	if l.PostalCode != "1101BK" || l.Address != "Hondsrugweg 15A – One Bedroom Standard" || l.Latitude != 0 {
		t.Errorf("building fallback: %+v", l)
	}
}

func TestParseFooterAddress(t *testing.T) {
	cases := map[string]FooterAddress{
		"unit.html":          {Street: "Markelerbergpad 5", PostalCode: "1105AW", Latitude: 52.2975543, Longitude: 4.9577988},
		"footer-diemen.html": {Street: "Dalsteindreef 6002", PostalCode: "1112XJ", Latitude: 52.3291834, Longitude: 4.9546941},
		"building-home.html": {Street: "Hondsrugweg 15A", PostalCode: "1101BK"},
	}
	for name, want := range cases {
		got, ok := ParseFooterAddress(readFixture(t, name))
		if !ok || got != want {
			t.Errorf("%s: %+v %v, want %+v", name, got, ok, want)
		}
	}
	if _, ok := ParseFooterAddress(readFixture(t, "book-now.html")); ok {
		t.Error("page without footer address should not match")
	}
	if got := buildingSlug("Amsterdam  Bullewijk"); got != "amsterdam-bullewijk" {
		t.Errorf("buildingSlug: %q", got)
	}
}

func TestParseEuro(t *testing.T) {
	for in, want := range map[string]float64{
		"€ 1,083.88": 1083.88, "€3,500": 3500, "€ 1090 - 1228": 1090, "1058.95": 1058.95,
		"€ 1.250": 1250, "€ 1.250,50": 1250.50, "€ 1,11.39": 0, "€145": 145, "": 0, "€ 95": 0,
	} {
		if got := parseEuro(in); got != want {
			t.Errorf("parseEuro(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestStatusOf(t *testing.T) {
	for in, want := range map[string]string{"Available Now": "available", "Coming soon": "coming_soon", "Check Availability": "", "Sold out": "rented"} {
		if got := statusOf(in); got != want {
			t.Errorf("statusOf(%q) = %q, want %q", in, got, want)
		}
	}
}
