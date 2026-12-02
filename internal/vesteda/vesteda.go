// Package vesteda discovers and parses rental listings from vesteda.com, a
// large Dutch landlord renting mid-rent and free-sector apartments.
//
// Discovery reads the public nationwide sitemap. It lists city overview
// pages (/nl/huurwoningen-<city>), complex pages
// (/nl/huurwoningen-<city>/<complex>) and individual units
// (/nl/huurwoningen-<city>/<complex>/<street>-<number>-<city>-<id>), plus
// English duplicates under /en/ and corporate pages. Only Dutch unit pages
// are returned. A few complexes have no city segment
// (/nl/<complex>/<unit-slug>-<id>); their city is taken from the unit slug.
//
// The sitemap lists units whatever their state, so a unit can already be
// rented: Fetch reports that in Listing.Status. The site's own search uses a
// POST JSON API, which the shared HTTP client does not support, so it is not
// used.
package vesteda

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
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

const (
	// Key is the stable source name stored in every row.
	Key = "vesteda"

	baseURL = "https://www.vesteda.com"
	// SitemapURL is the nationwide sitemap named in robots.txt.
	SitemapURL = baseURL + "/sitemap.xml"
)

// Source implements the listing-source interface used by internal/sources.
type Source struct{}

func (Source) Key() string          { return Key }
func (Source) Categories() []string { return []string{"rent"} }

// CityScoped is false: one sitemap covers the whole country. Sync filters
// it by city when a city is given.
func (Source) CityScoped() bool { return false }

func (Source) Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	return Sync(ctx, profile, timeout, city, category)
}

func (Source) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	return Fetch(ctx, profile, timeout, ref)
}

// Sync downloads the sitemap and returns the Dutch unit pages, optionally
// limited to one city.
func Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	switch category {
	case "", "all", "rent":
	default:
		return nil, fmt.Errorf("vesteda: unsupported category %q (only rent)", category)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return nil, err
	}
	body, err := c.Get(ctx, SitemapURL, defaultHeaders("application/xml,text/xml;q=0.9,*/*;q=0.8"))
	if err != nil {
		return nil, fmt.Errorf("vesteda sitemap: %w", err)
	}
	return ParseSitemap(body, city, time.Now().UTC())
}

// Fetch loads one unit page and parses it.
func Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	if ref.URL == "" {
		return model.Listing{}, nil, errors.New("vesteda: listing has no URL")
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return model.Listing{}, nil, err
	}
	body, err := c.Get(ctx, ref.URL, defaultHeaders("text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"))
	if err != nil {
		return model.Listing{}, nil, err
	}
	l, d := ParseDetail(body, ref)
	l.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	return l, d, nil
}

func defaultHeaders(accept string) http.Header {
	h := http.Header{}
	h.Set("accept", accept)
	h.Set("accept-language", "nl-NL,nl;q=0.9,en;q=0.8")
	return h
}

// --- discovery ---------------------------------------------------------------

var (
	citySegmentRE = regexp.MustCompile(`^huurwoning(?:en)?-([a-z0-9-]+)$`)
	// A unit slug ends in "-<id>" and has a house number before that.
	unitSlugRE = regexp.MustCompile(`^([a-z0-9-]*[0-9][a-z0-9-]*)-([0-9]+)$`)
)

// Cities that appear in unit slugs without a matching city segment, and
// slugs whose site city page uses another name.
var (
	extraCitySlugs = []string{"alphen-aan-den-rijn", "driebergen-rijsenburg", "de-meern", "s-gravenhage", "s-hertogenbosch"}
	citySlugAlias  = map[string]string{"s-gravenhage": "den-haag"}
	nonListingRoot = map[string]bool{"zakelijk": true, "consument": true, "zoeken": true, "woning-zoeken": true}
)

