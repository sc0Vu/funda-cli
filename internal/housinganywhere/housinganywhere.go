// Package housinganywhere discovers and fetches Netherlands rentals from
// housinganywhere.com (mid-term furnished rooms, studios and apartments).
//
// Discovery: the site's sitemaps list only search and landing pages, no
// listing detail URLs, so listings are discovered per city from the first
// page of the public city search page /s/<City>--Netherlands. robots.txt
// disallows search pages with a query string (/*/s/*?*), so later result
// pages (?page=N) are never requested; each city yields at most one page
// of results. Details come from the public listing page's embedded
// window.__PRELOADED_STATE__ JSON. /api/ is never called.
package housinganywhere

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/client"
	"github.com/sc0vu/funda-cli/internal/model"
)

// Key is the source key stored in every row.
const Key = "housinganywhere"

const (
	baseURL = "https://housinganywhere.com"
	// maxRefs caps the refs returned by one Sync call.
	maxRefs = 500
)

var (
	// listingPathRE matches /room/ut<digits>/<country>/<City>/<street-slug>.
	listingPathRE = regexp.MustCompile(`^/room/(ut[0-9]+)/([a-z]{2})/([^/]+)(?:/([^/?#]*))?/?$`)
	idRE          = regexp.MustCompile(`/room/(ut[0-9]+)(?:[/?#]|$)`)
	undefinedRE   = regexp.MustCompile(`([:,\[]\s*)undefined(\s*[,}\]])`)
	ldJSONRE      = regexp.MustCompile(`(?is)<script[^>]*type="application/ld\+json"[^>]*>(.*?)</script>`)
	ldMonthlyRE   = regexp.MustCompile(`€\s*([0-9]+(?:[.,][0-9]+)?)\s+per month`)
	nlPostcodeRE  = regexp.MustCompile(`^[1-9][0-9]{3}(?:[A-Z]{2})?$`)
	energyLabelRE = regexp.MustCompile(`^[A-G]\+{0,4}$`)
)

const (
	hydrationMarker = "window.__staticRouterHydrationData = JSON.parse("
	stateMarker     = "window.__PRELOADED_STATE__="
)

// cityAliases maps Dutch city names to the English slug HousingAnywhere
// uses in search paths.
var cityAliases = map[string]string{
	"den-haag":      "the-hague",
	"'s-gravenhage": "the-hague",
	"s-gravenhage":  "the-hague",
}

// Source implements the funda-cli source interface for HousingAnywhere.
type Source struct{}

func (Source) Key() string          { return Key }
func (Source) Categories() []string { return []string{"rent"} }

// CityScoped is true: discovery uses one city search page per city because
// no sitemap lists listing detail pages.
func (Source) CityScoped() bool { return true }

// Sync fetches the first page of the city search page and returns refs for
// Netherlands listings located in city.
func (Source) Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	if category != "" && category != "all" && category != "rent" {
		return nil, nil
	}
	if strings.TrimSpace(city) == "" {
		return nil, errors.New("housinganywhere: a city is required (discovery runs per city)")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return nil, err
	}
	u := SearchURL(city)
	body, err := c.Get(ctx, u, defaultHeaders())
	if err != nil {
		return nil, fmt.Errorf("housinganywhere sync %s: %w", u, err)
	}
	return ParseSearch(body, city, time.Now().UTC())
}

// Fetch loads one listing page and parses its embedded state.
func (Source) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return model.Listing{}, nil, err
	}
	body, err := c.Get(ctx, CanonicalURL(ref.URL), defaultHeaders())
	if err != nil {
		return model.Listing{}, nil, err
	}
	return ParseDetail(body, ref, time.Now().UTC())
}

// SearchURL returns the public city search page, e.g.
// https://housinganywhere.com/s/Utrecht--Netherlands.
func SearchURL(city string) string {
	slug := citySlug(city)
	if alias, ok := cityAliases[slug]; ok {
		slug = alias
	}
	parts := strings.Split(slug, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		if r[0] == '\'' {
			continue
		}
		parts[i] = strings.ToUpper(string(r[0])) + string(r[1:])
	}
	u := url.URL{Scheme: "https", Host: "housinganywhere.com", Path: "/s/" + strings.Join(parts, "-") + "--Netherlands"}
	return u.String()
}

