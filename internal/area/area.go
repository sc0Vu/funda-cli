// Package area looks up the surroundings of a Dutch location from free
// public data: PDOK Locatieserver places a postcode or address, the
// Leefbaarometer (Ministry of BZK) scores the 100 m grid cell around it
// and names its neighbourhood, and CBS open data gives that
// neighbourhood's key figures and police registered crime. See AREA.md.
package area

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

const (
	DefaultPDOKURL        = "https://api.pdok.nl/bzk/locatieserver/search/v3_1/free"
	DefaultPDOKReverseURL = "https://api.pdok.nl/bzk/locatieserver/search/v3_1/reverse"
	DefaultLBMURL         = "https://geo.leefbaarometer.nl/lbm3/wms"
	// DefaultCrimeURL is CBS table 47022NED: police registered crime per
	// neighbourhood and month.
	DefaultCrimeURL = "https://dataderden.cbs.nl/ODataApi/odata/47022NED/TypedDataSet"
	// DefaultFiguresURL is CBS table 86165NED: key figures of
	// neighbourhoods, 2025.
	DefaultFiguresURL = "https://opendata.cbs.nl/ODataApi/odata/86165NED/TypedDataSet"
	figuresYear       = 2025
	userAgent         = "funda-cli (area lookup)"
)

// Leefbaarometer layers: the 2024 measurement for the grid cell (all
// scores) and the neighbourhood (only its code is used).
const (
	lbmYear      = 2024
	lbmGridLayer = "clippedgridscore24"
	lbmBuurtLyr  = "buurtscore24_onv"
)

// Crime types in table 47022NED.
const (
	crimeTotal    = "0.0.0"
	crimeBurglary = "1.1.1"
)

// Query is the location to look up: coordinates when known, otherwise a
// postcode (with HouseNumber for a more precise point) or an address.
type Query struct {
	Latitude    float64
	Longitude   float64
	Postcode    string
	HouseNumber string
	Address     string
	City        string
}

// Client calls the services. The URLs are fields so tests can point them
// at a local server.
type Client struct {
	HTTP           *http.Client
	PDOKURL        string
	PDOKReverseURL string
	LBMURL         string
	CrimeURL       string
	FiguresURL     string
	// Now dates the crime window; time.Now when nil.
	Now func() time.Time
}

// New returns a client for the public services.
func New(timeout time.Duration) *Client {
	return &Client{HTTP: &http.Client{Timeout: timeout}, PDOKURL: DefaultPDOKURL, PDOKReverseURL: DefaultPDOKReverseURL, LBMURL: DefaultLBMURL,
		CrimeURL: DefaultCrimeURL, FiguresURL: DefaultFiguresURL}
}

// Lookup returns the area data for q. A location that cannot be placed
// comes back with Found false and no error; errors mean a service failed
// and the lookup may be retried later. Key and CheckedAt are left to the
// caller.
func (c *Client) Lookup(ctx context.Context, q Query) (model.AreaInfo, error) {
	lat, lon := q.Latitude, q.Longitude
	if lat == 0 && lon == 0 {
		var ok bool
		var err error
		lat, lon, ok, err = c.geocode(ctx, q)
		if err != nil {
			return model.AreaInfo{}, fmt.Errorf("pdok: %w", err)
		}
		if !ok {
			return model.AreaInfo{}, nil
		}
	}
	a := model.AreaInfo{Found: true, Latitude: lat, Longitude: lon}
	// The neighbourhood comes from the nearest address (current CBS
	// division, as the crime table uses); the Leefbaarometer's own
	// neighbourhood layer is the fallback.
	if err := c.neighbourhood(ctx, &a); err != nil {
		return model.AreaInfo{}, fmt.Errorf("pdok reverse: %w", err)
	}
	if err := c.livability(ctx, &a); err != nil {
		return model.AreaInfo{}, fmt.Errorf("leefbaarometer: %w", err)
	}
	if a.BuurtCode == "" {
		return a, nil // outside the neighbourhood map (water, abroad)
	}
	if err := c.figures(ctx, &a); err != nil {
		return model.AreaInfo{}, fmt.Errorf("cbs key figures: %w", err)
	}
	if err := c.crime(ctx, &a); err != nil {
		return model.AreaInfo{}, fmt.Errorf("cbs crime: %w", err)
	}
	return a, nil
}

var pointRE = regexp.MustCompile(`^POINT\(([-0-9.]+) ([-0-9.]+)\)$`)

