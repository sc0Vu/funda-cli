package app

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/area"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/store"
)

const areaUsage = `usage:
  funda area [--refresh] [--json] <postcode> [house-number]
  funda area [--source NAME] [--refresh] [--json] <listing-id>
  funda area --city utrecht [--source all] [--category rent] [--limit 50] [--refresh]`

// newAreaClient is replaced in tests so they make no network calls.
var newAreaClient = func(timeout time.Duration) *area.Client { return area.New(timeout) }

func runArea(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("area", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	city := fs.String("city", "", "look up every fetched listing in this city that has no area data yet")
	category := fs.String("category", "", "with --city: rent, buy or newbuild")
	limit := fs.Int("limit", 50, "with --city: most new lookups to make")
	refresh := fs.Bool("refresh", false, "ignore the cache and ask the services again")
	jsonOut := fs.Bool("json", false, "print JSON")
	timeout := fs.Duration("timeout", 20*time.Second, "HTTP request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ac := newAreaClient(*timeout)
	if *city != "" {
		if fs.NArg() != 0 {
			return fmt.Errorf("%s", areaUsage)
		}
		return runAreaCity(ctx, s, ac, *source, *city, *category, *limit, *refresh)
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return fmt.Errorf("%s", areaUsage)
	}
	if arg := fs.Arg(0); model.IsFullPostcode(arg) {
		pc := model.NormalizePostcode(arg)
		number := strings.TrimSpace(fs.Arg(1))
		key, label := "pc:"+pc, model.FormatPostcode(pc)
		if number != "" {
			key += "#" + number
			label += " " + number
		}
		a, err := cachedArea(ctx, s, ac, key, area.Query{Postcode: pc, HouseNumber: number}, *refresh)
		if err != nil {
			return err
		}
		return printArea(label, a, *jsonOut)
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%s", areaUsage)
	}
	l, err := findListing(ctx, s, *source, fs.Arg(0))
	if err != nil {
		return fmt.Errorf("%w (give a full postcode such as 3511AB, or a stored listing ID)", err)
	}
	a, ok, err := listingArea(ctx, s, ac, l, *refresh)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("listing %s has no postcode, coordinates or address to look up", l.ID)
	}
	return printArea(strings.TrimSpace(l.Address+", "+model.FormatPostcode(l.PostalCode)+" "+l.City), a, *jsonOut)
}

// runAreaCity fills the area cache for a city's fetched listings, at most
// limit new lookups (listings sharing a postcode share one).
func runAreaCity(ctx context.Context, s *store.Store, ac *area.Client, source, city, category string, limit int, refresh bool) error {
	log := logging.From(ctx)
	listings, err := s.Search(ctx, store.SearchQuery{Source: strings.ToLower(source), City: city, Category: normalizeCategory(category), Fetched: true, Limit: 100000})
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	looked, cached, failed := 0, 0, 0
	for _, l := range listings {
		key := model.LocationKey(l)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if !refresh {
			if _, ok, err := s.Area(ctx, key); err != nil {
				return err
			} else if ok {
				cached++
				continue
			}
		}
		if looked >= limit {
			break
		}
		looked++
		if _, _, err := listingArea(ctx, s, ac, l, refresh); err != nil {
			failed++
			log.Warn("area lookup failed", "listing", l.Source+"/"+l.ID, "err", err)
		}
	}
	fmt.Printf("area data: %d looked up (%d failed), %d already cached\n", looked, failed, cached)
	return nil
}

// listingArea returns the area data of a listing, from the cache or the
// services. ok is false when the listing has nothing to look up by.
func listingArea(ctx context.Context, s *store.Store, ac *area.Client, l model.Listing, refresh bool) (model.AreaInfo, bool, error) {
	key := model.LocationKey(l)
	if key == "" {
		return model.AreaInfo{}, false, nil
	}
	q := area.Query{Postcode: l.PostalCode, Address: l.Address, City: l.City, Latitude: l.Latitude, Longitude: l.Longitude}
	if strings.HasPrefix(key, "pc:") {
		// Listings in one postcode share the entry: look it up by postcode,
		// not by whichever listing's coordinates came first.
		q.Latitude, q.Longitude = 0, 0
	}
	a, err := cachedArea(ctx, s, ac, key, q, refresh)
	return a, err == nil, err
}

// cachedArea returns the cached area data for key, or looks it up and
// stores it. Locations that cannot be placed are cached too; failed
// requests are not.
func cachedArea(ctx context.Context, s *store.Store, ac *area.Client, key string, q area.Query, refresh bool) (model.AreaInfo, error) {
	if !refresh {
		if a, ok, err := s.Area(ctx, key); err != nil || ok {
			return a, err
		}
	}
	a, err := ac.Lookup(ctx, q)
	if err != nil {
		return a, err
	}
	a.Key = key
	a.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	return a, s.SaveArea(ctx, a)
}

func printArea(label string, a model.AreaInfo, jsonOut bool) error {
	if jsonOut {
		out := struct {
			model.AreaInfo
			CrimesPer1000 float64 `json:"crimes_per_1000,omitempty"`
		}{a, a.CrimesPer1000()}
		return writeJSON(out)
	}
	fmt.Printf("Location: %s\n", label)
	if !a.Found {
		fmt.Println("Area: unknown (location not found)")
		fmt.Printf("Checked: %s\n", a.CheckedAt)
		return nil
	}
	if a.BuurtCode != "" {
		name := a.BuurtName
		if name == "" {
			name = a.BuurtCode
		} else {
			name += " (" + a.BuurtCode + ")"
		}
		if a.Municipality != "" {
			name += ", " + a.Municipality
		}
		fmt.Printf("Neighbourhood: %s\n", name)
	}
	if a.Livability > 0 {
		fmt.Printf("Safety: %d/9 (%s)\n", a.Safety, model.DimensionLabel(a.Safety))
		fmt.Printf("Livability: %d/9 (%s) · physical %d/9 · social %d/9 · amenities %d/9 · housing %d/9\n",
			a.Livability, model.LivabilityLabel(a.Livability), a.Physical, a.Social, a.Amenities, a.Housing)
		fmt.Printf("  Leefbaarometer %d, 100 m grid cell %s; higher is better, 5 is about average.\n", a.LivabilityYear, a.GridCode)
	} else {
		fmt.Println("Livability: no Leefbaarometer score here (too few homes)")
	}
	if a.CrimeTo != "" {
		burglaries := fmt.Sprintf("%d home burglaries", a.Burglaries)
		if a.Burglaries == 1 {
			burglaries = "1 home burglary"
		}
		line := fmt.Sprintf("Crime: %d registered from %s to %s, %s", a.Crimes, a.CrimeFrom, a.CrimeTo, burglaries)
		if per := a.CrimesPer1000(); per > 0 {
			line += fmt.Sprintf("; %.1f per 1,000 residents", per)
		}
		fmt.Println(line)
		fmt.Println("  Police figures by crime location: city centres count visitors' incidents too.")
	} else if a.BuurtCode != "" {
		fmt.Println("Crime: no police figures for this neighbourhood")
	}
	if a.FiguresYear > 0 {
		var facts []string
		if a.Residents > 0 {
			facts = append(facts, fmt.Sprintf("%d residents", a.Residents))
		}
		if a.AvgWOZ > 0 {
			facts = append(facts, "avg WOZ "+euroOrDash(a.AvgWOZ))
		}
		if a.RentedPct > 0 {
			facts = append(facts, fmt.Sprintf("%.0f%% of homes rented", a.RentedPct))
		}
		if len(facts) > 0 {
			fmt.Printf("Neighbourhood figures (CBS %d): %s\n", a.FiguresYear, strings.Join(facts, " · "))
		}
	}
	fmt.Printf("Checked: %s\n", a.CheckedAt)
	return nil
}
