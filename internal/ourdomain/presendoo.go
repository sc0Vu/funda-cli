package ourdomain

// Presendoo is the unit-availability app some OurDomain buildings link to
// from their book-now cards ("Check Availability" opens
// https://<prefix>.presendoo.app/?unit_type=...). Its public JSON API lists
// every flat with its status, rent, size and bedrooms, so for those buildings
// a listing is a single flat instead of a unit type. Each flat's page,
// https://<prefix>.presendoo.app/units/<uuid>, has the contact form that
// "funda apply" opens.

import (
	"context"
	"encoding/json"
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

// presendooAPI is the public API behind every <prefix>.presendoo.app site.
const presendooAPI = "https://api.presendoo.app/public/api/projects"

var (
	presendooHostRE = regexp.MustCompile(`^([a-z0-9-]+)\.presendoo\.app$`)
	unitPathRE      = regexp.MustCompile(`^/units/([0-9a-f-]{36})$`)
	slugRE          = regexp.MustCompile(`[^a-z0-9]+`)
)

// presendooPrefix returns the Presendoo project prefix of a link to
// <prefix>.presendoo.app, or "".
func presendooPrefix(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	if m := presendooHostRE.FindStringSubmatch(strings.ToLower(u.Hostname())); m != nil {
		return m[1]
	}
	return ""
}

// unitRef reports whether ref is a Presendoo flat, returning its project
// prefix and unit UUID.
func unitRef(ref model.ListingRef) (prefix, uuid string, ok bool) {
	u, err := url.Parse(ref.URL)
	if err != nil {
		return "", "", false
	}
	prefix = presendooPrefix(ref.URL)
	m := unitPathRE.FindStringSubmatch(u.Path)
	if prefix == "" || m == nil {
		return "", "", false
	}
	return prefix, m[1], true
}

// Project is one Presendoo project (a building) with its flats.
type Project struct {
	Prefix string
	// Statuses maps an availability UUID to its type: available,
	// potentially_available or not_available.
	Statuses map[string]string
	Units    []Unit
}

// Unit is one flat of a Presendoo project.
type Unit struct {
	UUID, No, Name, Type, Status, PostalCode, EnergyLabel string
	Price, ServiceCost, Deposit, Area                     float64
	Bedrooms                                              int
	HidePrice                                             bool
}

type apiUnits struct {
	Data []struct {
		UUID         string `json:"uuid"`
		UnitNo       string `json:"unit_no"`
		Name         string `json:"name"`
		Price        string `json:"price"`
		HidePrice    bool   `json:"hide_price"`
		Disabled     bool   `json:"disabled"`
		Availability string `json:"project_availability_uuid"`
	} `json:"data"`
	Meta struct {
		Total int `json:"total"`
	} `json:"meta"`
}

type apiAvailability struct {
	UUID string `json:"uuid"`
	Type string `json:"availability_type"`
}

type apiFields struct {
	Data []struct {
		Unit   string `json:"unit_uuid"`
		Fields []struct {
			ID    string `json:"external_identifier"`
			Type  string `json:"type"`
			Value *struct {
				Raw      string `json:"raw"`
				Text     string `json:"text"`
				UnitType *struct {
					Name string `json:"name"`
				} `json:"unit_type"`
			} `json:"value"`
		} `json:"fields"`
	} `json:"data"`
}

// ParseProject combines the units, availabilities and (optional) units/fields
// responses of a project.
func ParseProject(prefix string, units, availabilities, fields []byte) (*Project, error) {
	var u apiUnits
	if err := json.Unmarshal(units, &u); err != nil {
		return nil, fmt.Errorf("presendoo units: %w", err)
	}
	if len(u.Data) == 0 {
		return nil, errors.New("presendoo: project lists no units")
	}
	var av []apiAvailability
	if err := json.Unmarshal(availabilities, &av); err != nil {
		return nil, fmt.Errorf("presendoo availabilities: %w", err)
	}
	p := &Project{Prefix: prefix, Statuses: map[string]string{}}
	for _, a := range av {
		p.Statuses[a.UUID] = a.Type
	}
	details := map[string]Unit{}
	if fields != nil {
		var f apiFields
		if err := json.Unmarshal(fields, &f); err != nil {
			return nil, fmt.Errorf("presendoo fields: %w", err)
		}
		for _, d := range f.Data {
			var x Unit
			for _, fl := range d.Fields {
				if fl.Value == nil {
					continue
				}
				v := fl.Value
				switch {
				case fl.Type == "unit_type" && v.UnitType != nil:
					x.Type = v.UnitType.Name
				case fl.ID == "rentPrice":
					x.Price = number(v.Raw)
				case fl.ID == "serviceCosts":
					x.ServiceCost = number(v.Raw)
				case fl.ID == "deposit":
					x.Deposit = number(v.Raw)
				case fl.ID == "livingArea":
					x.Area = number(v.Raw)
				case fl.ID == "bedrooms":
					x.Bedrooms = int(number(v.Raw))
				case fl.ID == "energyLabel":
					x.EnergyLabel = strings.ToUpper(strings.TrimSpace(v.Raw + v.Text))
				case fl.ID == "postalCode":
					x.PostalCode = model.NormalizePostcode(v.Text)
				}
			}
			details[d.Unit] = x
		}
	}
	for _, d := range u.Data {
		if d.Disabled || d.UUID == "" {
			continue
		}
		x := details[d.UUID]
		x.UUID, x.No, x.Name, x.HidePrice = d.UUID, d.UnitNo, d.Name, d.HidePrice
		x.Status = statusOfType(p.Statuses[d.Availability])
		if x.Price == 0 {
			x.Price = number(d.Price)
		}
		if x.HidePrice {
			x.Price = 0
		}
		p.Units = append(p.Units, x)
	}
	return p, nil
}

// statusOfType maps a Presendoo availability type to a listing status:
// "For rent" is available; "Reserved" and "Toegewezen" (assigned) are under
// option; rented and not available are rented.
func statusOfType(t string) string {
	switch t {
	case "available":
		return "available"
	case "potentially_available":
		return "under option"
	case "not_available":
		return "rented"
	}
	return ""
}

func number(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return f
}

// unitID is a flat's stable listing ID: the project prefix without
// "ourdomain-" plus the unit number, e.g. "amsterdam-bullewijk-15-a7".
func unitID(prefix string, u Unit) string {
	no := strings.Trim(slugRE.ReplaceAllString(strings.ToLower(u.No), "-"), "-")
	if no == "" {
		no = u.UUID
	}
	return strings.TrimPrefix(prefix, "ourdomain-") + "-" + no
}

// UnitURL is a flat's page with the contact form.
func UnitURL(prefix, uuid string) string {
	return "https://" + prefix + ".presendoo.app/units/" + uuid
}

// UnitRefs returns one ref per flat of p, in city.
func UnitRefs(p *Project, city string, now time.Time) []model.ListingRef {
	refs := make([]model.ListingRef, 0, len(p.Units))
	for _, u := range p.Units {
		refs = append(refs, model.ListingRef{
			Source: Key, ID: unitID(p.Prefix, u), URL: UnitURL(p.Prefix, u.UUID),
			City: city, TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now,
		})
	}
	return refs
}

// UnitListing turns flat uuid of p into a listing, or reports HTTP 404 when
// the project no longer lists it.
func UnitListing(p *Project, ref model.ListingRef, uuid string) (model.Listing, *model.RentalDetails, error) {
	for _, u := range p.Units {
		if u.UUID != uuid {
			continue
		}
		l := model.Listing{
			Source: Key, ID: ref.ID, URL: ref.URL, ContactURL: ref.URL,
			City: ref.City, TransactionType: "rent",
			Address:    joinNonEmpty(" – ", u.Name, u.Type),
			PostalCode: u.PostalCode, Price: u.Price, LivingArea: u.Area,
			Bedrooms: u.Bedrooms, EnergyLabel: u.EnergyLabel, Status: u.Status,
		}
		if l.Bedrooms == 0 {
			l.Bedrooms = bedrooms(u.Type)
		}
		if l.Bedrooms > 0 {
			l.Rooms = l.Bedrooms + 1
		}
		d := &model.RentalDetails{Source: Key, ListingID: ref.ID, ServiceCost: u.ServiceCost, Deposit: u.Deposit}
		if u.Type != "" {
			d.RawConditions = "Unit type: " + u.Type
		}
		return l, d, nil
	}
	return model.Listing{}, nil, &client.HTTPStatusError{Code: http.StatusNotFound, Status: "404 Not Found (flat not listed by Presendoo)"}
}

func jsonHeaders(prefix string) http.Header {
	h := http.Header{}
	h.Set("accept", "application/json")
	h.Set("accept-language", "en-GB,en;q=0.9,nl;q=0.8")
	h.Set("origin", "https://"+prefix+".presendoo.app")
	h.Set("referer", "https://"+prefix+".presendoo.app/")
	return h
}

// loadProject fetches (or reuses, for pageTTL) a project's flats. withFields
// also loads the per-unit fields (size, bedrooms, costs): one larger request
// that Fetch needs and Sync does not.
func loadProject(ctx context.Context, c *client.Client, prefix string, withFields bool) (*Project, error) {
	h := jsonHeaders(prefix)
	var info struct {
		UUID string `json:"uuid"`
	}
	body, err := getCached(ctx, c, presendooAPI+"/by-prefix/"+url.PathEscape(prefix), h)
	if err != nil {
		return nil, fmt.Errorf("presendoo project %s: %w", prefix, err)
	}
	if err := json.Unmarshal(body, &info); err != nil || info.UUID == "" {
		return nil, fmt.Errorf("presendoo project %s: no project id", prefix)
	}
	base := presendooAPI + "/" + url.PathEscape(info.UUID)
	units, err := getCached(ctx, c, base+"/units", h)
	if err != nil {
		return nil, fmt.Errorf("presendoo units %s: %w", prefix, err)
	}
	av, err := getCached(ctx, c, base+"/availabilities", h)
	if err != nil {
		return nil, fmt.Errorf("presendoo availabilities %s: %w", prefix, err)
	}
	var fields []byte
	if withFields {
		if fields, err = getCached(ctx, c, base+"/units/fields?locale=en-GB", h); err != nil {
			return nil, fmt.Errorf("presendoo fields %s: %w", prefix, err)
		}
	}
	return ParseProject(prefix, units, av, fields)
}

// fetchUnit loads flat uuid of project prefix. Presendoo has no
// coordinates, and neither has the Bullewijk site, so they stay 0.
func fetchUnit(ctx context.Context, c *client.Client, ref model.ListingRef, prefix, uuid string) (model.Listing, *model.RentalDetails, error) {
	p, err := loadProject(ctx, c, prefix, true)
	if err != nil {
		return model.Listing{}, nil, err
	}
	l, d, err := UnitListing(p, ref, uuid)
	if err != nil {
		return l, d, err
	}
	l.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	return l, d, nil
}
