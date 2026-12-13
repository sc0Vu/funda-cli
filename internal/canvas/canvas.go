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
	now := time.Now().UTC()
	var refs []model.ListingRef
	for _, b := range buildings {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := getPage(ctx, c, b.URL)
		if err != nil {
			return nil, fmt.Errorf("canvas building %s: %w", b.URL, err)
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
	if len(refs) == 0 && city == "" {
		return nil, errors.New("canvas: no floor plans found on any building page")
	}
	return dedupe(refs), nil
}

// Fetch loads the listing's building page and returns its floor plan. A
// floor plan that is no longer on the page is reported as HTTP 404, so the
// lifecycle treats it like a removed listing.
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
	l, ok := ListingFromBuilding(ParseBuilding(body), ref)
	if !ok {
		return model.Listing{}, nil, &client.HTTPStatusError{Code: http.StatusNotFound, Status: "404 Not Found (floor plan not on building page)"}
	}
	l.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	return l, nil, nil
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
// city. It returns an error when the sitemap has none at all.
func ParseSitemap(body []byte, city string) ([]Building, error) {
	var set urlset
	if err := xml.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("canvas sitemap: %w", err)
	}
	want := normalizeCity(city)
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
		out = append(out, Building{URL: loc, City: segs[3], LastMod: strings.TrimSpace(u.LastMod)})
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
	numberRE   = regexp.MustCompile(`[0-9]+(?:[.,][0-9]+)?`)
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

	// Each floor plan's fields start at "overwriteName" and run to the next.
	idx := indexAll(f, `"overwriteName":{"value":`)
	seen := map[string]bool{}
	for n, start := range idx {
		end := len(f)
		if n+1 < len(idx) {
			end = idx[n+1]
		}
		seg := f[start:end]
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
// "41 – 49" gives its lower bound. A comma is a decimal separator.
func firstNumber(s string) float64 {
	m := numberRE.FindString(s)
	if m == "" {
		return 0
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", "."), 64)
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