// ListingID returns the stable listing ID ("ut1755788") from a listing URL
// or path, or "" if there is none.
func ListingID(raw string) string {
	if m := idRE.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return ""
}

// CanonicalURL strips the query and fragment from a listing URL and makes
// it absolute.
func CanonicalURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	if u.Scheme == "" {
		u.Scheme = "https"
	}
	if u.Host == "" {
		u.Host = "housinganywhere.com"
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.RawPath = ""
	return u.String()
}

// citySlug lower-cases a city name and joins words with "-", so "De Bilt"
// and "de-bilt" compare equal.
func citySlug(city string) string {
	f := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(city)), func(r rune) bool {
		return r == ' ' || r == '-' || r == '_'
	})
	return strings.Join(f, "-")
}

func sameCity(a, b string) bool {
	a, b = citySlug(a), citySlug(b)
	if v, ok := cityAliases[a]; ok {
		a = v
	}
	if v, ok := cityAliases[b]; ok {
		b = v
	}
	return a != "" && a == b
}

type searchListing struct {
	ListingPath  string `json:"listingPath"`
	UnitTypePath string `json:"unitTypePath"`
	City         string `json:"city"`
	CountryCode  string `json:"countryCode"`
}

// ParseSearch extracts Netherlands listing refs from a city search page.
// When city is not empty only listings in that city are kept (the site
// also shows listings from nearby towns), and refs carry city as given
// (lower case, trimmed) rather than the site's spelling, so a watch for
// "den haag" stores "den haag", not "the hague". It returns an error when the
// page has no listing links at all, so a site change fails loudly.
func ParseSearch(body []byte, city string, now time.Time) ([]model.ListingRef, error) {
	listings, err := searchListings(body)
	if err != nil {
		return nil, err
	}
	if len(listings) == 0 {
		return nil, errors.New("housinganywhere: no listing links found on the search page")
	}
	seen := map[string]bool{}
	refs := make([]model.ListingRef, 0, len(listings))
	for _, l := range listings {
		p := l.ListingPath
		if p == "" {
			p = l.UnitTypePath
		}
		if up, err := url.PathUnescape(p); err == nil {
			p = up
		}
		m := listingPathRE.FindStringSubmatch(p)
		if m == nil {
			continue
		}
		id, country := m[1], m[2]
		if country != "nl" || (l.CountryCode != "" && !strings.EqualFold(l.CountryCode, "nl")) {
			continue
		}
		listingCity := l.City
		if listingCity == "" {
			listingCity = m[3]
		}
		if city != "" && !sameCity(city, listingCity) {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		// The store matches watch cities exactly, so keep the city the
		// caller asked for; the site's own name only without one.
		refCity := strings.ToLower(strings.TrimSpace(city))
		if refCity == "" {
			refCity = strings.ToLower(strings.TrimSpace(listingCity))
		}
		u := url.URL{Scheme: "https", Host: "housinganywhere.com", Path: p}
		refs = append(refs, model.ListingRef{
			Source:          Key,
			ID:              id,
			URL:             u.String(),
			City:            refCity,
			TransactionType: "rent",
			FirstSeenAt:     now,
			LastSeenAt:      now,
		})
		if len(refs) >= maxRefs {
			break
		}
	}
	return refs, nil
}

// searchListings decodes the listings array from the React Router
// hydration payload (window.__staticRouterHydrationData = JSON.parse("...")).
func searchListings(body []byte) ([]searchListing, error) {
	s := string(body)
	i := strings.Index(s, hydrationMarker)
	if i < 0 {
		if isChallenge(s) {
			return nil, errors.New("housinganywhere: search page returned a bot challenge; not parsed")
		}
		return nil, errors.New("housinganywhere: search page has no hydration data")
	}
	var lit string
	if err := json.NewDecoder(strings.NewReader(s[i+len(hydrationMarker):])).Decode(&lit); err != nil {
		return nil, fmt.Errorf("housinganywhere: decode hydration literal: %w", err)
	}
	var payload struct {
		LoaderData map[string]json.RawMessage `json:"loaderData"`
	}
	if err := json.Unmarshal([]byte(lit), &payload); err != nil {
		return nil, fmt.Errorf("housinganywhere: decode hydration data: %w", err)
	}
	keys := make([]string, 0, len(payload.LoaderData))
	for k := range payload.LoaderData {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []searchListing
	for _, k := range keys {
		var route struct {
			Listings []searchListing `json:"listings"`
		}
		if err := json.Unmarshal(payload.LoaderData[k], &route); err != nil {
			continue // null or a non-object loader
		}
		out = append(out, route.Listings...)
	}
	return out, nil
}

type cost struct {
	Value      float64 `json:"value"`
	PayableBy  string  `json:"payableBy"`
	PayableAt  string  `json:"payableAt"`
	Required   bool    `json:"required"`
	Refundable bool    `json:"refundable"`
}

type entity struct {
	ID            *int64   `json:"id"`
	City          string   `json:"city"`
	CountryCode   string   `json:"countryCode"`
	Street        string   `json:"street"`
	HouseNumber   string   `json:"housenumber"`
	Zip           string   `json:"zip"`
	Latitude      *float64 `json:"latitude"`
	Longitude     *float64 `json:"longitude"`
	Price         float64  `json:"price"` // cents
	Currency      string   `json:"currency"`
	PricingType   string   `json:"pricingType"`
	PricingValues struct {
		Monthly map[string]float64 `json:"monthly"`
	} `json:"pricingValues"`
	ContractType       string         `json:"contractType"`
	StateLabel         string         `json:"stateLabel"`
	IsDeleted          bool           `json:"isDeleted"`
	IsHidden           bool           `json:"isHidden"`
	UnitTypeType       string         `json:"unitTypeType"`
	UnitTypePath       string         `json:"unitTypePath"`
	Utilities          string         `json:"utilities"`
	MinimumStayMonths  int            `json:"minimumStayMonths"`
	MaximumStay        int            `json:"maximumStay"`
	CancellationPolicy string         `json:"cancellationPolicy"`
	DepositPolicyLabel string         `json:"depositPolicyLabel"`
	Facilities         map[string]any `json:"facilities"`
	Costs              struct {
		Costs map[string]cost `json:"costs"`
	} `json:"costs"`
	BookablePeriods []struct {
		From string `json:"from"`
	} `json:"bookablePeriods"`
}

type detailState struct {
	Listing struct {
		Entity    entity `json:"entity"`
		LoadState struct {
			HasError   bool `json:"hasError"`
			IsNotFound bool `json:"isNotFound"`
		} `json:"loadState"`
	} `json:"listing"`
}

// ParseDetail parses a listing page. Details is nil when the page has no
// deposit, availability, fee or condition data. A missing or deleted
// listing is reported as *client.HTTPStatusError 404, so the lifecycle
// moves it through suspected_removed and removed.
func ParseDetail(body []byte, ref model.ListingRef, now time.Time) (model.Listing, *model.RentalDetails, error) {
	st, err := preloadedState(body)
	if err != nil {
		return model.Listing{}, nil, err
	}
	e := st.Listing.Entity
	if st.Listing.LoadState.IsNotFound || e.ID == nil || e.IsDeleted {
		return model.Listing{}, nil, &client.HTTPStatusError{Code: http.StatusNotFound, Status: "404 Not Found"}
	}
	if e.CountryCode != "" && !strings.EqualFold(e.CountryCode, "nl") {
		return model.Listing{}, nil, fmt.Errorf("housinganywhere: listing is outside the Netherlands (%s)", e.CountryCode)
	}

	id := ref.ID
	if id == "" {
		id = ListingID(ref.URL)
	}
	if id == "" {
		id = ListingID(e.UnitTypePath)
	}
	u := ref.URL
	if u == "" && e.UnitTypePath != "" {
		u = baseURL + e.UnitTypePath
	}
	// Keep the ref's city (the watch city it was synced under) so the
	// listing stays matched; the page's own city only without one.
	city := strings.ToLower(strings.TrimSpace(ref.City))
	if city == "" {
		city = strings.ToLower(strings.TrimSpace(e.City))
	}

	l := model.Listing{
		Source:          Key,
		ID:              id,
		URL:             CanonicalURL(u),
		TransactionType: "rent",
		City:            city,
		Address:         strings.TrimSpace(strings.Join(strings.Fields(e.Street+" "+e.HouseNumber), " ")),
		Price:           monthlyRent(e, body),
		Bedrooms:        facilityInt(e.Facilities, "bedroom_count"),
		EnergyLabel:     energyLabel(e.Facilities),
		Status:          status(e),
		FetchedAt:       now.Format(time.RFC3339),
	}
	if pc := model.NormalizePostcode(e.Zip); nlPostcodeRE.MatchString(pc) {
		l.PostalCode = pc
	}
	if e.Latitude != nil && e.Longitude != nil {
		l.Latitude, l.Longitude = *e.Latitude, *e.Longitude
	}
	// For rooms the rented private space is the bedroom; total_size is the
	// whole shared home. Other unit types use total_size.
	if strings.Contains(strings.ToLower(e.UnitTypeType), "room") {
		l.LivingArea = facilityFloat(e.Facilities, "bedroom_size")
	} else {
		l.LivingArea = facilityFloat(e.Facilities, "total_size")
	}

	d := model.RentalDetails{Source: Key, ListingID: id}
	var oneOff []string
	for _, name := range sortedKeys(e.Costs.Costs) {
		c := e.Costs.Costs[name]
		if c.Value <= 0 || c.PayableBy != "tenant" {
			continue
		}
		eur := c.Value / 100
		switch {
		case name == "security-deposit":
			d.Deposit = eur
		case c.PayableAt == "monthly" && c.Required:
			d.ServiceCost += eur
		default:
			oneOff = append(oneOff, fmt.Sprintf("%s €%s (%s)", name, formatEUR(eur), c.PayableAt))
		}
	}
	if len(e.BookablePeriods) > 0 {
		if t, err := time.Parse(time.RFC3339, e.BookablePeriods[0].From); err == nil && t.Year() > 1 {
			d.AvailableFrom = t.Format("2006-01-02")
		}
	}
	d.RawConditions = conditions(e, oneOff)
	if d.Deposit == 0 && d.ServiceCost == 0 && d.AvailableFrom == "" && d.RawConditions == "" {
		return l, nil, nil
	}
	return l, &d, nil
}

func preloadedState(body []byte) (detailState, error) {
	var st detailState
	s := string(body)
	i := strings.Index(s, stateMarker)
	if i < 0 {
		if isChallenge(s) {
			return st, errors.New("housinganywhere: listing page returned a bot challenge; not parsed")
		}
		return st, errors.New("housinganywhere: listing page has no preloaded state")
	}
	s = s[i+len(stateMarker):]
	if j := strings.Index(s, "</script>"); j >= 0 {
		s = s[:j]
	}
	s = strings.TrimLeft(s, " \t\r\n(")
	// The state is a JS object literal that may contain bare `undefined`.
	for {
		next := undefinedRE.ReplaceAllString(s, "${1}null${2}")
		if next == s {
			break
		}
		s = next
	}
	if err := json.NewDecoder(strings.NewReader(s)).Decode(&st); err != nil {
		return st, fmt.Errorf("housinganywhere: decode preloaded state: %w", err)
	}
	return st, nil
}

// monthlyRent returns the monthly rent in euros. The entity price is in
// cents; pricingType "flat" is one monthly price (the page's JSON-LD reads
// "€N per month"). For other pricing types the JSON-LD "per month" text is
// used, else 0. Non-euro prices are not converted.
func monthlyRent(e entity, body []byte) float64 {
	if e.Currency != "" && e.Currency != "EUR" {
		return 0
	}
	if e.PricingType == "flat" && e.Price > 0 {
		return e.Price / 100
	}
	for _, m := range ldJSONRE.FindAllSubmatch(body, -1) {
		var ld struct {
			Type        any    `json:"@type"`
			Description string `json:"description"`
		}
		if json.Unmarshal(m[1], &ld) != nil {
			continue
		}
		if pm := ldMonthlyRE.FindStringSubmatch(ld.Description); pm != nil {
			f, err := strconv.ParseFloat(strings.ReplaceAll(pm[1], ",", "."), 64)
			if err == nil {
				return f
			}
		}
	}
	return 0
}

// status maps the listing state to a lifecycle value. Deleted listings
// never get here (ParseDetail returns a 404); hidden ones are unavailable.
func status(e entity) string {
	switch {
	case e.IsHidden:
		return "unavailable"
	case strings.EqualFold(e.StateLabel, "published"):
		return "available"
	}
	return strings.ToLower(strings.TrimSpace(e.StateLabel))
}

func energyLabel(f map[string]any) string {
	v, _ := f["energy_label"].(string)
	v = strings.ToUpper(strings.TrimSpace(v))
	v = strings.ReplaceAll(v, "_PLUS", "+")
	v = strings.ReplaceAll(v, "PLUS", "+")
	v = strings.ReplaceAll(v, " ", "")
	if energyLabelRE.MatchString(v) {
		return v
	}
	return ""
}

func conditions(e entity, oneOff []string) string {
	var parts []string
	switch e.Utilities {
	case "":
	case "I":
		parts = append(parts, "utilities: included in rent")
	default:
		parts = append(parts, "utilities: "+e.Utilities)
	}
	if e.ContractType != "" {
		parts = append(parts, "contract: "+e.ContractType)
	}
	if e.MinimumStayMonths > 0 {
		parts = append(parts, fmt.Sprintf("minimum stay: %d month(s)", e.MinimumStayMonths))
	}
	if e.MaximumStay > 0 {
		parts = append(parts, fmt.Sprintf("maximum stay: %d month(s)", e.MaximumStay))
	}
	if e.CancellationPolicy != "" {
		parts = append(parts, "cancellation: "+e.CancellationPolicy)
	}
	if e.DepositPolicyLabel != "" {
		parts = append(parts, "deposit policy: "+e.DepositPolicyLabel)
	}
	if lo, hi, ok := seasonalRange(e); ok {
		if lo == hi {
			parts = append(parts, fmt.Sprintf("calendar-month price: €%s", formatEUR(lo)))
		} else {
			parts = append(parts, fmt.Sprintf("calendar-month prices: €%s-€%s", formatEUR(lo), formatEUR(hi)))
		}
	}
	if len(oneOff) > 0 {
		parts = append(parts, "other fees: "+strings.Join(oneOff, ", "))
	}
	return strings.Join(parts, "; ")
}

// seasonalRange reports the min and max of per-calendar-month prices when
// the listing has them.
func seasonalRange(e entity) (float64, float64, bool) {
	lo, hi := math.Inf(1), 0.0
	for _, v := range e.PricingValues.Monthly {
		if v <= 0 {
			continue
		}
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	if hi == 0 {
		return 0, 0, false
	}
	return lo / 100, hi / 100, true
}

func facilityFloat(f map[string]any, key string) float64 {
	switch v := f[key].(type) {
	case string:
		n, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(v), ",", "."), 64)
		if err == nil && n > 0 {
			return n
		}
	case float64:
		if v > 0 {
			return v
		}
	}
	return 0
}

func facilityInt(f map[string]any, key string) int {
	return int(facilityFloat(f, key))
}

func formatEUR(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func sortedKeys(m map[string]cost) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func isChallenge(s string) bool {
	return strings.Contains(s, "challenges.cloudflare.com") || strings.Contains(s, "<title>Just a moment...</title>")
}

func defaultHeaders() http.Header {
	h := http.Header{}
	h.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	h.Set("accept-language", "en-US,en;q=0.9")
	return h
}
