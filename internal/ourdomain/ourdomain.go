// Package ourdomain discovers and parses rental unit types from
// thisisourdomain.nl, Greystar's OurDomain buildings (Amsterdam South East,
// Diemen and Bullewijk).
//
// Discovery reads the /book-now page: one card per unit type with a link to
// its page (/<building>-apartments/<slug> or /apartments-bullewijk/<slug>),
// a base rent and an availability button ("Available Now", "Check
// Availability", "Coming soon"). Fetch reads the unit-type page for rent,
// service charges, size and furnishing, and takes the status from the card.
//
// For most buildings a listing is a unit type, not a single flat: their
// per-unit availability lives in RentCafe, behind a Cloudflare challenge,
// which is not used. Buildings whose cards link to Presendoo (Bullewijk) are
// listed per flat from Presendoo's public API instead (see presendoo.go);
// their unit-type cards are skipped. The site's terms limit use to personal,
// non-commercial purposes.
package ourdomain

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sc0vu/funda-cli/internal/client"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
)

const (
	// Key is the stable source name stored in every row.
	Key = "ourdomain"

	baseURL = "https://www.thisisourdomain.nl"
	// BookNowURL lists every unit type of every building.
	BookNowURL = baseURL + "/book-now"

	// pageTTL is how long the book-now page is reused: every unit type's
	// status comes from it.
	pageTTL = 10 * time.Minute
)

// Source implements the listing-source interface used by internal/sources.
type Source struct{}

func (Source) Key() string          { return Key }
func (Source) Categories() []string { return []string{"rent"} }

// CityScoped is true: Sync returns one city's unit types, so the monitor
// syncs each watch city. The book-now page is cached, so several cities in
// one cycle cost one request.
func (Source) CityScoped() bool { return true }

func (Source) Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	return Sync(ctx, profile, timeout, city, category)
}

func (Source) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	return Fetch(ctx, profile, timeout, ref)
}

// Sync reads the book-now page and returns one ref per unit type, and one
// per flat for buildings on Presendoo. A Presendoo building that fails to
// load is skipped with a warning; the rest of the city is still returned.
func Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	switch category {
	case "", "all", "rent":
	default:
		return nil, fmt.Errorf("ourdomain: unsupported category %q (only rent)", category)
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return nil, err
	}
	body, err := getPage(ctx, c, BookNowURL)
	if err != nil {
		return nil, fmt.Errorf("ourdomain book-now: %w", err)
	}
	now := time.Now().UTC()
	refs, err := ParseBookNow(body, city, now)
	if err != nil {
		return nil, err
	}
	for _, b := range PresendooBuildings(ParseCards(body), city) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := loadProject(ctx, c, b.Prefix, false)
		if err != nil {
			logging.For(ctx, logging.ComponentSync).Warn("ourdomain: skipping Presendoo building", "building", b.Prefix, "err", err)
			continue
		}
		refs = append(refs, UnitRefs(p, b.City, now)...)
	}
	return refs, nil
}

// Fetch loads the unit-type page and the (cached) book-now page for the
// status. A book-now page that fails to load fails the fetch, so the
// lifecycle keeps the stored status. A unit type that is no longer on the
// book-now page is reported as HTTP 404, even when its own page still
// loads, so it goes through suspected_removed and removed.
func Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	if ref.URL == "" {
		return model.Listing{}, nil, errors.New("ourdomain: listing has no URL")
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return model.Listing{}, nil, err
	}
	if prefix, uuid, ok := unitRef(ref); ok {
		return fetchUnit(ctx, c, ref, prefix, uuid)
	}
	card, err := cardFor(ctx, c, ref.ID)
	if err != nil {
		return model.Listing{}, nil, err
	}
	if presendooPrefix(card.BookURL) != "" {
		// Listed per flat now: retire the unit-type listing.
		return model.Listing{}, nil, &client.HTTPStatusError{Code: http.StatusGone, Status: "410 Gone (building is listed per flat)"}
	}
	body, err := c.Get(ctx, ref.URL, headers())
	if err != nil {
		return model.Listing{}, nil, err
	}
	// Bullewijk unit pages have no footer address; the building's home page
	// does.
	var building []byte
	if _, ok := ParseFooterAddress(body); !ok && card != nil {
		if slug := buildingSlug(card.Building); slug != "" {
			building, _ = getPage(ctx, c, baseURL+"/"+slug+"/home")
		}
	}
	l, d := ParseDetail(body, ref, card, building)
	l.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	return l, d, nil
}

