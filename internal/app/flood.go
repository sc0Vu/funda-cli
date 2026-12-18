package app

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/flood"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/store"
)

const floodUsage = `usage:
  funda flood [--refresh] [--json] <postcode> [house-number]
  funda flood [--source NAME] [--refresh] [--json] <listing-id>
  funda flood --city utrecht [--source all] [--category rent] [--limit 50] [--refresh]`

// newFloodClient is replaced in tests so they make no network calls.
var newFloodClient = func(timeout time.Duration) *flood.Client { return flood.New(timeout) }

func runFlood(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("flood", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	city := fs.String("city", "", "look up every fetched listing in this city that has no flood data yet")
	category := fs.String("category", "", "with --city: rent, buy or newbuild")
	limit := fs.Int("limit", 50, "with --city: most new lookups to make")
	refresh := fs.Bool("refresh", false, "ignore the cache and ask the services again")
	jsonOut := fs.Bool("json", false, "print JSON")
	timeout := fs.Duration("timeout", 20*time.Second, "HTTP request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	fc := newFloodClient(*timeout)
	if *city != "" {
		if fs.NArg() != 0 {
			return fmt.Errorf("%s", floodUsage)
		}
		return runFloodCity(ctx, s, fc, *source, *city, *category, *limit, *refresh)
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return fmt.Errorf("%s", floodUsage)
	}
	var (
		r     model.FloodRisk
		label string
		err   error
	)
	if arg := fs.Arg(0); model.IsFullPostcode(arg) {
		pc := model.NormalizePostcode(arg)
		number := strings.TrimSpace(fs.Arg(1))
		key := "pc:" + pc
		label = model.FormatPostcode(pc)
		if number != "" {
			key += "#" + number
			label += " " + number
		}
		r, err = cachedFlood(ctx, s, fc, key, flood.Query{Postcode: pc, HouseNumber: number}, *refresh)
		if err != nil {
			return err
		}
		return printFlood(label, r, *jsonOut)
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%s", floodUsage)
	}
	l, err := findListing(ctx, s, *source, fs.Arg(0))
	if err != nil {
		return fmt.Errorf("%w (give a full postcode such as 3511AB, or a stored listing ID)", err)
	}
	r, ok, err := listingFlood(ctx, s, fc, l, *refresh)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("listing %s has no postcode, coordinates or address to look up", l.ID)
	}
	label = strings.TrimSpace(l.Address + ", " + model.FormatPostcode(l.PostalCode) + " " + l.City)
	return printFlood(label, r, *jsonOut)
}

// runFloodCity fills the flood cache for a city's fetched listings, at
// most limit new lookups (listings sharing a postcode share one).
func runFloodCity(ctx context.Context, s *store.Store, fc *flood.Client, source, city, category string, limit int, refresh bool) error {
	log := logging.From(ctx)
	listings, err := s.Search(ctx, store.SearchQuery{Source: strings.ToLower(source), City: city, Category: normalizeCategory(category), Fetched: true, Limit: 100000})
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	looked, cached, failed := 0, 0, 0
	for _, l := range listings {
		key := model.FloodKey(l)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if !refresh {
			if _, ok, err := s.Flood(ctx, key); err != nil {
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
		if _, _, err := listingFlood(ctx, s, fc, l, refresh); err != nil {
			failed++
			log.Warn("flood lookup failed", "listing", l.Source+"/"+l.ID, "err", err)
		}
	}
	fmt.Printf("flood data: %d looked up (%d failed), %d already cached\n", looked, failed, cached)
	return nil
}

// listingFlood returns the flood outlook of a listing, from the cache or
// the services. ok is false when the listing has nothing to look up by.
func listingFlood(ctx context.Context, s *store.Store, fc *flood.Client, l model.Listing, refresh bool) (model.FloodRisk, bool, error) {
	key := model.FloodKey(l)
	if key == "" {
		return model.FloodRisk{}, false, nil
	}
	q := flood.Query{Postcode: l.PostalCode, Address: l.Address, City: l.City, Latitude: l.Latitude, Longitude: l.Longitude}
	r, err := cachedFlood(ctx, s, fc, key, q, refresh)
	return r, err == nil, err
}

// cachedFlood returns the cached outlook for key, or looks it up and
// stores it. Locations no service knows are cached too; failed requests
// are not.
func cachedFlood(ctx context.Context, s *store.Store, fc *flood.Client, key string, q flood.Query, refresh bool) (model.FloodRisk, error) {
	if !refresh {
		if r, ok, err := s.Flood(ctx, key); err != nil || ok {
			return r, err
		}
	}
	r, err := fc.Lookup(ctx, q)
	if err != nil {
		return r, err
	}
	r.Key = key
	r.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	return r, s.SaveFlood(ctx, r)
}

func printFlood(label string, r model.FloodRisk, jsonOut bool) error {
	if jsonOut {
		out := struct {
			model.FloodRisk
			Class string `json:"class,omitempty"`
		}{r, r.Class()}
		return writeJSON(out)
	}
	fmt.Printf("Location: %s\n", label)
	fmt.Printf("Flood: %s\n", r.Summary())
	if len(r.Depths) > 0 {
		var parts []string
		for i, d := range r.Depths {
			v := "dry"
			if d > 0 {
				v = model.FormatDepth(d)
			}
			parts = append(parts, model.FloodClasses[i]+" "+v)
		}
		fmt.Printf("By probability: %s\n", strings.Join(parts, " · "))
	}
	if r.Found {
		fmt.Printf("Source: %s\n", floodSourceName(r.Source))
	}
	fmt.Printf("Checked: %s\n", r.CheckedAt)
	return nil
}

func floodSourceName(source string) string {
	switch source {
	case "liwo":
		return "LIWO (Rijkswaterstaat), point from PDOK"
	case "overstroomik":
		return "overstroomik.nl"
	}
	return source
}
