// Package canvas discovers and parses rental room types from
// canvas-world.com, Greystar's Canvas Student / Canvas Living buildings.
//
// Discovery reads the public sitemap for Dutch building pages
// (/en/locations/netherlands/<city>/<building>) and then each building
// page. The pages are Next.js server components: their data arrives in
// self.__next_f.push([1,"..."]) script chunks. Each floor plan (room type)
// in that data has a numeric ID, a name, an area, a monthly price and a
// unitsAvailable count. One floor plan is one listing; its URL is the
// building page with a #floorplan-<id> fragment.
//
// Per-unit availability lives in RentCafe (securerc.co.uk), which sits
// behind a Cloudflare challenge and is not used. Floor plans without a
// numeric ID (some buildings use another page template) are skipped.
//
// A floor plan whose page gives no unitsAvailable count gets an empty
// status, which the lifecycle treats as unknown: such plans are stored and
// searchable but never raise an availability alert.
//
// Sync skips a building page that fails to load (with a warning) and keeps
// the others; it fails only when every building page failed. Fetch reports
// HTTP 404 only when the building page has floor plans but not this one; a
// page without any floor plans is an error, so a layout change or an
// interstitial does not mark every plan removed.
package canvas

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
	Key = "canvas"

	baseURL = "https://www.canvas-world.com"
	// SitemapURL is the sitemap named in robots.txt.
	SitemapURL = baseURL + "/sitemap.xml"

	// pageTTL is how long the sitemap and a building page are reused:
	// every floor plan of a building comes from the same page.
	pageTTL = 10 * time.Minute
)

// Source implements the listing-source interface used by internal/sources.
type Source struct{}

func (Source) Key() string          { return Key }
func (Source) Categories() []string { return []string{"rent"} }

// CityScoped is true: Sync returns one city's buildings, so the monitor
// syncs each watch city. The sitemap and building pages are cached, so
// several cities in one cycle cost no extra requests.
func (Source) CityScoped() bool { return true }

func (Source) Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	return Sync(ctx, profile, timeout, city, category)
}

func (Source) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	return Fetch(ctx, profile, timeout, ref)
}

// Sync reads the sitemap, then each Dutch building page, and returns one
// ref per floor plan.
func Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error) {
	switch category {
	case "", "all", "rent":
	default:
		return nil, fmt.Errorf("canvas: unsupported category %q (only rent)", category)
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return nil, err
	}
	body, err := getPage(ctx, c, SitemapURL)
	if err != nil {
		return nil, fmt.Errorf("canvas sitemap: %w", err)
	}
	buildings, err := ParseSitemap(body, city)
	if err != nil {
		return nil, err
	}
	refs, err := collectRefs(ctx, buildings, func(ctx context.Context, u string) ([]byte, error) {
		return getPage(ctx, c, u)
	}, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 && city == "" {
		return nil, errors.New("canvas: no floor plans found on any building page")
	}
	return refs, nil
}

// collectRefs loads each building page with get and returns one ref per
// floor plan. A building page that fails is skipped with a warning; the
// last error is returned only when every building page failed.
func collectRefs(ctx context.Context, buildings []Building, get func(context.Context, string) ([]byte, error), now time.Time) ([]model.ListingRef, error) {
	log := logging.For(ctx, logging.ComponentSync)
	var refs []model.ListingRef
	var lastErr error
	failed := 0
	for _, b := range buildings {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := get(ctx, b.URL)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			failed++
			lastErr = fmt.Errorf("canvas building %s: %w", b.URL, err)
			log.Warn("canvas: skipping building page", "url", b.URL, "err", err)
			continue
		}
		for _, p := range ParseBuilding(page).Plans {
			refs = append(refs, model.ListingRef{
				Source:          Key,
				ID:              p.ID,
				URL:             b.URL + "#floorplan-" + p.ID,
				City:            b.City,
				TransactionType: "rent",
				LastMod:         b.LastMod,
				FirstSeenAt:     now,
				LastSeenAt:      now,
			})
		}
	}
	if len(buildings) > 0 && failed == len(buildings) {
		return nil, lastErr
	}
	return dedupe(refs), nil
}

