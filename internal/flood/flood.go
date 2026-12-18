// Package flood looks up the flood outlook of a Dutch location from free
// public services: PDOK Locatieserver places a postcode, LIWO (Rijkswaterstaat)
// gives the maximum water depth per probability class at that point, and
// overstroomik.nl answers when PDOK does not know the postcode. See FLOOD.md.
package flood

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
)

const (
	DefaultPDOKURL         = "https://api.pdok.nl/bzk/locatieserver/search/v3_1/free"
	DefaultLIWOURL         = "https://basisinformatie-overstromingen.nl/geoserver/ows"
	DefaultOverstroomikURL = "https://overstroomik.nl"
	userAgent              = "funda-cli (flood lookup)"
)

// liwoLayers are LIWO's maximum water depth maps for the Netherlands, one
// per probability class, in model.FloodClasses order.
var liwoLayers = []string{
	"LIWO_Basis:MaximaleWaterdiepteNederland_Kaart1",
	"LIWO_Basis:MaximaleWaterdiepteNederland_Kaart2",
	"LIWO_Basis:MaximaleWaterdiepteNederland_Kaart3",
	"LIWO_Basis:MaximaleWaterdiepteNederland_Kaart4",
	"LIWO_Basis:MaximaleWaterdiepteNederland_Kaart5",
}

// Query is the location to look up. Postcode (with HouseNumber for a more
// precise point) goes to PDOK and LIWO; the other fields are used by the
// overstroomik.nl fallback, coordinates first.
type Query struct {
	Postcode    string
	HouseNumber string
	Address     string
	City        string
	Latitude    float64
	Longitude   float64
}

// Client calls the flood services. The URLs are fields so tests can point
// them at a local server.
type Client struct {
	HTTP            *http.Client
	PDOKURL         string
	LIWOURL         string
	OverstroomikURL string
}

// New returns a client for the public services.
func New(timeout time.Duration) *Client {
	return &Client{
		HTTP:            &http.Client{Timeout: timeout},
		PDOKURL:         DefaultPDOKURL,
		LIWOURL:         DefaultLIWOURL,
		OverstroomikURL: DefaultOverstroomikURL,
	}
}

// Lookup returns the flood outlook for q. A location no service can place
// comes back with Found false and no error; errors mean a service failed
// and the lookup may be retried later. Key and CheckedAt are left to the
// caller.
func (c *Client) Lookup(ctx context.Context, q Query) (model.FloodRisk, error) {
	log := logging.From(ctx)
	q.Postcode = model.NormalizePostcode(q.Postcode)
	if model.IsFullPostcode(q.Postcode) {
		lat, lon, ok, err := c.geocode(ctx, q.Postcode, q.HouseNumber)
		if err != nil {
			return model.FloodRisk{}, fmt.Errorf("pdok: %w", err)
		}
		if ok {
			depths, err := c.liwo(ctx, lat, lon)
			if err != nil {
				return model.FloodRisk{}, fmt.Errorf("liwo: %w", err)
			}
			r := model.FloodRisk{Source: "liwo", Found: true, Latitude: lat, Longitude: lon, Depths: depths}
			for _, d := range depths {
				r.MaxDepth = max(r.MaxDepth, d)
			}
			return r, nil
		}
		log.Debug("postcode not found at PDOK, trying overstroomik.nl", "postcode", q.Postcode)
	}
	depth, ok, err := c.overstroomik(ctx, q)
	if err != nil {
		return model.FloodRisk{}, fmt.Errorf("overstroomik: %w", err)
	}
	if !ok {
		return model.FloodRisk{}, nil
	}
	return model.FloodRisk{Source: "overstroomik", Found: true, Latitude: q.Latitude, Longitude: q.Longitude, MaxDepth: depth}, nil
}

var pointRE = regexp.MustCompile(`^POINT\(([-0-9.]+) ([-0-9.]+)\)$`)