type urlset struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"url"`
}

type unitURL struct {
	id, url, city string
}

// ParseSitemap turns the Vesteda sitemap into listing refs: Dutch unit pages
// only, deduplicated by ID, filtered by city when city is not empty. It
// returns an error when the sitemap holds no unit pages at all.
func ParseSitemap(body []byte, city string, now time.Time) ([]model.ListingRef, error) {
	var set urlset
	dec := xml.NewDecoder(strings.NewReader(string(body)))
	// The sitemap declares encoding="utf8", which encoding/xml rejects.
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := dec.Decode(&set); err != nil {
		return nil, fmt.Errorf("vesteda sitemap: %w", err)
	}

	// City slugs named by city overview URLs, used to split the city off
	// unit slugs that have no city segment.
	known := map[string]bool{}
	for _, u := range set.URLs {
		segs := pathSegments(u.Loc)
		if len(segs) >= 2 && segs[0] == "nl" {
			if m := citySegmentRE.FindStringSubmatch(segs[1]); m != nil {
				known[m[1]] = true
			}
		}
	}
	for _, c := range extraCitySlugs {
		known[c] = true
	}
	cities := make([]string, 0, len(known))
	for c := range known {
		cities = append(cities, c)
	}
	// Longest first so "vleuten-de-meern" wins over "de-meern".
	sort.Slice(cities, func(i, j int) bool { return len(cities[i]) > len(cities[j]) })

	want := normalizeCity(city)
	seen := map[string]bool{}
	var refs []model.ListingRef
	total := 0
	for _, u := range set.URLs {
		unit, ok := classify(u.Loc, cities)
		if !ok {
			continue
		}
		total++
		if seen[unit.id] {
			continue
		}
		if want != "" && unit.city != want {
			continue
		}
		seen[unit.id] = true
		refs = append(refs, model.ListingRef{
			Source:          Key,
			ID:              unit.id,
			URL:             unit.url,
			City:            unit.city,
			TransactionType: "rent",
			LastMod:         strings.TrimSpace(u.LastMod),
			FirstSeenAt:     now,
			LastSeenAt:      now,
		})
	}
	if total == 0 {
		return nil, errors.New("vesteda: no unit links found in sitemap")
	}
	return refs, nil
}

// classify reports whether raw is a Dutch unit page and returns its ID,
// canonical URL and city slug.
func classify(raw string, cities []string) (unitURL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.HasSuffix(strings.ToLower(u.Host), "vesteda.com") {
		return unitURL{}, false
	}
	segs := pathSegments(raw)
	if len(segs) < 3 || segs[0] != "nl" {
		return unitURL{}, false
	}
	var city, slug string
	switch {
	case len(segs) == 4 && citySegmentRE.MatchString(segs[1]):
		city = citySegmentRE.FindStringSubmatch(segs[1])[1]
		slug = segs[3]
	case len(segs) == 3 && !citySegmentRE.MatchString(segs[1]) && !nonListingRoot[segs[1]]:
		slug = segs[2]
	default:
		return unitURL{}, false
	}
	id := ListingID(slug)
	if id == "" {
		return unitURL{}, false
	}
	if city == "" {
		city = cityFromSlug(slug, cities)
	}
	if a, ok := citySlugAlias[city]; ok {
		city = a
	}
	return unitURL{id: id, url: baseURL + "/" + strings.Join(segs, "/"), city: city}, true
}

func pathSegments(raw string) []string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	var segs []string
	for _, s := range strings.Split(u.Path, "/") {
		if s != "" {
			segs = append(segs, strings.ToLower(s))
		}
	}
	return segs
}

// ListingID returns the numeric unit ID at the end of a Vesteda unit URL or
// slug, e.g. ".../churchilllaan-249-utrecht-32560" gives "32560". It returns
// "" for complex and city pages.
func ListingID(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSuffix(s, "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	m := unitSlugRE.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return ""
	}
	return m[2]
}

// cityFromSlug picks the city at the end of a unit slug such as
// "park-seminarie-98-driebergen-rijsenburg-33567".
func cityFromSlug(slug string, cities []string) string {
	m := unitSlugRE.FindStringSubmatch(slug)
	if m == nil {
		return ""
	}
	rest := m[1]
	for _, c := range cities {
		if strings.HasSuffix(rest, "-"+c) {
			return c
		}
	}
	if i := strings.LastIndex(rest, "-"); i >= 0 {
		return rest[i+1:]
	}
	return ""
}

var nonSlugRE = regexp.MustCompile(`[^a-z0-9]+`)

// normalizeCity turns a user city name into the site's slug form, e.g.
// "Den Haag" gives "den-haag" and "'s-Hertogenbosch" gives "s-hertogenbosch".
func normalizeCity(city string) string {
	s := strings.ToLower(strings.TrimSpace(city))
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "’", "")
	s = strings.Trim(nonSlugRE.ReplaceAllString(s, "-"), "-")
	if a, ok := citySlugAlias[s]; ok {
		return a
	}
	return s
}

// --- detail ------------------------------------------------------------------

var (
	ldJSONRE     = regexp.MustCompile(`(?is)<script[^>]*application/ld\+json[^>]*>(.*?)</script>`)
	dlRE         = regexp.MustCompile(`(?is)<dl class=["']?c-definition-list["']?>(.*?)</dl>`)
	dtSplitRE    = regexp.MustCompile(`(?i)<dt[^>]*>`)
	ddSplitRE    = regexp.MustCompile(`(?i)<dd[^>]*>`)
	tagRE        = regexp.MustCompile(`(?s)<[^>]+>`)
	spaceRE      = regexp.MustCompile(`\s+`)
	statusCodeRE = regexp.MustCompile(`woning_status['"]?\s*:\s*getStatusName\(\s*['"]?(\d+)`)
	searchLinkRE = regexp.MustCompile(`href="?(/nl/woning-zoeken\?[^"\s>]+)`)
	incomeRE     = regexp.MustCompile(`(?is)<h2>\s*Kan ik deze woning huren\?\s*</h2>(.*?)</ul>`)
	incomeItemRE = regexp.MustCompile(`(?i)<li[^>]*>`)
	numberRE     = regexp.MustCompile(`[0-9][0-9.]*(?:,[0-9]+)?`)
	monthsRE     = regexp.MustCompile(`(?i)^\s*([0-9]+)\s*maand`)
	energyRE     = regexp.MustCompile(`^[A-G]\+{0,4}$`)
	postcodeRE   = regexp.MustCompile(`^[1-9][0-9]{3}[A-Z]{2}$`)
	dutchDateRE  = regexp.MustCompile(`(?i)^(\d{1,2})\s+([a-z]+)\s+(\d{4})$`)
)