// cardFor returns the book-now card of unit type id.
func cardFor(ctx context.Context, c *client.Client, id string) (*Card, error) {
	book, err := getPage(ctx, c, BookNowURL)
	if err != nil {
		return nil, fmt.Errorf("ourdomain book-now: %w", err)
	}
	return findCard(book, id)
}

// findCard returns the card of unit type id, or HTTP 404 when the book-now
// page no longer lists it. A page without any cards (a redesign or an
// interstitial) is an error, not a 404.
func findCard(book []byte, id string) (*Card, error) {
	cards := ParseCards(book)
	if len(cards) == 0 {
		return nil, errors.New("ourdomain: no unit types found on book-now page")
	}
	for _, cd := range cards {
		if cd.ID == id {
			return &cd, nil
		}
	}
	return nil, &client.HTTPStatusError{Code: http.StatusNotFound, Status: "404 Not Found (unit type not on book-now)"}
}

func headers() http.Header {
	h := http.Header{}
	h.Set("accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	h.Set("accept-language", "en-GB,en;q=0.9,nl;q=0.8")
	return h
}

var cache = struct {
	sync.Mutex
	pages map[string]cachedPage
}{pages: map[string]cachedPage{}}

type cachedPage struct {
	body []byte
	at   time.Time
}

func getPage(ctx context.Context, c *client.Client, u string) ([]byte, error) {
	return getCached(ctx, c, u, headers())
}

// getCached gets u, reusing a response younger than pageTTL.
func getCached(ctx context.Context, c *client.Client, u string, h http.Header) ([]byte, error) {
	cache.Lock()
	p, ok := cache.pages[u]
	cache.Unlock()
	if ok && time.Since(p.at) < pageTTL {
		return p.body, nil
	}
	body, err := c.Get(ctx, u, h)
	if err != nil {
		return nil, err
	}
	cache.Lock()
	cache.pages[u] = cachedPage{body: body, at: time.Now()}
	cache.Unlock()
	return body, nil
}

// --- book-now page -----------------------------------------------------------

// Card is one unit type on the book-now page.
type Card struct {
	ID, URL, Name, Building, City, Kind string
	Price, ServiceCost                  float64
	// Label is the availability button text, e.g. "Available Now".
	Label string
	// BookURL is the button's link: a RentCafe or Presendoo page.
	BookURL string
}

var (
	cardSplitRE = regexp.MustCompile(`role="listitem"`)
	unitHrefRE  = regexp.MustCompile(`href="(/(?:[a-z0-9-]+-apartments|apartments-[a-z0-9-]+)/([a-z0-9-]+))"`)
	scriptRE    = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(?:script|style)>`)
	tagRE       = regexp.MustCompile(`(?s)<[^>]+>`)
	titleTagRE  = regexp.MustCompile(`(?s)class="general__s-title"[^>]*>(.*?)<`)
	spaceRE     = regexp.MustCompile(`\s+`)
	numberRE    = regexp.MustCompile(`[0-9][0-9.,]*`)
	bedsRE      = regexp.MustCompile(`(?i)\b([1-9])[ -]?bed`)
	groupedRE   = regexp.MustCompile(`^[0-9]{1,3}([.,][0-9]{3})+$`)
)

// texts returns the visible text pieces of an HTML fragment, in order.
func texts(fragment string) []string {
	// A card is cut out of the page mid-tag: drop the partial tags at
	// both ends.
	if i := strings.IndexByte(fragment, '>'); i >= 0 && i < strings.IndexByte(fragment+"<", '<') {
		fragment = fragment[i+1:]
	}
	if i := strings.LastIndexByte(fragment, '<'); i > strings.LastIndexByte(fragment, '>') {
		fragment = fragment[:i]
	}
	s := scriptRE.ReplaceAllString(fragment, " ")
	var out []string
	for _, p := range tagRE.Split(s, -1) {
		p = strings.TrimSpace(spaceRE.ReplaceAllString(html.UnescapeString(p), " "))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// after returns the text following the first piece equal to label
// (case-insensitive), or "".
func after(ts []string, labels ...string) string {
	for i := 0; i+1 < len(ts); i++ {
		for _, l := range labels {
			if strings.EqualFold(ts[i], l) {
				return ts[i+1]
			}
		}
	}
	return ""
}

// ParseCards reads every unit-type card on the book-now page, deduplicated
// by ID (the page repeats cards for its filters).
func ParseCards(body []byte) []Card {
	parts := cardSplitRE.Split(string(body), -1)
	seen := map[string]bool{}
	var out []Card
	for _, p := range parts[1:] {
		if !strings.Contains(p, "book__apartments") {
			continue
		}
		m := unitHrefRE.FindStringSubmatch(p)
		if m == nil || seen[m[2]] {
			continue
		}
		seen[m[2]] = true
		ts := texts(p)
		c := Card{ID: m[2], URL: baseURL + m[1]}
		if t := titleTagRE.FindStringSubmatch(p); t != nil {
			c.Name = strings.TrimSpace(html.UnescapeString(t[1]))
		}
		for i, t := range ts {
			if t == c.Name && i+1 < len(ts) {
				c.Building = ts[i+1]
				break
			}
		}
		if len(ts) >= 2 {
			// The filter block before the title holds kind and building.
			for _, t := range ts[:2] {
				if strings.Contains(strings.ToLower(t), "bed") || strings.EqualFold(t, "studio") || strings.EqualFold(t, "penthouse") {
					c.Kind = t
				}
			}
		}
		c.City = cityOf(c.Building)
		c.Price = parseEuro(after(ts, "Base rent from"))
		c.ServiceCost = parseEuro(after(ts, "Service costs", "Service charges"))
		c.Label, c.BookURL = cardLabel(p, ts)
		out = append(out, c)
	}
	return out
}

// cardLabel returns the text of the card's availability button: the anchor
// whose class has "black" and "w-button". Failing that, the text after
// "LEARN MORE". Not the card's last text: the last card on the page runs on
// to the footer. link is the button's href, if any.
func cardLabel(card string, ts []string) (label, link string) {
	for _, m := range anchorRE.FindAllStringSubmatch(card, -1) {
		cls := classRE.FindStringSubmatch(m[0])
		if cls == nil {
			continue
		}
		classes := strings.Fields(cls[1])
		if contains(classes, "black") && contains(classes, "w-button") {
			if h := hrefRE.FindStringSubmatch(m[0]); h != nil {
				link = html.UnescapeString(h[1])
			}
			return strings.Join(texts(m[1]), " "), link
		}
	}
	return after(ts, "LEARN MORE"), ""
}

// Building is a building whose flats are listed by Presendoo.
type Building struct{ Prefix, City string }

// PresendooBuildings returns the Presendoo projects linked from cards,
// optionally limited to one city, once each.
func PresendooBuildings(cards []Card, city string) []Building {
	want := strings.ToLower(strings.TrimSpace(city))
	seen := map[string]bool{}
	var out []Building
	for _, c := range cards {
		p := presendooPrefix(c.BookURL)
		if p == "" || seen[p] || (want != "" && c.City != want) {
			continue
		}
		seen[p] = true
		out = append(out, Building{Prefix: p, City: c.City})
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// cityOf maps a building name such as "Amsterdam South East" or "Amsterdam
// Diemen" to the city the site groups it under.
func cityOf(building string) string {
	f := strings.Fields(strings.ToLower(building))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// ParseBookNow turns the book-now page into refs, optionally limited to one
// city. Cards of Presendoo buildings are skipped: their flats are listed
// one by one (see PresendooBuildings). It fails when the page has no
// unit-type cards at all.
func ParseBookNow(body []byte, city string, now time.Time) ([]model.ListingRef, error) {
	cards := ParseCards(body)
	if len(cards) == 0 {
		return nil, errors.New("ourdomain: no unit types found on book-now page")
	}
	want := strings.ToLower(strings.TrimSpace(city))
	var refs []model.ListingRef
	for _, c := range cards {
		if (want != "" && c.City != want) || presendooPrefix(c.BookURL) != "" {
			continue
		}
		refs = append(refs, model.ListingRef{
			Source:          Key,
			ID:              c.ID,
			URL:             c.URL,
			City:            c.City,
			TransactionType: "rent",
			FirstSeenAt:     now,
			LastSeenAt:      now,
		})
	}
	return refs, nil
}

// --- unit-type page ----------------------------------------------------------

var pageTitleRE = regexp.MustCompile(`(?is)<title>(.*?)</title>`)

// ParseDetail reads a unit-type page. card, if not nil, supplies the status
// and fills in what the page lacks. buildingPage, if not nil, is the
// building's home page, used for the address when the unit page has none.
func ParseDetail(body []byte, ref model.ListingRef, card *Card, buildingPage []byte) (model.Listing, *model.RentalDetails) {
	ts := texts(string(body))
	l := model.Listing{
		Source:          Key,
		ID:              ref.ID,
		URL:             ref.URL,
		TransactionType: "rent",
		City:            ref.City,
		Price:           parseEuro(after(ts, "Base Rent From")),
		LivingArea:      firstNumber(after(ts, "Size")),
	}
	name, building := "", ""
	if m := pageTitleRE.FindSubmatch(body); m != nil {
		// "Rent 1 Bedroom Apartment | OurDomain Amsterdam South East"
		t := strings.TrimSpace(html.UnescapeString(string(m[1])))
		if left, right, ok := strings.Cut(t, "|"); ok {
			name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(left), "Rent "))
			building = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(right), "OurDomain "))
		}
	}
	var service float64
	if s := after(ts, "Service Charges"); s != "" {
		service = parseEuro(s)
	}
	if card != nil {
		if name == "" {
			name = card.Name
		}
		if building == "" {
			building = card.Building
		}
		if l.Price == 0 {
			l.Price = card.Price
		}
		if service == 0 {
			service = card.ServiceCost
		}
		if l.City == "" {
			l.City = card.City
		}
		l.Status = statusOf(card.Label)
	}
	addr, ok := ParseFooterAddress(body)
	if !ok && buildingPage != nil {
		addr, ok = ParseFooterAddress(buildingPage)
	}
	if ok {
		l.Address = joinNonEmpty(" – ", addr.Street, name)
		l.PostalCode = addr.PostalCode
		l.Latitude, l.Longitude = addr.Latitude, addr.Longitude
	} else {
		l.Address = joinNonEmpty(", ", name, building)
	}
	l.Bedrooms = bedrooms(name)
	if l.Bedrooms == 0 && card != nil {
		l.Bedrooms = bedrooms(card.Kind)
	}
	var d *model.RentalDetails
	if service > 0 {
		d = &model.RentalDetails{Source: Key, ListingID: ref.ID, ServiceCost: service}
		if f := after(ts, "Feature"); f != "" {
			d.RawConditions = f
		}
	}
	return l, d
}

// FooterAddress is a building's address from the page footer.
type FooterAddress struct {
	Street, PostalCode  string
	Latitude, Longitude float64
}

var (
	anchorRE   = regexp.MustCompile(`(?s)<a\s[^>]*>(.*?)</a>`)
	hrefRE     = regexp.MustCompile(`href="([^"]*)"`)
	classRE    = regexp.MustCompile(`^<a\s[^>]*class="([^"]*)"`)
	postcodeRE = regexp.MustCompile(`\b([1-9][0-9]{3}) ?([A-Z]{2})\b`)
	streetRE   = regexp.MustCompile(`^\D+?\s[0-9]+[A-Za-z]?(?:-[0-9]+[A-Za-z]?)?`)
	pinRE      = regexp.MustCompile(`!3d(-?[0-9.]+)!4d(-?[0-9.]+)`)
	atRE       = regexp.MustCompile(`@(-?[0-9.]+),(-?[0-9.]+)`)
)