// geocode places a postcode, or one address in it, with PDOK Locatieserver.
func (c *Client) geocode(ctx context.Context, postcode, houseNumber string) (lat, lon float64, ok bool, err error) {
	q := "postcode:" + postcode
	fq := "type:postcode"
	if n := strings.TrimSpace(houseNumber); n != "" {
		if _, err := strconv.Atoi(n); err == nil {
			q += " and huisnummer:" + n
			fq = "type:adres"
		}
	}
	u := c.PDOKURL + "?" + url.Values{"q": {q}, "fq": {fq}, "rows": {"1"}, "fl": {"postcode,centroide_ll"}}.Encode()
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
		if model.NormalizePostcode(d.Postcode) != postcode {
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

// liwo reads the maximum water depth of each probability class at a point
// in one WMS GetFeatureInfo request. Dry or unmapped cells read 0.
func (c *Client) liwo(ctx context.Context, lat, lon float64) ([]float64, error) {
	const d = 0.0005 // about 50 m around the point; the query reads the centre pixel
	layers := strings.Join(liwoLayers, ",")
	v := url.Values{
		"service": {"WMS"}, "version": {"1.1.1"}, "request": {"GetFeatureInfo"},
		"layers": {layers}, "query_layers": {layers}, "styles": {""},
		"srs":   {"EPSG:4326"},
		"bbox":  {fmt.Sprintf("%.6f,%.6f,%.6f,%.6f", lon-d, lat-d, lon+d, lat+d)},
		"width": {"11"}, "height": {"11"}, "x": {"5"}, "y": {"5"},
		"info_format": {"application/json"}, "feature_count": {strconv.Itoa(len(liwoLayers))},
	}
	var body struct {
		Features []struct {
			Properties struct {
				GrayIndex *float64 `json:"GRAY_INDEX"`
			} `json:"properties"`
		} `json:"features"`
	}
	if err := c.getJSON(ctx, c.LIWOURL+"?"+v.Encode(), &body); err != nil {
		return nil, err
	}
	if len(body.Features) != len(liwoLayers) {
		return nil, fmt.Errorf("got %d layer values, want %d", len(body.Features), len(liwoLayers))
	}
	out := make([]float64, len(liwoLayers))
	for i, f := range body.Features {
		if f.Properties.GrayIndex != nil && *f.Properties.GrayIndex > 0 {
			out[i] = round2(*f.Properties.GrayIndex)
		}
	}
	return out, nil
}

var (
	scriptRE    = regexp.MustCompile(`(?is)<script\b.*?</script>`)
	h1RE        = regexp.MustCompile(`(?is)<h1\b[^>]*>(.*?)</h1>`)
	tagRE       = regexp.MustCompile(`<[^>]*>`)
	floodedRE   = regexp.MustCompile(`(?i)overstroomt maximaal ([0-9]+(?:[.,][0-9]+)?) meter`)
	notFloodRE  = regexp.MustCompile(`(?i)overstroomt waarschijnlijk niet`)
	errNoResult = errors.New("no result page")
)

// overstroomik asks overstroomik.nl the way its own search form does: a
// session cookie, a POST with the location, then the result page. It
// returns the maximum depth in meters; ok is false when the site cannot
// place the location.
func (c *Client) overstroomik(ctx context.Context, q Query) (depth float64, ok bool, err error) {
	var payload map[string]any
	switch {
	case q.Latitude != 0 || q.Longitude != 0:
		payload = map[string]any{"latitude": q.Latitude, "longitude": q.Longitude, "searchType": "geolocation"}
	case strings.TrimSpace(q.Address) != "":
		payload = map[string]any{"searchString": strings.TrimSpace(q.Address + ", " + q.City), "searchType": "search_field"}
	case q.Postcode != "":
		payload = map[string]any{"searchString": model.FormatPostcode(q.Postcode), "searchType": "search_field"}
	default:
		return 0, false, nil
	}
	jar, _ := cookiejar.New(nil)
	hc := *c.HTTP
	hc.Jar = jar
	base := strings.TrimRight(c.OverstroomikURL, "/")
	if _, err := c.do(ctx, &hc, http.MethodGet, base+"/", nil, nil); err != nil {
		return 0, false, err
	}
	b, _ := json.Marshal(payload)
	res, err := c.do(ctx, &hc, http.MethodPost, base+"/nl/location-situation", strings.NewReader(string(b)), map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "X-Requested-With": "XMLHttpRequest",
	})
	// The site answers a location it cannot place with an error status
	// (HTTP 500 for an unknown postcode) and shows "Je adres of postcode
	// is niet juist ingevoerd". Its home page just loaded, so the site is
	// up and the status means "not found", not an outage.
	var status statusError
	if errors.As(err, &status) && status.code >= 400 {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var next string
	if err := json.Unmarshal(res, &next); err != nil || !strings.HasPrefix(next, "/") {
		return 0, false, fmt.Errorf("unexpected search reply %.80q", res)
	}
	page, err := c.do(ctx, &hc, http.MethodGet, base+next, nil, nil)
	if err != nil {
		return 0, false, err
	}
	depth, err = parseOverstroomik(string(page))
	if errors.Is(err, errNoResult) {
		return 0, false, nil
	}
	return depth, err == nil, err
}

// parseOverstroomik reads the headline of a result page: "Je overstroomt
// maximaal 0,5 meter" or "Je overstroomt waarschijnlijk niet". The page
// also embeds both phrases as translation templates in a script, which is
// dropped first.
func parseOverstroomik(page string) (float64, error) {
	page = scriptRE.ReplaceAllString(page, "")
	for _, m := range h1RE.FindAllStringSubmatch(page, -1) {
		text := strings.Join(strings.Fields(html.UnescapeString(tagRE.ReplaceAllString(m[1], " "))), " ")
		if f := floodedRE.FindStringSubmatch(text); f != nil {
			v, err := strconv.ParseFloat(strings.Replace(f[1], ",", ".", 1), 64)
			if err != nil {
				return 0, err
			}
			return v, nil
		}
		if notFloodRE.MatchString(text) {
			return 0, nil
		}
	}
	return 0, errNoResult
}

type statusError struct {
	code int
	url  string
}

func (e statusError) Error() string { return fmt.Sprintf("HTTP %d from %s", e.code, e.url) }

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	b, err := c.do(ctx, c.HTTP, http.MethodGet, u, nil, map[string]string{"Accept": "application/json"})
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode %s: %w", hostOf(u), err)
	}
	return nil
}

func (c *Client) do(ctx context.Context, hc *http.Client, method, u string, body io.Reader, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, statusError{code: res.StatusCode, url: hostOf(u)}
	}
	return b, nil
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host + p.Path
	}
	return u
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