var dutchMonths = map[string]time.Month{
	"januari": time.January, "februari": time.February, "maart": time.March,
	"april": time.April, "mei": time.May, "juni": time.June, "juli": time.July,
	"augustus": time.August, "september": time.September, "oktober": time.October,
	"november": time.November, "december": time.December,
}

type ldProduct struct {
	Type    any    `json:"@type"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Address *struct {
		Street     string `json:"streetAddress"`
		PostalCode string `json:"postalCode"`
		Locality   string `json:"addressLocality"`
	} `json:"address"`
	Offers *struct {
		Price        any    `json:"price"`
		Availability string `json:"availability"`
	} `json:"offers"`
}

// ParseDetail parses a Vesteda unit page. FetchedAt is left empty; Fetch
// sets it. Details are nil when the page states no rental conditions.
func ParseDetail(body []byte, ref model.ListingRef) (model.Listing, *model.RentalDetails) {
	raw := string(body)
	id := ref.ID
	if id == "" {
		id = ListingID(ref.URL)
	}
	city := ref.City
	if city == "" {
		segs := pathSegments(ref.URL)
		if len(segs) >= 2 {
			if m := citySegmentRE.FindStringSubmatch(segs[1]); m != nil {
				city = m[1]
			}
		}
	}
	l := model.Listing{
		Source:          Key,
		ID:              id,
		URL:             ref.URL,
		City:            strings.ToLower(city),
		TransactionType: "rent",
	}

	product := findProduct(raw)
	facts := parseFacts(raw)

	if product != nil {
		l.Address = addressFromName(cleanText(product.Name), ref.URL)
		if product.Address != nil {
			if s := cleanText(product.Address.Street); s != "" {
				l.Address = s
			}
			if pc := model.NormalizePostcode(product.Address.PostalCode); postcodeRE.MatchString(pc) {
				l.PostalCode = pc
			}
		}
		if product.Offers != nil {
			l.Price = anyNumber(product.Offers.Price)
		}
	}
	if l.Price == 0 {
		l.Price = parseAmount(facts["huurprijs p.m."])
	}
	l.LivingArea = parseAmount(facts["woonoppervlakte m²"])
	l.Bedrooms = int(parseAmount(facts["aantal slaapkamers"]))
	l.Rooms = int(parseAmount(facts["aantal kamers"]))
	if e := strings.ToUpper(strings.ReplaceAll(facts["energielabel"], " ", "")); energyRE.MatchString(e) {
		l.EnergyLabel = e
	}
	l.Latitude, l.Longitude = parseCoordinates(raw)
	l.Status = parseStatus(raw, facts["status"])

	d := model.RentalDetails{Source: Key, ListingID: id}
	d.ServiceCost = parseAmount(facts["servicekosten p.m."])
	d.AvailableFrom = parseAvailableFrom(facts["beschikbaar vanaf"])
	var raws []string
	if borg := facts["borg"]; borg != "" {
		raws = append(raws, "Borg: "+borg)
		d.Deposit = parseDeposit(borg, l.Price)
	}
	if single, couple := parseIncome(raw); single > 0 {
		d.IncomeBasis = "monthly"
		d.RequiredIncome = single * 12
		if l.Price > 0 {
			d.IncomeMultiplier = math.Round(single/l.Price*100) / 100
		}
		d.IncomeRule = fmt.Sprintf("bruto %s per maand (één inkomen)", euro(single))
		if couple > 0 {
			d.IncomeRule += fmt.Sprintf(", %s per maand (tweeverdieners)", euro(couple))
		}
		raws = append(raws, "Inkomen: "+d.IncomeRule)
	}
	d.RawConditions = strings.Join(raws, "; ")

	if d.ServiceCost == 0 && d.Deposit == 0 && d.AvailableFrom == "" && d.RequiredIncome == 0 && d.RawConditions == "" {
		return l, nil
	}
	return l, &d
}

func findProduct(raw string) *ldProduct {
	for _, m := range ldJSONRE.FindAllStringSubmatch(raw, -1) {
		var p ldProduct
		if err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &p); err != nil {
			continue
		}
		if t, _ := p.Type.(string); t == "Product" {
			return &p
		}
	}
	return nil
}

// parseFacts reads every <dt>/<dd> pair of the "Kenmerken" definition lists
// into a map keyed by lower-case label. The first value of a label wins.
func parseFacts(raw string) map[string]string {
	facts := map[string]string{}
	for _, dl := range dlRE.FindAllStringSubmatch(raw, -1) {
		for _, item := range dtSplitRE.Split(dl[1], -1)[1:] {
			parts := ddSplitRE.Split(item, 2)
			if len(parts) != 2 {
				continue
			}
			k := strings.ToLower(cleanText(parts[0]))
			v := cleanText(parts[1])
			if _, ok := facts[k]; !ok && k != "" {
				facts[k] = v
			}
		}
	}
	return facts
}

func cleanText(s string) string {
	s = tagRE.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, " ", " ")
	return strings.TrimSpace(spaceRE.ReplaceAllString(s, " "))
}

// addressFromName strips the trailing city from a unit name such as
// "Melkwegstraat 41 H 's-gravenhage", using the city at the end of the URL
// slug ("melkwegstraat-41h-s-gravenhage-186427") to know how many words to
// drop. Names of the form "Street 1  City" split on the double space.
func addressFromName(name, rawURL string) string {
	if i := strings.Index(name, "  "); i > 0 {
		return strings.TrimSpace(name[:i])
	}
	name = strings.TrimSpace(name)
	slug := ""
	if segs := pathSegments(rawURL); len(segs) > 0 {
		if m := unitSlugRE.FindStringSubmatch(segs[len(segs)-1]); m != nil {
			slug = m[1]
		}
	}
	words := strings.Fields(name)
	if slug == "" || len(words) < 2 {
		return name
	}
	best := 0
	for k := 1; k < len(words); k++ {
		suffix := normalizeSlug(strings.Join(words[len(words)-k:], " "))
		rest := strings.Join(words[:len(words)-k], " ")
		if suffix != "" && strings.HasSuffix(slug, "-"+suffix) && strings.ContainsAny(rest, "0123456789") {
			best = k
		}
	}
	if best == 0 {
		return name
	}
	return strings.Join(words[:len(words)-best], " ")
}

func normalizeSlug(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "’", "")
	return strings.Trim(nonSlugRE.ReplaceAllString(s, "-"), "-")
}

// parseStatus reads the unit status code the page passes to its analytics
// (getStatusName in the page script), falling back to the "Status" fact.
func parseStatus(raw, fact string) string {
	if m := statusCodeRE.FindStringSubmatch(raw); m != nil {
		switch m[1] {
		case "1", "5": // "nieuw": open for applications
			return "available"
		case "2":
			return "rented"
		case "3":
			return "rented_subject_to_conditions"
		case "4":
			return "under_offer" // "gereserveerd"
		}
	}
	switch v := strings.ToLower(strings.TrimSpace(fact)); v {
	case "":
		return ""
	case "te huur", "beschikbaar", "nieuw":
		return "available"
	case "verhuurd":
		return "rented"
	case "verhuurd onder voorbehoud":
		return "rented_subject_to_conditions"
	case "gereserveerd", "in optie":
		return "under_offer"
	default:
		return v
	}
}

// parseCoordinates reads the unit location from the "search nearby" link,
// e.g. /nl/woning-zoeken?...&latitude=52.07&longitude=5.09.
func parseCoordinates(raw string) (float64, float64) {
	m := searchLinkRE.FindStringSubmatch(raw)
	if m == nil {
		return 0, 0
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		return 0, 0
	}
	q := u.Query()
	lat, err1 := strconv.ParseFloat(q.Get("latitude"), 64)
	lon, err2 := strconv.ParseFloat(q.Get("longitude"), 64)
	if err1 != nil || err2 != nil || lat == 0 || lon == 0 {
		return 0, 0
	}
	return lat, lon
}

// parseIncome reads the gross monthly income the page asks for, for a single
// earner and for two earners ("Kan ik deze woning huren?").
func parseIncome(raw string) (single, couple float64) {
	m := incomeRE.FindStringSubmatch(raw)
	if m == nil {
		return 0, 0
	}
	for _, item := range incomeItemRE.Split(m[1], -1)[1:] {
		text := strings.ToLower(cleanText(item))
		v := parseAmount(text)
		switch {
		case v == 0:
		case strings.Contains(text, "tweeverdieners"):
			couple = v
		case strings.Contains(text, "één inkomen"), strings.Contains(text, "een inkomen"):
			single = v
		}
	}
	return single, couple
}

// parseDeposit returns the deposit in euros when the page states one amount
// or a single number of months; ranges such as "1 of 2 maand(en)" stay 0.
func parseDeposit(v string, rent float64) float64 {
	if strings.Contains(v, "€") {
		return parseAmount(v)
	}
	if strings.Contains(strings.ToLower(v), " of ") {
		return 0
	}
	if m := monthsRE.FindStringSubmatch(v); m != nil && rent > 0 {
		n, _ := strconv.Atoi(m[1])
		return float64(n) * rent
	}
	return 0
}

// parseAvailableFrom turns "19 december 2026" into "2026-12-19"; other
// values are kept as written.
func parseAvailableFrom(v string) string {
	v = strings.TrimSpace(v)
	m := dutchDateRE.FindStringSubmatch(v)
	if m == nil {
		return v
	}
	month, ok := dutchMonths[strings.ToLower(m[2])]
	if !ok {
		return v
	}
	day, _ := strconv.Atoi(m[1])
	year, _ := strconv.Atoi(m[3])
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// parseAmount reads the first Dutch-formatted number in s, e.g. "€ 1.725,-"
// gives 1725 and "85,5 m²" gives 85.5.
func parseAmount(s string) float64 {
	tok := numberRE.FindString(s)
	if tok == "" {
		return 0
	}
	tok = strings.ReplaceAll(tok, ".", "")
	tok = strings.ReplaceAll(tok, ",", ".")
	f, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0
	}
	return f
}

func anyNumber(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return parseAmount(n)
		}
		return f
	}
	return 0
}

func euro(v float64) string {
	return "€ " + strconv.FormatFloat(v, 'f', -1, 64)
}