// ParseFooterAddress reads the "where to find us" link in the page footer:
// a Google Maps link (class "newsletter") whose text is the building
// address, e.g. "Dalsteindreef 6002, 1112XJ Diemen". Coordinates come from
// the link's map pin when present.
func ParseFooterAddress(body []byte) (FooterAddress, bool) {
	for _, m := range anchorRE.FindAllSubmatchIndex(body, -1) {
		tag := string(body[m[0]:m[2]])
		if !strings.Contains(tag, "newsletter") || !strings.Contains(tag, "google.") || !strings.Contains(tag, "/maps") {
			continue
		}
		text := strings.Join(texts(string(body[m[2]:m[3]])), " ")
		pc := postcodeRE.FindStringSubmatch(text)
		if pc == nil {
			continue
		}
		a := FooterAddress{PostalCode: model.NormalizePostcode(pc[1] + pc[2])}
		if st := streetRE.FindString(text); st != "" {
			a.Street = strings.TrimSpace(st)
		}
		if h := hrefRE.FindStringSubmatch(tag); h != nil {
			href := html.UnescapeString(h[1])
			c := pinRE.FindStringSubmatch(href)
			if c == nil {
				c = atRE.FindStringSubmatch(href)
			}
			if c != nil {
				lat, _ := strconv.ParseFloat(c[1], 64)
				lng, _ := strconv.ParseFloat(c[2], 64)
				// Keep only points inside the Netherlands.
				if lat > 50.7 && lat < 53.7 && lng > 3.2 && lng < 7.3 {
					a.Latitude, a.Longitude = lat, lng
				}
			}
		}
		return a, true
	}
	return FooterAddress{}, false
}

