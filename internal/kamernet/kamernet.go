// Package kamernet discovers and fetches rental listings (rooms, studios,
// apartments) from kamernet.nl.
//
// Discovery reads the public sitemaps only: the sitemap index lists one
// nationwide listings sitemap (/sitemap/listings) that holds every listing
// detail page. The per-city sitemaps (/sitemap/<city>/<n>) only hold search
// landing pages, so discovery is nationwide and the city is taken from each
// listing URL. Search endpoints disallowed by robots.txt are never called.
//
// Details come from the __NEXT_DATA__ JSON embedded in the server-rendered
// detail page; only the energy label is read from the rendered HTML.
package kamernet

import (
	"bytes"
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
	"time"

	"github.com/sc0vu/funda-cli/internal/client"
	"github.com/sc0vu/funda-cli/internal/model"
)

const (
	// Key is the stable source name stored in every row.
	Key = "kamernet"
	// SitemapIndex is the sitemap index advertised in robots.txt.
	SitemapIndex = "https://kamernet.nl/sitemap.xml"

	baseURL = "https://kamernet.nl"
	// maxSitemaps caps how many listings sitemaps one sync reads.
	maxSitemaps = 20
)

var (
	nextDataRE = regexp.MustCompile(`(?s)<script id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	energyRE   = regexp.MustCompile(`>\s*Energielabel\s+([A-Ga-g](?:\+{1,4})?)\s*<`)
	digitsRE   = regexp.MustCompile(`^[0-9]+$`)
)

// Source implements the listing-source contract for Kamernet.
type Source struct{}

func (Source) Key() string          { return Key }
func (Source) Categories() []string { return []string{"rent"} }

// CityScoped is false: one nationwide listings sitemap covers every city.
func (Source) CityScoped() bool { return false }

// Sync discovers all Kamernet listings from the nationwide listings sitemap.
// city is ignored (the sitemap is not split by city); each ref carries the
// city from its URL.
func (Source) Sync(ctx context.Context, profile string, timeout time.Duration, _ string, category string) ([]model.ListingRef, error) {
	return Sync(ctx, profile, timeout, category)
}

// Fetch loads one listing's details.
func (Source) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	return Fetch(ctx, profile, timeout, ref)
}

// Sync reads the sitemap index, then each listings sitemap it names.
func Sync(ctx context.Context, profile string, timeout time.Duration, category string) ([]model.ListingRef, error) {
	switch category {
	case "", "all", "rent":
	default:
		return nil, fmt.Errorf("kamernet supports rent listings only, not %q", category)
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return nil, err
	}
	body, err := c.Get(ctx, SitemapIndex, defaultHeaders())
	if err != nil {
		return nil, fmt.Errorf("kamernet sitemap index: %w", err)
	}
	maps, err := parseSitemapIndex(body)
	if err != nil {
		return nil, err
	}
	if len(maps) > maxSitemaps {
		maps = maps[:maxSitemaps]
	}
	now := time.Now().UTC()
	seen := map[string]bool{}
	var refs []model.ListingRef
	for _, u := range maps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body, err := c.Get(ctx, u, defaultHeaders())
		if err != nil {
			return nil, fmt.Errorf("kamernet sitemap %s: %w", u, err)
		}
		page, err := parseListingsSitemap(body, now)
		if err != nil {
			return nil, fmt.Errorf("kamernet sitemap %s: %w", u, err)
		}
		for _, r := range page {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
			refs = append(refs, r)
		}
	}
	if len(refs) == 0 {
		return nil, errors.New("kamernet: no listing links found in the listings sitemaps")
	}
	return refs, nil
}

// Fetch loads and parses one listing detail page.
func Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	if ref.URL == "" {
		return model.Listing{}, nil, fmt.Errorf("kamernet listing %s has no URL", ref.ID)
	}
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return model.Listing{}, nil, err
	}
	body, err := c.Get(ctx, ref.URL, defaultHeaders())
	if err != nil {
		return model.Listing{}, nil, err
	}
	return parseDetail(body, ref, time.Now().UTC())
}

// ListingID returns the numeric Kamernet listing ID from a detail URL such
// as https://kamernet.nl/huren/kamer-amsterdam/nieuwe-laan/kamer-2040253
// ("2040253"), or "" if raw is not a Dutch listing detail URL.
func ListingID(raw string) string {
	id, _, _, ok := parseListingURL(raw)
	if !ok {
		return ""
	}
	return id
}

// parseListingURL accepts only Dutch detail URLs of the form
// /huren/<type>-<city>/<street>/<type>-<id> and returns the ID, the city
// slug and the canonical URL (no query, fragment or trailing slash).
func parseListingURL(raw string) (id, city, canonical string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", "", false
	}
	if host := strings.ToLower(u.Host); host != "kamernet.nl" && host != "www.kamernet.nl" {
		return "", "", "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "huren" {
		return "", "", "", false
	}
	last := parts[3]
	i := strings.LastIndex(last, "-")
	if i <= 0 {
		return "", "", "", false
	}
	kind, id := last[:i], last[i+1:]
	if !digitsRE.MatchString(id) {
		return "", "", "", false
	}
	city, found := strings.CutPrefix(parts[1], kind+"-")
	if !found || city == "" || parts[2] == "" {
		return "", "", "", false
	}
	return id, strings.ToLower(city), baseURL + "/" + strings.Join(parts, "/"), true
}

type sitemapIndexXML struct {
	Sitemaps []struct {
		Loc string `xml:"loc"`
	} `xml:"sitemap"`
}

// parseSitemapIndex returns the listings sitemap URLs named in the index.
// The per-city sitemaps are skipped: they only hold search landing pages.
func parseSitemapIndex(body []byte) ([]string, error) {
	var idx sitemapIndexXML
	if err := xml.Unmarshal(trimBOM(body), &idx); err != nil {
		return nil, fmt.Errorf("kamernet sitemap index: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range idx.Sitemaps {
		loc := strings.TrimSpace(s.Loc)
		u, err := url.Parse(loc)
		if err != nil {
			continue
		}
		p := strings.Trim(u.Path, "/")
		if p != "sitemap/listings" && !strings.HasPrefix(p, "sitemap/listings/") {
			continue
		}
		if !seen[loc] {
			seen[loc] = true
			out = append(out, loc)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("kamernet sitemap index: no listings sitemap found")
	}
	return out, nil
}

type urlSetXML struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
		Links   []struct {
			Rel      string `xml:"rel,attr"`
			Hreflang string `xml:"hreflang,attr"`
			Href     string `xml:"href,attr"`
		} `xml:"http://www.w3.org/1999/xhtml link"`
	} `xml:"url"`
}

// parseListingsSitemap turns a listings sitemap into refs. Each listing
// appears once per language; the Dutch URL is used as the canonical one and
// duplicates are dropped. Non-listing URLs are ignored.
func parseListingsSitemap(body []byte, now time.Time) ([]model.ListingRef, error) {
	var set urlSetXML
	if err := xml.Unmarshal(trimBOM(body), &set); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var refs []model.ListingRef
	for _, e := range set.URLs {
		candidates := []string{e.Loc}
		for _, l := range e.Links {
			if strings.EqualFold(l.Hreflang, "nl") {
				candidates = append(candidates, l.Href)
			}
		}
		for _, cand := range candidates {
			id, city, canonical, ok := parseListingURL(cand)
			if !ok {
				continue
			}
			if !seen[id] {
				seen[id] = true
				refs = append(refs, model.ListingRef{
					Source:          Key,
					ID:              id,
					URL:             canonical,
					City:            city,
					TransactionType: "rent",
					LastMod:         strings.TrimSpace(e.LastMod),
					FirstSeenAt:     now,
					LastSeenAt:      now,
				})
			}
			break
		}
	}
	if len(refs) == 0 {
		return nil, errors.New("no listing links found")
	}
	return refs, nil
}

type nextData struct {
	Props struct {
		PageProps struct {
			HasError404     bool `json:"hasError404"`
			TargetPageProps struct {
				ListingDetails *listingDetails `json:"listingDetails"`
			} `json:"targetPageProps"`
		} `json:"pageProps"`
	} `json:"props"`
}

type listingDetails struct {
	ListingID             json.Number `json:"listingId"`
	NumOfBedrooms         *int        `json:"numOfBedrooms"`
	NumOfRooms            *int        `json:"numOfRooms"`
	ComputedCityName      string      `json:"computedCityName"`
	CitySlug              string      `json:"citySlug"`
	ComputedStreetName    string      `json:"computedStreetName"`
	SurfaceArea           *float64    `json:"surfaceArea"`
	PostalCode            *string     `json:"postalCode"`
	PostalCodeLat         *float64    `json:"postalCodeLat"`
	PostalCodeLong        *float64    `json:"postalCodeLong"`
	AvailabilityStartDate *string     `json:"availabilityStartDate"`
	AvailabilityEndDate   *string     `json:"availabilityEndDate"`
	RentalPrice           *float64    `json:"rentalPrice"`
	TotalRentalPrice      *float64    `json:"totalRentalPrice"`
	AgencyFee             *float64    `json:"agencyFee"`
	AgencyFeeDescription  *string     `json:"agencyFeeDescriptionNL"`
	RegistrationCost      *float64    `json:"registrationCost"`
	Deposit               *float64    `json:"deposit"`
	IsActive              bool        `json:"isActive"`
	IsBlocked             bool        `json:"isBlocked"`
	UtilitiesIncluded     *bool       `json:"utilitiesIncluded"`
}

// parseDetail maps a detail page to a Listing and, when any rental terms are
// present, RentalDetails. A page flagged as 404 yields *client.HTTPStatusError
// so the lifecycle treats it like a removed listing.
func parseDetail(body []byte, ref model.ListingRef, now time.Time) (model.Listing, *model.RentalDetails, error) {
	m := nextDataRE.FindSubmatch(body)
	if m == nil {
		return model.Listing{}, nil, errors.New("kamernet: detail page has no __NEXT_DATA__ (redesign, login wall or bot challenge?)")
	}
	var nd nextData
	if err := json.Unmarshal(m[1], &nd); err != nil {
		return model.Listing{}, nil, fmt.Errorf("kamernet: decode __NEXT_DATA__: %w", err)
	}
	if nd.Props.PageProps.HasError404 {
		return model.Listing{}, nil, &client.HTTPStatusError{Code: http.StatusNotFound, Status: "404 Not Found"}
	}
	d := nd.Props.PageProps.TargetPageProps.ListingDetails
	if d == nil {
		return model.Listing{}, nil, errors.New("kamernet: detail page has no listingDetails")
	}
	if got := d.ListingID.String(); ref.ID != "" && got != "" && got != ref.ID {
		return model.Listing{}, nil, fmt.Errorf("kamernet: page shows listing %s, want %s", got, ref.ID)
	}

	l := model.Listing{
		Source:          Key,
		ID:              ref.ID,
		URL:             ref.URL,
		TransactionType: "rent",
		City:            ref.City,
		Address:         strings.TrimSpace(d.ComputedStreetName),
		Price:           num(d.RentalPrice),
		LivingArea:      num(d.SurfaceArea),
		Latitude:        num(d.PostalCodeLat),
		Longitude:       num(d.PostalCodeLong),
		FetchedAt:       now.Format(time.RFC3339),
	}
	if l.ID == "" {
		l.ID = d.ListingID.String()
	}
	if l.City == "" {
		l.City = strings.ToLower(strings.TrimSpace(d.CitySlug))
	}
	if l.City == "" {
		l.City = strings.ToLower(strings.TrimSpace(d.ComputedCityName))
	}
	if l.Price == 0 {
		l.Price = num(d.TotalRentalPrice)
	}
	if d.PostalCode != nil {
		l.PostalCode = model.NormalizePostcode(*d.PostalCode)
	}
	if d.NumOfBedrooms != nil {
		l.Bedrooms = *d.NumOfBedrooms
	}
	if d.NumOfRooms != nil {
		l.Rooms = *d.NumOfRooms
	}
	if e := energyRE.FindSubmatch(body); e != nil {
		l.EnergyLabel = strings.ToUpper(string(e[1]))
	}
	if d.IsActive && !d.IsBlocked {
		l.Status = "available"
	} else {
		l.Status = "unavailable"
	}

	rd := &model.RentalDetails{
		Source:        Key,
		ListingID:     l.ID,
		Deposit:       num(d.Deposit),
		AvailableFrom: datePart(d.AvailabilityStartDate),
		RawConditions: rawConditions(l.Price, d),
	}
	if rd.Deposit == 0 && rd.AvailableFrom == "" && rd.RawConditions == "" {
		rd = nil
	}
	return l, rd, nil
}

// rawConditions summarises the payment terms the page shows under
// "Wat je betaalt", plus the availability period.
func rawConditions(price float64, d *listingDetails) string {
	var parts []string
	if price > 0 && d.UtilitiesIncluded != nil {
		gwe := "exclusief vaste lasten (excl. G/W/E)"
		if *d.UtilitiesIncluded {
			gwe = "inclusief vaste lasten (incl. G/W/E)"
		}
		parts = append(parts, fmt.Sprintf("huur € %s per maand %s", money(price), gwe))
	}
	if v := num(d.Deposit); v > 0 {
		parts = append(parts, "borg € "+money(v))
	}
	if v := num(d.AgencyFee); v > 0 {
		s := "extra kosten € " + money(v)
		if d.AgencyFeeDescription != nil && strings.TrimSpace(*d.AgencyFeeDescription) != "" {
			s += " (" + strings.TrimSpace(*d.AgencyFeeDescription) + ")"
		}
		parts = append(parts, s)
	}
	if v := num(d.RegistrationCost); v > 0 {
		parts = append(parts, "inschrijfkosten € "+money(v))
	}
	if from := datePart(d.AvailabilityStartDate); from != "" {
		s := "beschikbaar vanaf " + from
		if to := datePart(d.AvailabilityEndDate); to != "" {
			s += " tot " + to
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "; ")
}

func num(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

func money(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// datePart turns "2026-12-01T00:00:00" into "2026-12-01".
func datePart(v *string) string {
	if v == nil {
		return ""
	}
	s := strings.TrimSpace(*v)
	if i := strings.IndexByte(s, 'T'); i > 0 {
		s = s[:i]
	}
	return s
}

func trimBOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
}

func defaultHeaders() http.Header {
	h := http.Header{}
	h.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	h.Set("accept-language", "nl-NL,nl;q=0.9,en;q=0.8")
	return h
}