// Fetch loads the listing's building page and returns its floor plan. A
// floor plan that is no longer on the page is reported as HTTP 404, so the
// lifecycle treats it like a removed listing. A page with no floor plans at
// all is a plain error (status unknown), not a 404.
func Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	page := ref.URL
	if i := strings.IndexByte(page, '#'); i >= 0 {
		page = page[:i]
	}
	if page == "" {
		return model.Listing{}, nil, errors.New("canvas: listing has no URL")
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return model.Listing{}, nil, err
	}
	body, err := getPage(ctx, c, page)
	if err != nil {
		return model.Listing{}, nil, err
	}
	l, err := listingFromPage(body, page, ref)
	if err != nil {
		return model.Listing{}, nil, err
	}
	l.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	return l, nil, nil
}

// listingFromPage returns ref's floor plan from building page body (served
// at page). It reports HTTP 404 only when the page has floor plans but not
// this one: zero plans means a layout change, an interstitial or a partial
// page, which must not mark every plan removed.
func listingFromPage(body []byte, page string, ref model.ListingRef) (model.Listing, error) {
	b := ParseBuilding(body)
	if len(b.Plans) == 0 {
		return model.Listing{}, fmt.Errorf("canvas: no floor plans on %s (page layout changed?)", page)
	}
	l, ok := ListingFromBuilding(b, ref)
	if !ok {
		return model.Listing{}, &client.HTTPStatusError{Code: http.StatusNotFound, Status: "404 Not Found (floor plan not on building page)"}
	}
	return l, nil
}

func headers(accept string) http.Header {
	h := http.Header{}
	h.Set("accept", accept)
	h.Set("accept-language", "en-GB,en;q=0.9,nl;q=0.8")
	return h
}

// --- page cache --------------------------------------------------------------

var cache = struct {
	sync.Mutex
	pages map[string]cachedPage
}{pages: map[string]cachedPage{}}

type cachedPage struct {
	body []byte
	at   time.Time
}

func getPage(ctx context.Context, c *client.Client, u string) ([]byte, error) {
	cache.Lock()
	p, ok := cache.pages[u]
	cache.Unlock()
	if ok && time.Since(p.at) < pageTTL {
		return p.body, nil
	}
	body, err := c.Get(ctx, u, headers("text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"))
	if err != nil {
		return nil, err
	}
	cache.Lock()
	cache.pages[u] = cachedPage{body: body, at: time.Now()}
	cache.Unlock()
	return body, nil
}

// --- discovery ---------------------------------------------------------------

// Building is one Dutch building page from the sitemap.
type Building struct {
	URL, City, LastMod string
}

type urlset struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"url"`
}

// ParseSitemap returns the English Dutch building pages
// (/en/locations/netherlands/<city>/<building>), optionally limited to one
// city. Building.City is city as given (lower case, trimmed), because the
// store matches watch cities exactly; without a city it is the URL slug
// with "-" as a space ("den-haag" gives "den haag", as Funda stores it). It
// returns an error when the sitemap has none at all.
func ParseSitemap(body []byte, city string) ([]Building, error) {
	var set urlset
	if err := xml.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("canvas sitemap: %w", err)
	}
	want := normalizeCity(city)
	given := strings.ToLower(strings.TrimSpace(city))
	seen := map[string]bool{}
	var out []Building
	total := 0
	for _, u := range set.URLs {
		segs := pathSegments(u.Loc)
		if len(segs) != 5 || segs[0] != "en" || segs[1] != "locations" || segs[2] != "netherlands" {
			continue
		}
		total++
		loc := baseURL + "/" + strings.Join(segs, "/")
		if seen[loc] || (want != "" && segs[3] != want) {
			continue
		}
		seen[loc] = true
		name := given
		if name == "" {
			name = strings.ReplaceAll(segs[3], "-", " ")
		}
		out = append(out, Building{URL: loc, City: name, LastMod: strings.TrimSpace(u.LastMod)})
	}
	if total == 0 {
		return nil, errors.New("canvas: no Dutch building pages found in sitemap")
	}
	return out, nil
}

func pathSegments(raw string) []string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.HasSuffix(strings.ToLower(u.Host), "canvas-world.com") {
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

var nonSlugRE = regexp.MustCompile(`[^a-z0-9]+`)

func normalizeCity(city string) string {
	s := strings.ToLower(strings.TrimSpace(city))
	return strings.Trim(nonSlugRE.ReplaceAllString(s, "-"), "-")
}

func dedupe(refs []model.ListingRef) []model.ListingRef {
	seen := map[string]bool{}
	out := refs[:0]
	for _, r := range refs {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		out = append(out, r)
	}
	return out
}

// --- building page -----------------------------------------------------------

// BuildingPage is what a building page says about the building and its
// floor plans.
type BuildingPage struct {
	Name, Address, PostalCode string
	Plans                     []Plan
}

// Plan is one floor plan (room type).
type Plan struct {
	ID, Name, Category string
	Area, Price        float64
	// UnitsAvailable is -1 when the page gives no count.
	UnitsAvailable int
}

var (
	chunkRE    = regexp.MustCompile(`(?s)self\.__next_f\.push\(\[1,"(.*?)"\]\)`)
	planIDRE   = regexp.MustCompile(`/Floor-Plan/([0-9]{5,})/`)
	numberRE   = regexp.MustCompile(`[0-9][0-9.,]*`)
	groupedRE  = regexp.MustCompile(`^[0-9]{1,3}([.,][0-9]{3})+$`)
	categoryRE = regexp.MustCompile(`"selectFloorPlanCategory":\{"jsonValue":\{[^{}]*"name":"([^"]*)"`)
	bedsRE     = regexp.MustCompile(`(?i)\b([1-9])[ -]?(?:bed|bedroom|slaapkamer)`)
)