// buildingSlug turns "Amsterdam Bullewijk" into "amsterdam-bullewijk".
func buildingSlug(building string) string {
	return strings.Join(strings.Fields(strings.ToLower(building)), "-")
}

// statusOf maps the book-now button text. "Check Availability" says
// nothing about availability, so it stays unknown.
func statusOf(label string) string {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "available now":
		return "available"
	case "coming soon":
		return "coming_soon"
	case "sold out", "fully booked":
		return "rented"
	}
	return ""
}

func bedrooms(s string) int {
	if m := bedsRE.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	ls := strings.ToLower(s)
	switch {
	case strings.Contains(ls, "one bed"):
		return 1
	case strings.Contains(ls, "two bed"):
		return 2
	}
	return 0
}

// parseEuro reads the first amount in "€ 1,083.88", "€3,500",
// "€ 1090 - 1228" or "1058.95". Amounts under €100 are treated as
// unreadable (the site has typos such as "€ 1,11.39").
func parseEuro(s string) float64 {
	v := parseNumber(s)
	if v < 100 {
		return 0
	}
	return v
}

// firstNumber returns the first number in s, e.g. 37 for "37 - 42 m²",
// 19.6 for "19,6 m²" and 1250 for "1.250 m²".
func firstNumber(s string) float64 {
	return parseNumber(s)
}

// parseNumber reads the first number in s. The decimal separator is
// whichever of "." or "," comes last and is followed by one or two digits;
// otherwise separators group thousands ("1.250", "3,500"). Badly grouped
// numbers such as "1,11.39" give 0.
func parseNumber(s string) float64 {
	m := numberRE.FindString(s)
	if m == "" {
		return 0
	}
	m = strings.TrimRight(m, ".,")
	intPart, frac := m, ""
	if i := strings.LastIndexAny(m, ".,"); i >= 0 && len(m)-i-1 <= 2 {
		intPart, frac = m[:i], m[i+1:]
	}
	if strings.ContainsAny(intPart, ".,") {
		if !groupedRE.MatchString(intPart) {
			return 0 // e.g. "1,11.39"
		}
		intPart = strings.NewReplacer(".", "", ",", "").Replace(intPart)
	}
	m = intPart
	if frac != "" {
		m += "." + frac
	}
	v, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return 0
	}
	return v
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}