// geocode places a postcode (or one address in it) or a free-text address
// with PDOK Locatieserver.
func (c *Client) geocode(ctx context.Context, q Query) (lat, lon float64, ok bool, err error) {
	pc := model.NormalizePostcode(q.Postcode)
	var query, fq string
	switch {
	case model.IsFullPostcode(pc):
		query, fq = "postcode:"+pc, "type:postcode"
		if n := strings.TrimSpace(q.HouseNumber); n != "" {
			if _, err := strconv.Atoi(n); err == nil {
				query += " and huisnummer:" + n
				fq = "type:adres"
			}
		}
	case strings.TrimSpace(q.Address) != "":
		query, fq = strings.TrimSpace(q.Address+" "+q.City), "type:adres"
	default:
		return 0, 0, false, nil
	}
	u := c.PDOKURL + "?" + url.Values{"q": {query}, "fq": {fq}, "rows": {"1"}, "fl": {"postcode,centroide_ll"}}.Encode()
	var body struct {
		Response struct {
			Docs []struct {
				Postcode    string `json:"postcode"`
				CentroideLL string `json:"centroide_ll"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := c.getJSON(ctx, u, &body); err != nil {
		return 0, 0, false, err
	}
	for _, d := range body.Response.Docs {
		if model.IsFullPostcode(pc) && model.NormalizePostcode(d.Postcode) != pc {
			continue
		}
		m := pointRE.FindStringSubmatch(d.CentroideLL)
		if m == nil {
			return 0, 0, false, fmt.Errorf("unexpected centroid %q", d.CentroideLL)
		}
		lon, _ = strconv.ParseFloat(m[1], 64)
		lat, _ = strconv.ParseFloat(m[2], 64)
		return lat, lon, true, nil
	}
	return 0, 0, false, nil
}

// maxAddressDistance: an address farther from the point than this (in
// meters) does not place it in a neighbourhood (water, open land).
const maxAddressDistance = 250

// neighbourhood names the CBS neighbourhood of the nearest address.
func (c *Client) neighbourhood(ctx context.Context, a *model.AreaInfo) error {
	u := c.PDOKReverseURL + "?" + url.Values{
		"lat": {strconv.FormatFloat(a.Latitude, 'f', 6, 64)}, "lon": {strconv.FormatFloat(a.Longitude, 'f', 6, 64)},
		"type": {"adres"}, "rows": {"1"}, "fl": {"buurtcode,buurtnaam,afstand"},
	}.Encode()
	var body struct {
		Response struct {
			Docs []struct {
				Code     string  `json:"buurtcode"`
				Name     string  `json:"buurtnaam"`
				Distance float64 `json:"afstand"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := c.getJSON(ctx, u, &body); err != nil {
		return err
	}
	if d := body.Response.Docs; len(d) > 0 && d[0].Code != "" && d[0].Distance <= maxAddressDistance {
		a.BuurtCode, a.BuurtName = d[0].Code, d[0].Name
	}
	return nil
}

// livability reads the grid cell's Leefbaarometer classes and the
// neighbourhood code at the point, in one WMS GetFeatureInfo request.
func (c *Client) livability(ctx context.Context, a *model.AreaInfo) error {
	const d = 0.0005 // about 50 m around the point; the query reads the centre pixel
	layers := lbmGridLayer + "," + lbmBuurtLyr
	v := url.Values{
		"service": {"WMS"}, "version": {"1.1.1"}, "request": {"GetFeatureInfo"},
		"layers": {layers}, "query_layers": {layers}, "styles": {""},
		"srs":   {"EPSG:4326"},
		"bbox":  {fmt.Sprintf("%.6f,%.6f,%.6f,%.6f", a.Longitude-d, a.Latitude-d, a.Longitude+d, a.Latitude+d)},
		"width": {"11"}, "height": {"11"}, "x": {"5"}, "y": {"5"},
		"info_format": {"application/json"}, "feature_count": {"2"},
	}
	var body struct {
		Features []struct {
			ID         string `json:"id"`
			Properties struct {
				Code     string `json:"code"`
				GridID   string `json:"id"`
				Gemeente string `json:"gemeente"`
				Year     int    `json:"year"`
				KScore   int    `json:"kscore"`
				KOnv     int    `json:"konv"`
				KFys     int    `json:"kfys"`
				KSoc     int    `json:"ksoc"`
				KVrz     int    `json:"kvrz"`
				KWon     int    `json:"kwon"`
			} `json:"properties"`
		} `json:"features"`
	}
	if err := c.getJSON(ctx, c.LBMURL+"?"+v.Encode(), &body); err != nil {
		return err
	}
	for _, f := range body.Features {
		p := f.Properties
		switch {
		case strings.HasPrefix(f.ID, lbmGridLayer+"."):
			a.LivabilityYear = lbmYear
			if p.Year > 0 {
				a.LivabilityYear = p.Year
			}
			a.GridCode, a.Municipality = p.GridID, p.Gemeente
			a.Livability, a.Safety, a.Physical = class(p.KScore), class(p.KOnv), class(p.KFys)
			a.Social, a.Amenities, a.Housing = class(p.KSoc), class(p.KVrz), class(p.KWon)
		case strings.HasPrefix(f.ID, lbmBuurtLyr+".") && a.BuurtCode == "":
			a.BuurtCode = strings.TrimSpace(p.Code)
		}
	}
	return nil
}

// class keeps a Leefbaarometer class in 1..9; anything else is unknown.
func class(v int) int {
	if v < 1 || v > 9 {
		return 0
	}
	return v
}

// figures reads the neighbourhood's CBS key figures. CBS leaves out
// figures of small neighbourhoods; those stay zero.
func (c *Client) figures(ctx context.Context, a *model.AreaInfo) error {
	u := c.FiguresURL + "?" + url.Values{
		"$filter": {fmt.Sprintf("WijkenEnBuurten eq '%s'", odataString(a.BuurtCode))},
		"$select": {"AantalInwoners_5,GemiddeldeWOZWaardeVanWoningen_39,HuurwoningenTotaal_48"},
	}.Encode()
	var body struct {
		Value []struct {
			Residents *float64 `json:"AantalInwoners_5"`
			WOZ       *float64 `json:"GemiddeldeWOZWaardeVanWoningen_39"` // thousands of euros
			Rented    *float64 `json:"HuurwoningenTotaal_48"`             // percent
		} `json:"value"`
	}
	if err := c.getJSON(ctx, u, &body); err != nil {
		return err
	}
	if len(body.Value) == 0 {
		return nil
	}
	r := body.Value[0]
	a.FiguresYear = figuresYear
	if r.Residents != nil {
		a.Residents = int(*r.Residents)
	}
	if r.WOZ != nil {
		a.AvgWOZ = *r.WOZ * 1000
	}
	if r.Rented != nil {
		a.RentedPct = *r.Rented
	}
	return nil
}

var monthRE = regexp.MustCompile(`^(\d{4})MM(\d{2})$`)

// crime sums the neighbourhood's registered crime (all, and home
// burglary) over the 12 most recent months that CBS has published.
func (c *Client) crime(ctx context.Context, a *model.AreaInfo) error {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	y := now.Year()
	filter := fmt.Sprintf("WijkenEnBuurten eq '%s' and (SoortMisdrijf eq '%s ' or SoortMisdrijf eq '%s ') and "+
		"(substring(Perioden,0,4) eq '%d' or substring(Perioden,0,4) eq '%d')",
		odataString(a.BuurtCode), crimeTotal, crimeBurglary, y, y-1)
	u := c.CrimeURL + "?" + url.Values{"$filter": {filter}, "$select": {"SoortMisdrijf,Perioden,GeregistreerdeMisdrijven_1"}}.Encode()
	var body struct {
		Value []struct {
			Type   string   `json:"SoortMisdrijf"`
			Period string   `json:"Perioden"`
			Count  *float64 `json:"GeregistreerdeMisdrijven_1"`
		} `json:"value"`
	}
	if err := c.getJSON(ctx, u, &body); err != nil {
		return err
	}
	counts := map[string]map[string]int{} // month -> type -> count
	for _, v := range body.Value {
		m := monthRE.FindStringSubmatch(strings.TrimSpace(v.Period))
		if m == nil || v.Count == nil {
			continue
		}
		month := m[1] + "-" + m[2]
		if counts[month] == nil {
			counts[month] = map[string]int{}
		}
		counts[month][strings.TrimSpace(v.Type)] = int(*v.Count)
	}
	var months []string
	for m, byType := range counts {
		if _, ok := byType[crimeTotal]; ok {
			months = append(months, m)
		}
	}
	if len(months) == 0 {
		return nil
	}
	sort.Strings(months)
	if len(months) > 12 {
		months = months[len(months)-12:]
	}
	a.CrimeFrom, a.CrimeTo = months[0], months[len(months)-1]
	for _, m := range months {
		a.Crimes += counts[m][crimeTotal]
		a.Burglaries += counts[m][crimeBurglary]
	}
	return nil
}

// odataString escapes a value for a quoted OData literal.
func odataString(v string) string { return strings.ReplaceAll(v, "'", "''") }

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", hostOf(u), res.StatusCode)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode %s: %w", hostOf(u), err)
	}
	return nil
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return "service"
}