// flight joins the page's server-component chunks into one string.
func flight(body []byte) string {
	var b strings.Builder
	for _, m := range chunkRE.FindAllSubmatch(body, -1) {
		var s string
		if err := json.Unmarshal(append(append([]byte{'"'}, m[1]...), '"'), &s); err != nil {
			continue
		}
		b.WriteString(s)
	}
	return b.String()
}

// fieldValue returns the string or number in `"key":{"value":...}` within
// s, or "" when absent, null or a reference to other data ("$...").
func fieldValue(s, key string) string {
	i := strings.Index(s, `"`+key+`":{"value":`)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key)+12:]
	if strings.HasPrefix(rest, `"`) {
		var v string
		if err := json.NewDecoder(strings.NewReader(rest)).Decode(&v); err != nil || strings.HasPrefix(v, "$") {
			return ""
		}
		return strings.TrimSpace(v)
	}
	end := strings.IndexAny(rest, ",}")
	if end < 0 {
		return ""
	}
	v := strings.TrimSpace(rest[:end])
	if v == "null" {
		return ""
	}
	return v
}

// ParseBuilding reads the building and its floor plans from a building
// page. Floor plans without a numeric ID are skipped.
func ParseBuilding(body []byte) BuildingPage {
	f := flight(body)
	// A building page carries one address and postcode (the building's own
	// contact block). marketingName sits next to propertyID; other
	// marketingName fields on the page belong to linked buildings.
	out := BuildingPage{
		Address:    fieldValue(f, "address"),
		PostalCode: model.NormalizePostcode(fieldValue(f, "postalCode")),
	}
	if i := strings.Index(f, `"propertyID":{"value":`); i >= 0 {
		out.Name = fieldValue(f[i:min(len(f), i+2000)], "marketingName")
	}

	// Each floor plan is the JSON object around its "overwriteName" key;
	// its fields are read only within that object, whatever the key order.
	seen := map[string]bool{}
	for _, seg := range planObjects(f) {
		m := planIDRE.FindStringSubmatch(seg)
		if m == nil || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		p := Plan{
			ID:             m[1],
			Name:           fieldValue(seg, "overwriteName"),
			Area:           firstNumber(fieldValue(seg, "floorPlanArea")),
			Price:          planPrice(fieldValue(seg, "price")),
			UnitsAvailable: -1,
		}
		if c := categoryRE.FindStringSubmatch(seg); c != nil {
			p.Category = c[1]
		}
		if u := fieldValue(seg, "unitsAvailable"); u != "" {
			if n, err := strconv.Atoi(u); err == nil && n >= 0 {
				p.UnitsAvailable = n
			}
		}
		out.Plans = append(out.Plans, p)
	}
	return out
}

const overwriteNameKey = `"overwriteName":{"value":`

