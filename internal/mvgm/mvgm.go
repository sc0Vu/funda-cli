package mvgm

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/client"
	"github.com/sc0vu/funda-cli/internal/model"
)

const baseURL = "https://ikwilhuren.nu"

var (
	objectHrefRE  = regexp.MustCompile(`(?i)href=["'](/object/[^"'#?]+)`)
	tagRE         = regexp.MustCompile(`(?s)<[^>]+>`)
	spaceRE       = regexp.MustCompile(`\s+`)
	euroRE        = regexp.MustCompile(`€\s*([0-9][0-9.]*)(?:,([0-9]{1,2}))?`)
	areaRE        = regexp.MustCompile(`(?i)Woonoppervlakte\s*([0-9]+(?:[.,][0-9]+)?)\s*m`)
	bedroomsRE    = regexp.MustCompile(`(?i)Slaapkamers\s*([0-9]+)`)
	energyRE      = regexp.MustCompile(`(?i)Energielabel\s*([A-G][+]{0,4})`)
	statusRE      = regexp.MustCompile(`(?i)Status\s*(Te huur|Verhuurd onder voorbehoud|Verhuurd|Gereserveerd)`)
	availableRE   = regexp.MustCompile(`(?i)Beschikbaar vanaf\s*([^|]+?)(?:Complex|Plattegrond|Kenmerken|$)`)
	postcodeRE    = regexp.MustCompile(`\b([1-9][0-9]{3})\s?([A-Z]{2})\b`)
	urlPostcodeRE = regexp.MustCompile(`(?i)/object/[^/]*?-([1-9][0-9]{3})([a-z]{2})-`)
	addressRE     = regexp.MustCompile(`(?i)(?:Te huur|Verhuurd onder voorbehoud|Verhuurd|Gereserveerd):\s*([^,]+),\s*([a-zA-ZÀ-ÿ' -]+)`)
	rentRE        = regexp.MustCompile(`(?:€|&euro;)(?:\s|&nbsp;)*([\d.]+)(?:,\d{2}|,-)?`)
	serviceRE     = regexp.MustCompile(`(?i)Servicekosten\s*€\s*([0-9][0-9.]*)`)
	depositRE     = regexp.MustCompile(`(?i)Waarborg\s*Vast inkomen:\s*€\s*([0-9][0-9.]*)`)
	annual42RE    = regexp.MustCompile(`(?i)(?:bruto[- ]jaarinkomen).*?42x\s+de\s+kale\s+maandhuur`)
	monthly35RE   = regexp.MustCompile(`(?i)(?:bruto[- ]maandinkomen).*?(?:3[,.]5|3\.5)\s*(?:x|keer).*?(?:huurprijs|kale maandhuur)`)
	genericMultRE = regexp.MustCompile(`(?i)([0-9]+(?:[,.][0-9]+)?)\s*(?:x|keer)\s+(?:de\s+)?(?:kale\s+)?maandhuur`)
	latitudeRE    = regexp.MustCompile(`(?i)["']?latitude["']?\s*[:=]\s*["']?(-?[0-9]+(?:\.[0-9]+)?)`)
	drawingMarkRE = regexp.MustCompile(`(?i)plattegrond(?:en)?|floor\s*plans?`)
	drawingEndRE  = regexp.MustCompile(`(?i)Kenmerken|Interesse\?|Complex`)
	drawingAttrRE = regexp.MustCompile(`(?i)\b(?:src|data-src|srcset|href)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	drawingExtRE  = regexp.MustCompile(`(?i)\.(?:jpe?g|png|webp|pdf|svg)$`)
	longitudeRE   = regexp.MustCompile(`(?i)["']?longitude["']?\s*[:=]\s*["']?(-?[0-9]+(?:\.[0-9]+)?)`)
)

func Sync(
	ctx context.Context,
	profile string,
	timeout time.Duration,
	city string,
) ([]model.ListingRef, error) {
	if city == "" {
		city = "utrecht"
	}

	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return nil, err
	}

	city = strings.ToLower(city)

	now := time.Now().UTC()
	seen := make(map[string]bool)
	refs := make([]model.ListingRef, 0)

	const maxPages = 200

	for page := 1; page <= maxPages; page++ {
		var u string

		if page == 1 {
			u = fmt.Sprintf(
				"%s/aanbod/%s/?lang=nl",
				baseURL,
				city,
			)
		} else {
			u = fmt.Sprintf(
				"%s/aanbod/%s/?lang=nl&page=%d",
				baseURL,
				city,
				page,
			)
		}

		body, err := c.Get(ctx, u, defaultHeaders())
		if err != nil {
			return nil, fmt.Errorf(
				"MVGM sync page %d: %w",
				page,
				err,
			)
		}

		matches := objectHrefRE.FindAllStringSubmatch(
			string(body),
			-1,
		)

		// No listing links means we've reached the end.
		if len(matches) == 0 {
			break
		}

		newOnPage := 0

		for _, m := range matches {
			path := html.UnescapeString(m[1])
			path = strings.TrimSuffix(path, "/") + "/"

			id := ListingID(path)
			if id == "" || seen[id] {
				continue
			}

			seen[id] = true
			newOnPage++

			refs = append(refs, model.ListingRef{
				Source:          "mvgm",
				ID:              id,
				URL:             baseURL + path,
				City:            city,
				TransactionType: "rent",
				FirstSeenAt:     now,
				LastSeenAt:      now,
			})
		}

		// Some sites repeat the last page or redirect out-of-range
		// page numbers back to an existing page.
		// Stop if this page gave us no new listing IDs.
		if newOnPage == 0 {
			break
		}
	}

	if len(refs) == 0 {
		return nil, fmt.Errorf(
			"MVGM: no listing links found for city %s",
			city,
		)
	}

	return refs, nil
}

func Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, model.RentalDetails, error) {
	c, err := client.NewClient(profile, timeout)
	if err != nil {
		return model.Listing{}, model.RentalDetails{}, err
	}
	body, final, err := c.GetFinal(ctx, ref.URL, defaultHeaders())
	if err != nil {
		return model.Listing{}, model.RentalDetails{}, err
	}
	if err := checkObjectPage(final); err != nil {
		return model.Listing{}, model.RentalDetails{}, err
	}
	raw := string(body)
	text := normalizeText(raw)

	l := model.Listing{Source: "mvgm", ID: ref.ID, URL: ref.URL, ContactURL: ContactURL(ref.URL), City: ref.City, TransactionType: "rent", FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	d := model.RentalDetails{Source: "mvgm", ListingID: ref.ID, RawConditions: extractIncomeBlock(text)}

	if m := addressRE.FindStringSubmatch(text); len(m) > 0 {
		l.Address = strings.TrimSpace(m[1])
		if l.City == "" {
			l.City = strings.TrimSpace(m[2])
		}
	}
	l.PostalCode = postcodeFromURL(ref.URL)
	if l.PostalCode == "" {
		if m := postcodeRE.FindStringSubmatch(text); len(m) > 0 {
			l.PostalCode = m[1] + m[2]
		}
	}
	l.Price = parseFirstNumber(rentRE, text)
	l.Latitude = parseCoordinate(latitudeRE, raw)
	l.Longitude = parseCoordinate(longitudeRE, raw)
	d.ServiceCost = parseFirstNumber(serviceRE, text)
	d.Deposit = parseFirstNumber(depositRE, text)
	if m := areaRE.FindStringSubmatch(text); len(m) > 0 {
		l.LivingArea = parseDutchFloat(m[1])
	}
	if m := bedroomsRE.FindStringSubmatch(text); len(m) > 0 {
		l.Bedrooms, _ = strconv.Atoi(m[1])
	}
	if m := energyRE.FindStringSubmatch(text); len(m) > 0 {
		l.EnergyLabel = m[1]
	}
	if m := statusRE.FindStringSubmatch(text); len(m) > 0 {
		l.Status = strings.ToLower(strings.TrimSpace(m[1]))
	}
	if m := availableRE.FindStringSubmatch(text); len(m) > 0 {
		d.AvailableFrom = strings.TrimSpace(m[1])
	}

	d.HasDrawing, d.DrawingURLs = parseDrawing(raw)

	d.IncomeMultiplier, d.IncomeBasis, d.IncomeRule = parseIncomeRule(text, l.Price)
	if l.Price > 0 && d.IncomeMultiplier > 0 {
		if d.IncomeBasis == "annual" {
			d.RequiredIncome = l.Price * d.IncomeMultiplier
		} else {
			d.RequiredIncome = l.Price * d.IncomeMultiplier * 12
		}
	}
	return l, d, nil
}

// checkObjectPage reports a listing that is gone: MVGM redirects the page
// of a withdrawn or let home to the listings overview (/aanbod/) instead of
// answering 404. Parsing that overview as the listing would store an empty
// listing with the first price on the page, so it counts as 410 Gone.
func checkObjectPage(final string) error {
	u, err := url.Parse(final)
	if err != nil || strings.HasPrefix(u.Path, "/object/") {
		return nil
	}
	return &client.HTTPStatusError{Code: http.StatusGone, Status: "410 Gone (redirected to " + u.Path + ")"}
}

func ListingID(path string) string {
	s := strings.Trim(path, "/")
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "/")
	slug := parts[len(parts)-1]
	return slug
}

func parseIncomeRule(text string, rent float64) (float64, string, string) {
	if annual42RE.MatchString(text) && rent > 1600 {
		return 42, "annual", "42 × kale maandhuur (listing rule for rent > €1,600)"
	}
	if annual42RE.MatchString(text) && rent > 0 && rent <= 1600 {
		return 3.5, "monthly", "3.5–4 × monthly rent (general MVGM guidance; 42× clause on page applies above €1,600)"
	}
	if monthly35RE.MatchString(text) {
		return 3.5, "monthly", "3.5 × maandhuur"
	}
	if m := genericMultRE.FindStringSubmatch(text); len(m) > 0 {
		mult := parseDutchFloat(m[1])
		if mult >= 10 {
			return mult, "annual", fmt.Sprintf("%.1f × kale maandhuur", mult)
		}
		return mult, "monthly", fmt.Sprintf("%.1f × maandhuur", mult)
	}
	return 0, "", "unknown"
}

func extractIncomeBlock(text string) string {
	low := strings.ToLower(text)
	start := strings.Index(low, "inkomenseis")
	if start < 0 {
		start = strings.Index(low, "bruto jaarinkomen")
	}
	if start < 0 {
		return ""
	}
	end := len(text)
	for _, marker := range []string{"Interesse?", "Kenmerken", "Plattegrond"} {
		if i := strings.Index(text[start:], marker); i >= 0 && start+i < end {
			end = start + i
		}
	}
	v := strings.TrimSpace(text[start:end])
	if len(v) > 2000 {
		v = v[:2000]
	}
	return v
}

func normalizeText(raw string) string {
	s := tagRE.ReplaceAllString(raw, " ")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.TrimSpace(spaceRE.ReplaceAllString(s, " "))
}
func parseFirstNumber(re *regexp.Regexp, s string) float64 {
	if m := re.FindStringSubmatch(s); len(m) > 0 {
		return parseDutchFloat(m[1])
	}
	return 0
}
func parseCoordinate(re *regexp.Regexp, s string) float64 {
	if m := re.FindStringSubmatch(s); len(m) > 1 {
		f, _ := strconv.ParseFloat(m[1], 64)
		return f
	}
	return 0
}

func parseDutchFloat(v string) float64 {
	v = strings.ReplaceAll(v, ".", "")
	v = strings.ReplaceAll(v, ",", ".")
	f, _ := strconv.ParseFloat(v, 64)
	return f
}
func defaultHeaders() http.Header {
	h := http.Header{}
	h.Set("accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	h.Set("accept-language", "nl-NL,nl;q=0.9,en;q=0.8")
	return h
}

// parseDrawing finds image/PDF URLs in the Plattegrond (floor plan) section of
// the raw detail page HTML. A bare label without any URL yields false.
func parseDrawing(raw string) (bool, []string) {
	const maxSection = 5000
	var urls []string
	seen := map[string]bool{}
	for _, loc := range drawingMarkRE.FindAllStringIndex(raw, -1) {
		start := loc[1]
		end := len(raw)
		if end-start > maxSection {
			end = start + maxSection
		}
		if m := drawingEndRE.FindStringIndex(raw[start:end]); m != nil {
			end = start + m[0]
		}
		for _, m := range drawingAttrRE.FindAllStringSubmatch(raw[start:end], -1) {
			val := m[1]
			if val == "" {
				val = m[2]
			}
			for _, cand := range splitDrawingCandidates(val) {
				u := resolveDrawingURL(html.UnescapeString(cand))
				if u == "" || seen[u] {
					continue
				}
				seen[u] = true
				urls = append(urls, u)
			}
		}
	}
	return len(urls) > 0, urls
}

// splitDrawingCandidates splits a srcset-style value ("a.jpg 1x, b.jpg 2x").
func splitDrawingCandidates(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		f := strings.Fields(part)
		if len(f) > 0 {
			out = append(out, f[0])
		}
	}
	return out
}

func resolveDrawingURL(u string) string {
	u = strings.TrimSpace(u)
	path := u
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if !drawingExtRE.MatchString(path) {
		return ""
	}
	switch {
	case strings.HasPrefix(u, "//"):
		return "https:" + u
	case strings.HasPrefix(u, "/"):
		return baseURL + u
	case strings.HasPrefix(u, "http://"), strings.HasPrefix(u, "https://"):
		return u
	}
	return ""
}

// postcodeFromURL reads the postcode MVGM embeds in object slugs, e.g.
// /object/bilthoven-3722zc-118-spreeuwlaan-<hash>/ gives "3722ZC".
func postcodeFromURL(raw string) string {
	m := urlPostcodeRE.FindStringSubmatch(raw)
	if len(m) == 0 {
		return ""
	}
	return m[1] + strings.ToUpper(m[2])
}

var objectHashRE = regexp.MustCompile(`/object/[^/]*-([0-9a-f]{32})/?$`)

// ContactURL is the viewing-request form ("Ik heb belangstelling") of an
// object page: /object/<slug>-<hash>/ -> /bezichtigingsaanvraag/<hash>/.
// It needs an ikwilhuren.nu login; logged out, the site sends you to
// its login page. Empty when the URL has no object hash.
func ContactURL(objectURL string) string {
	m := objectHashRE.FindStringSubmatch(objectURL)
	if m == nil {
		return ""
	}
	return "https://ikwilhuren.nu/bezichtigingsaanvraag/" + m[1] + "/"
}
