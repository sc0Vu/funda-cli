package ourdomain

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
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

var now = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func TestParseCards(t *testing.T) {
	got := ParseCards(readFixture(t, "book-now.html"))
	const b = "https://www.thisisourdomain.nl"
	const se = "https://ourdomain-amsterdam-south-east-rentcafewebsiteuk.securerc.co.uk/onlineleasing/shell-ourdomain-amsterdam-south-east/floorplans.aspx"
	want := []Card{
		{ID: "2-bedroom-2-bathroom-superior", URL: b + "/amsterdam-south-east-apartments/2-bedroom-2-bathroom-superior", Name: "2 Bedroom (2 Bathroom) Superior",
			Building: "Amsterdam South East", City: "amsterdam", Kind: "2 Bedroom", Price: 2207.56, ServiceCost: 213.27, Label: "Available Now", BookURL: se},
		{ID: "executive-studio-diemen---short-stay", URL: b + "/amsterdam-diemen-apartments/executive-studio-diemen---short-stay", Name: "Studios",
			Building: "Amsterdam Diemen", City: "amsterdam", Kind: "Studio", Price: 1090, ServiceCost: 200, Label: "Available Now", BookURL: "https://thisisourdomain.securerc.co.uk/onlineleasing/ourdomain-amsterdam-diemen2/floorplans.aspx"},
		{ID: "penthouse-collection", URL: b + "/apartments-bullewijk/penthouse-collection", Name: "Penthouse Collection",
			Building: "Amsterdam Bullewijk", City: "amsterdam", Kind: "Penthouse", Price: 3500, ServiceCost: 145, Label: "Coming soon", BookURL: "https://ourdomain-amsterdam-bullewijk.presendoo.app/?unit_type=[%223b32f811-7ef7-4a83-ba39-06b7f3a1db14%22]"},
		{ID: "1-bedroom-apartment", URL: b + "/amsterdam-south-east-apartments/1-bedroom-apartment", Name: "1 Bedroom Apartment",
			Building: "Amsterdam South East", City: "amsterdam", Kind: "1 Bedroom", Price: 1083.88, ServiceCost: 195.68, Label: "Check Availability", BookURL: se},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cards:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseBookNow(t *testing.T) {
	body := readFixture(t, "book-now.html")
	// The Bullewijk penthouse card links to Presendoo: its flats are listed
	// one by one instead.
	refs, err := ParseBookNow(body, "", now)
	if err != nil || len(refs) != 3 {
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

// The last card runs on to the end of the page, so its label must come
// from its own button, not from trailing footer text.
func TestParseCardsLastCardLabel(t *testing.T) {
	page := `<div role="listitem" class="w-dyn-item"><div class="book__apartments">` +
		`<a href="/amsterdam-south-east-apartments/studio" class="apartments-transparent-link w-inline-block"></a>` +
		`<h2 class="general__s-title">Studio</h2><h3 class="general__l-messina">Amsterdam South East</h3>` +
		`<a href="/amsterdam-south-east-apartments/studio" class="general__button white booknow w-button">LEARN MORE</a>` +
		`<a href="https://example.invalid/floorplans" target="_blank" class="general__button black auto-margin-top booknow w-button">Available Now</a></div></div>` +
		`</div><footer><p>Contact us</p><p>&copy; 2026 OurDomain</p></footer></body></html>`
	cards := ParseCards([]byte(page))
	if len(cards) != 1 || cards[0].Label != "Available Now" {
		t.Fatalf("cards: %+v", cards)
	}
	// Without the button class, the text after LEARN MORE is used.
	plain := []string{"Studio", "LEARN MORE", "Coming soon", "© 2026 OurDomain"}
	if got, _ := cardLabel("", plain); got != "Coming soon" {
		t.Errorf("fallback label: %q", got)
	}
}

func TestFindCard(t *testing.T) {
	book := readFixture(t, "book-now.html")
	c, err := findCard(book, "penthouse-collection")
	if err != nil || c.Label != "Coming soon" {
		t.Fatalf("card: %+v %v", c, err)
	}
	_, err = findCard(book, "gone-unit-type")
	var he *client.HTTPStatusError
	if !errors.As(err, &he) || he.Code != http.StatusNotFound {
		t.Errorf("missing unit type: err = %v, want HTTP 404", err)
	}
	if _, err := findCard([]byte("<html>interstitial</html>"), "penthouse-collection"); err == nil || errors.As(err, &he) {
		t.Errorf("page without cards: err = %v, want a non-404 error", err)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

// A book-now page that fails to load must fail the fetch instead of
// returning a listing with an empty status.
func TestCardForBookNowFailure(t *testing.T) {
	cache.Lock()
	delete(cache.pages, BookNowURL)
	cache.Unlock()
	c := &client.Client{HTTP: &http.Client{Transport: failingTransport{}}}
	if _, err := cardFor(context.Background(), c, "penthouse-collection"); err == nil {
		t.Fatal("expected an error when book-now fails to load")
	}

	cache.Lock()
	cache.pages[BookNowURL] = cachedPage{body: readFixture(t, "book-now.html"), at: time.Now()}
	cache.Unlock()
	t.Cleanup(func() {
		cache.Lock()
		delete(cache.pages, BookNowURL)
		cache.Unlock()
	})
	if cd, err := cardFor(context.Background(), c, "penthouse-collection"); err != nil || cd.ID != "penthouse-collection" {
		t.Errorf("cached book-now: %+v %v", cd, err)
	}
}

func TestFirstNumber(t *testing.T) {
	for in, want := range map[string]float64{
		"37 m²": 37, "19.6 - 27.8 m²": 19.6, "19,6 m²": 19.6, "41 – 49": 41, "1.250 m²": 1250, "1,306.50": 1306.5, "": 0,
	} {
		if got := firstNumber(in); got != want {
			t.Errorf("firstNumber(%q) = %v, want %v", in, got, want)
		}
	}
}