// planObjects returns the text of each floor-plan object in the flight
// data: for every "overwriteName" key, the innermost enclosing JSON object
// that holds a /Floor-Plan/<id>/ URL. The search widens to outer objects
// (the name may sit in a nested "fields" object) but never to one that
// holds another plan's name, so a plan without a numeric ID gives an
// object without one and is skipped. The scan stays within the key's
// flight row (rows are newline-separated and raw text rows are not JSON).
func planObjects(f string) []string {
	var out []string
	for _, key := range indexAll(f, overwriteNameKey) {
		rowStart := strings.LastIndexByte(f[:key], '\n') + 1
		rowEnd := len(f)
		if i := strings.IndexByte(f[key:], '\n'); i >= 0 {
			rowEnd = key + i
		}
		opens := enclosingOpens(f[rowStart:key])
		if len(opens) == 0 {
			// Bare fields with no object around them: the row is the plan
			// if it names only one.
			if row := f[rowStart:rowEnd]; strings.Count(row, overwriteNameKey) == 1 && planIDRE.MatchString(row) {
				out = append(out, row)
			}
			continue
		}
		for _, o := range opens {
			start := rowStart + o
			obj := f[start : start+objectEnd(f[start:rowEnd])]
			if start+len(obj) <= key {
				continue // a brace inside a string fooled the backward count
			}
			if strings.Count(obj, overwriteNameKey) > 1 {
				break
			}
			if planIDRE.MatchString(obj) {
				out = append(out, obj)
				break
			}
		}
	}
	return out
}

// enclosingOpens returns the positions of the '{' that enclose the end of
// s, innermost first, by counting braces backwards (at most four levels).
func enclosingOpens(s string) []int {
	var out []int
	depth := 0
	for i := len(s) - 1; i >= 0 && len(out) < 4; i-- {
		switch s[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				out = append(out, i)
			} else {
				depth--
			}
		}
	}
	return out
}

// objectEnd returns the length of the JSON object at the start of s
// (s[0] == '{'), up to and including its matching '}', ignoring braces
// inside strings. An unclosed object runs to the end of s.
func objectEnd(s string) int {
	depth := 0
	inStr, esc := false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case ch == '\\':
				esc = true
			case ch == '"':
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

func indexAll(s, sub string) []int {
	var out []int
	for off := 0; ; {
		i := strings.Index(s[off:], sub)
		if i < 0 {
			return out
		}
		out = append(out, off+i)
		off += i + len(sub)
	}
}

// planPrice parses prices such as "000=1043" (a lease-option code, then the
// monthly rent). Zero means unknown.
func planPrice(raw string) float64 {
	if i := strings.LastIndexByte(raw, '='); i >= 0 {
		raw = raw[i+1:]
	}
	return firstNumber(raw)
}

// firstNumber returns the first number in s, so a range such as "19-23" or
// "41 – 49" gives its lower bound. The decimal separator is whichever of
// "." or "," comes last and is followed by one or two digits; otherwise
// separators group thousands: "19.6" is 19.6, "1.306" and "1,306" are
// 1306, "1,306.50" is 1306.5. Badly grouped numbers give 0.
func firstNumber(s string) float64 {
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
			return 0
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

// ListingFromBuilding returns the listing for ref's floor plan, and false
// when the page no longer has it.
func ListingFromBuilding(b BuildingPage, ref model.ListingRef) (model.Listing, bool) {
	for _, p := range b.Plans {
		if p.ID != ref.ID {
			continue
		}
		l := model.Listing{
			Source:          Key,
			ID:              ref.ID,
			URL:             ref.URL,
			TransactionType: "rent",
			City:            ref.City,
			Address:         joinNonEmpty(" – ", b.Address, p.Name),
			PostalCode:      b.PostalCode,
			Price:           p.Price,
			LivingArea:      p.Area,
			Bedrooms:        bedrooms(p.Name, p.Category),
		}
		switch {
		case p.UnitsAvailable > 0:
			l.Status = "available"
		case p.UnitsAvailable == 0:
			l.Status = "rented"
		}
		return l, true
	}
	return model.Listing{}, false
}

// bedrooms reads "1-bed", "2 Bedroom" and the like from a plan name; studios
// and unknown names give 0.
func bedrooms(name, category string) int {
	for _, s := range []string{name, category} {
		if m := bedsRE.FindStringSubmatch(s); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
		if strings.Contains(strings.ToLower(s), "one bedroom") {
			return 1
		}
	}
	return 0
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
