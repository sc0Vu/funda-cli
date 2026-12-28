package app

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
	"github.com/sc0vu/funda-cli/internal/termmap"
)

const defaultIndex = sources.FundaSitemapIndex

type App struct {
	DBPath string
}

func (a App) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}

	s, err := store.Open(a.DBPath)
	if err != nil {
		return err
	}
	defer s.Close()

	switch args[0] {
	case "watch":
		if len(args) > 1 && args[1] == "list" {
			return runWatchList(args[2:])
		}
		return runMonitor(ctx, s, args[0], args[1:])
	case "check":
		return runMonitor(ctx, s, args[0], args[1:])
	case "notify":
		return runNotify(ctx, args[1:])
	case "game":
		return runGame(ctx, s, args[1:])
	case "sync":
		return runSync(ctx, s, args[1:])
	case "enrich":
		return runEnrich(ctx, s, args[1:])
	case "search":
		return runSearch(ctx, s, args[1:])
	case "serve":
		return runServe(ctx, s, args[1:])
	case "agent":
		return runAgent(ctx, args[1:])
	case "app":
		return runDesktopApp(ctx, s, args[1:])
	case "service":
		return runService(ctx, args[1:])
	case "view":
		return runView(ctx, s, args[1:])
	case "map":
		return runMap(ctx, s, args[1:])
	case "fetch":
		return runFetch(ctx, s, args[1:])
	case "flood":
		return runFlood(ctx, s, args[1:])
	case "area":
		return runArea(ctx, s, args[1:])
	case "stats":
		return runStats(ctx, s, args[1:])
	case "apply":
		if len(args) > 1 && args[1] == "list" {
			return runApplyList(ctx, s, args[2:])
		}
		if len(args) > 1 && args[1] == "fields" {
			return runApplyFields(ctx, s, args[2:])
		}
		if len(args) > 1 && args[1] == "remove" {
			return runApplyRemove(ctx, s, args[2:])
		}
		return runApply(ctx, s, args[1:])
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runSync(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	source := fs.String("source", "funda", sourceHelp(false))
	city := fs.String("city", "utrecht", "city for source-specific sync, e.g. utrecht")
	category := fs.String("category", "rent", "rent, buy, newbuild, or all")
	url := fs.String("sitemap", defaultIndex, "Funda sitemap or sitemap-index URL")
	profile := fs.String("profile", "chrome", "Chrome, ChromeAndroid, Firefox, Safari, Edge, IOS")
	timeout := fs.Duration("timeout", 30*time.Second, "HTTP request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	n, err := syncSource(ctx, s, *source, *city, *category, *url, *profile, *timeout)
	if err != nil {
		return err
	}
	fmt.Printf("synced %d %s listing references\n", n, strings.ToLower(*source))
	fmt.Printf("use enrich then search to view the data\n")
	return nil
}

// syncSource discovers listing references and stores them. It returns the
// number of references found. sitemapURL only applies to Funda.
func syncSource(ctx context.Context, s *store.Store, source, city, category, sitemapURL, profile string, timeout time.Duration) (int, error) {
	src, err := sources.Get(source)
	if err != nil {
		return 0, err
	}
	if f, ok := src.(sources.Funda); ok && sitemapURL != "" {
		f.SitemapURL = sitemapURL
		src = f
	}
	category = normalizeCategory(category)
	if !sources.Supports(src, category) {
		return 0, fmt.Errorf("%s supports %s listings only", src.Key(), strings.Join(src.Categories(), ", "))
	}
	started := time.Now()
	refs, err := src.Sync(ctx, profile, timeout, city, category)
	if err != nil {
		return 0, err
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		return 0, err
	}
	logging.For(ctx, logging.ComponentSync).Debug("sync finished", "source", src.Key(), "city", city, "category", category, "refs", len(refs), "duration", time.Since(started).Round(time.Millisecond).String())
	return len(refs), nil
}

// fetchAndStore fetches one listing's details through its source and stores
// them. The returned listing is what was stored.
func fetchAndStore(ctx context.Context, s *store.Store, r model.ListingRef, profile string, timeout time.Duration) (model.Listing, error) {
	src, err := sources.Get(r.Source)
	if err != nil {
		return model.Listing{}, err
	}
	l, d, err := src.Fetch(ctx, profile, timeout, r)
	if err != nil {
		return l, err
	}
	if err := s.UpsertListing(ctx, l); err != nil {
		return l, fmt.Errorf("store listing: %w", err)
	}
	if d != nil {
		if err := s.UpsertRentalDetails(ctx, *d); err != nil {
			return l, fmt.Errorf("store rental details: %w", err)
		}
	}
	return l, nil
}

func runEnrich(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("enrich", flag.ContinueOnError)
	source := fs.String("source", "funda", sourceHelp(false))
	city := fs.String("city", "", "city slug/name, e.g. utrecht")
	category := fs.String("category", "rent", "rent, buy, newbuild, or all")
	limit := fs.Int("limit", 25, "maximum listing details to fetch")
	profile := fs.String("profile", "chrome", "Chrome, ChromeAndroid, Firefox, Safari, Edge, IOS")
	timeout := fs.Duration("timeout", 30*time.Second, "HTTP request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.ToLower(*source) != "all" {
		if _, err := sources.Get(*source); err != nil {
			return err
		}
	}
	refs, err := s.MissingDetails(ctx, strings.ToLower(*source), *city, normalizeCategory(*category), *limit)
	if err != nil {
		return err
	}
	log := logging.For(ctx, logging.ComponentSync)
	log.Debug("enrich candidates", "source", strings.ToLower(*source), "city", *city, "count", len(refs))
	ok := 0
	for _, r := range refs {
		if err := ctx.Err(); err != nil {
			fmt.Printf("enriched %d listing(s) from %s before interrupt\n", ok, strings.ToLower(*source))
			return err
		}
		if _, err := fetchAndStore(ctx, s, r, *profile, *timeout); err != nil {
			if ctx.Err() != nil {
				continue // reported at the top of the next iteration
			}
			log.Warn("listing fetch failed", "source", r.Source, "id", r.ID, "err", err)
			continue
		}
		ok++
		fmt.Printf("enriched %s %s\n", r.ID, r.City)
	}
	fmt.Printf("enriched %d listing(s) from %s\n", ok, strings.ToLower(*source))
	return nil
}

// removedMode maps --removed to a SearchQuery.Removed value.
func removedMode(only bool) string {
	if only {
		return store.RemovedOnly
	}
	return ""
}

func runSearch(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	income := fs.Float64("income", 0, "gross annual household income for MVGM eligibility")
	savings := fs.Float64("savings", 0, "own assets; MVGM allows 10% to be added to gross annual income")
	city := fs.String("city", "", "city, e.g. utrecht")
	postcode := fs.String("postcode", "", "comma-separated postcode areas or ranges, e.g. 3511,3512AB,1181-1189 (requires fetched details)")
	category := fs.String("category", "all", "rent, buy, newbuild, or all")
	maxPrice := fs.Float64("max-price", 0, "maximum price (requires fetched details)")
	minArea := fs.Float64("min-area", 0, "minimum living area in m² (requires fetched details)")
	limit := fs.Int("limit", 50, "maximum results")
	fetched := fs.Bool("fetched", false, "only show references with fetched detail data")
	unfetched := fs.Bool("unfetched", false, "only show references without fetched detail data")
	detailsOnly := fs.Bool("details-only", false, "alias for --fetched")
	showURL := fs.Bool("url", false, "show the full listing URL")
	jsonOut := fs.Bool("json", false, "print results as a JSON array")
	removed := fs.Bool("removed", false, "show only listings confirmed removed from the source (second 404 or 410); hidden otherwise")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *fetched && *unfetched {
		return fmt.Errorf("--fetched and --unfetched cannot be used together")
	}
	if *detailsOnly && *unfetched {
		return fmt.Errorf("--details-only and --unfetched cannot be used together")
	}
	postcodes, err := model.ParsePostcodes(*postcode)
	if err != nil {
		return err
	}
	if len(postcodes) > 0 && *unfetched {
		return fmt.Errorf("--postcode and --unfetched cannot be used together: postcodes are only known after fetching details")
	}

	items, err := s.Search(ctx, store.SearchQuery{
		Source:    strings.ToLower(*source),
		City:      *city,
		Postcodes: postcodes,
		Category:  normalizeCategory(*category),
		MaxPrice:  *maxPrice,
		MinArea:   *minArea,
		Limit:     *limit,
		Fetched:   *fetched || *detailsOnly,
		Unfetched: *unfetched,
		Removed:   removedMode(*removed),
	})
	if err != nil {
		return err
	}
	showEligibility := *income > 0 || *savings > 0
	qualifyingIncome := *income + (*savings * 0.10)
	if *jsonOut {
		rows := make([]searchRow, 0, len(items))
		for _, l := range items {
			row := searchRow{Listing: l, HasDetails: l.HasDetails}
			if showEligibility {
				row.RequiredIncome, row.Eligibility = rentalEligibility(ctx, s, l, qualifyingIncome)
			}
			rows = append(rows, row)
		}
		return writeJSON(rows)
	}
	if len(items) == 0 {
		fmt.Println("no listings found")
		return nil
	}

	if showEligibility {
		fmt.Printf("%-7s %-24s %-16s %-9s %-7s %-7s %-12s %-11s\n",
			"SOURCE", "ID", "CITY", "PRICE", "AREA", "BED", "REQ.INCOME", "ELIGIBILITY")
	} else {
		fmt.Printf("%-7s %-24s %-8s %-16s %-8s %-10s %-8s %-5s %-8s %-10s\n",
			"SOURCE", "ID", "TYPE", "CITY", "POSTCODE", "PRICE", "AREA", "BED", "ENERGY", "DETAIL")
	}
	for _, l := range items {
		price := "-"
		area := "-"
		bedrooms := "-"
		energy := "-"
		detail := "-"
		if l.HasDetails {
			detail = "yes"
			if l.Price > 0 {
				price = fmt.Sprintf("€%.0f", l.Price)
			}
			if l.LivingArea > 0 {
				area = fmt.Sprintf("%.0fm²", l.LivingArea)
			}
			if l.Bedrooms > 0 {
				bedrooms = fmt.Sprintf("%d", l.Bedrooms)
			}
			if l.EnergyLabel != "" {
				energy = l.EnergyLabel
			}
		}

		if showEligibility {
			required := "-"
			requiredIncome, eligibility := rentalEligibility(ctx, s, l, qualifyingIncome)
			if requiredIncome > 0 {
				required = fmt.Sprintf("€%.0f", requiredIncome)
				if eligibility == "eligible" {
					eligibility = "eligible*"
				}
			}
			fmt.Printf("%-7s %-24s %-16s %-9s %-7s %-7s %-12s %-11s\n",
				l.Source, truncate(l.ID, 24), truncate(l.City, 16), price, area, bedrooms, required, eligibility)
		} else {
			pc := "-"
			if l.PostalCode != "" {
				pc = model.FormatPostcode(l.PostalCode)
			}
			fmt.Printf("%-7s %-24s %-8s %-16s %-8s %-10s %-8s %-5s %-8s %-10s\n",
				l.Source, truncate(l.ID, 24), l.TransactionType, truncate(l.City, 16), pc, price, area, bedrooms, energy, detail)
		}
		if *showURL {
			fmt.Printf("  %s\n", l.URL)
		}
	}
	if showEligibility {
		fmt.Printf("qualifying income used: €%.0f (= income €%.0f + 10%% of savings €%.0f)\n", qualifyingIncome, *income, *savings)
		fmt.Println("* eligibility is an estimate; listing-specific requirements and MVGM verification still apply")
	}
	fmt.Printf("%d result(s)\n", len(items))
	return nil
}

// searchRow is the JSON shape of one search result.
type searchRow struct {
	model.Listing
	HasDetails     bool    `json:"has_details"`
	RequiredIncome float64 `json:"required_income,omitempty"`
	Eligibility    string  `json:"eligibility,omitempty"`
}

// rentalEligibility estimates income eligibility from stored rental
// conditions (MVGM and any source that records a required income). It returns the required
// annual income (0 if unknown) and "eligible", "borderline", "below" or "n/a".
func rentalEligibility(ctx context.Context, s *store.Store, l model.Listing, qualifyingIncome float64) (float64, string) {
	if !l.HasDetails {
		return 0, "n/a"
	}
	d, err := s.RentalDetails(ctx, l.Source, l.ID)
	if err != nil || d.RequiredIncome <= 0 {
		return 0, "n/a"
	}
	ratio := qualifyingIncome / d.RequiredIncome
	switch {
	case ratio >= 1.0:
		return d.RequiredIncome, "eligible"
	case ratio >= 0.95:
		return d.RequiredIncome, "borderline"
	default:
		return d.RequiredIncome, "below"
	}
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// findListing returns the stored listing with id, from source or, with
// source "all", from the one source that has it.
func findListing(ctx context.Context, s *store.Store, source, id string) (model.Listing, error) {
	items, err := s.Search(ctx, store.SearchQuery{ID: id, Source: strings.ToLower(source), Limit: 2})
	if err != nil {
		return model.Listing{}, err
	}
	var matches []model.Listing
	for _, l := range items {
		if l.ID == id {
			matches = append(matches, l)
		}
	}
	if len(matches) == 0 {
		return model.Listing{}, fmt.Errorf("listing %s not found", id)
	}
	if len(matches) > 1 {
		var sources []string
		for _, l := range matches {
			sources = append(sources, l.Source)
		}
		return model.Listing{}, fmt.Errorf("listing ID %s exists in multiple sources (%s); use --source", id, strings.Join(sources, ", "))
	}
	return matches[0], nil
}

func runView(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	showMap := fs.Bool("map", false, "show an OpenStreetMap terminal map")
	jsonOut := fs.Bool("json", false, "print the listing as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: funda view [--source NAME] [--map] [--json] <listing-id>")
	}
	l, err := findListing(ctx, s, *source, fs.Arg(0))
	if err != nil {
		return err
	}
	if *jsonOut {
		out := struct {
			model.Listing
			HasDetails    bool                 `json:"has_details"`
			RentalDetails *model.RentalDetails `json:"rental_details,omitempty"`
			Flood         *model.FloodRisk     `json:"flood,omitempty"`
			Area          *model.AreaInfo      `json:"area,omitempty"`
		}{Listing: l, HasDetails: l.HasDetails}
		if d, err := s.RentalDetails(ctx, l.Source, l.ID); err == nil {
			out.RentalDetails = &d
		}
		if key := model.FloodKey(l); key != "" {
			if r, ok, err := s.Flood(ctx, key); err == nil && ok {
				out.Flood = &r
			}
		}
		if key := model.LocationKey(l); key != "" {
			if a, ok, err := s.Area(ctx, key); err == nil && ok {
				out.Area = &a
			}
		}
		return writeJSON(out)
	}
	fmt.Printf("Source: %s\nID: %s\nAddress: %s\nPostcode: %s\nCity: %s\nType: %s\nPrice: %.0f\nArea: %.0f m²\nBedrooms: %d\nRooms: %d\nEnergy: %s\nStatus: %s\nURL: %s\nFetched: %s\n",
		l.Source, l.ID, l.Address, model.FormatPostcode(l.PostalCode), l.City, l.TransactionType, l.Price, l.LivingArea,
		l.Bedrooms, l.Rooms, l.EnergyLabel, l.Status, l.URL, l.FetchedAt)
	if l.ContactURL != "" {
		fmt.Printf("Contact: %s\n", l.ContactURL)
	}
	if key := model.FloodKey(l); key != "" {
		if r, ok, err := s.Flood(ctx, key); err == nil && ok {
			fmt.Printf("Flood: %s\n", r.Summary())
		}
	}
	if key := model.LocationKey(l); key != "" {
		if a, ok, err := s.Area(ctx, key); err == nil && ok {
			fmt.Printf("Neighbourhood: %s\n", a.Summary())
		}
	}
	{
		if d, err := s.RentalDetails(ctx, l.Source, l.ID); err == nil {
			fmt.Printf("Service cost: €%.0f\nDeposit: €%.0f\nAvailable: %s\nIncome rule: %s\nRequired annual income: €%.0f\n", d.ServiceCost, d.Deposit, d.AvailableFrom, d.IncomeRule, d.RequiredIncome)
			if d.HasDrawing {
				fmt.Printf("Drawing: yes (%s)\n", strings.Join(d.DrawingURLs, ", "))
			} else if l.Source == "mvgm" {
				fmt.Println("Drawing: no")
			}
		}
	}
	if *showMap {
		fmt.Println("\nMap (OpenStreetMap):")
		m, err := termmap.Render(ctx, termmap.Options{Lat: l.Latitude, Lon: l.Longitude, Width: 90, Height: 26, RadiusMeters: 450, Color: true})
		if err != nil {
			return err
		}
		fmt.Print(m)
	}
	return nil
}

func runMap(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("map", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	width := fs.Int("width", 90, "map width in terminal columns")
	height := fs.Int("height", 26, "map height in terminal rows")
	radius := fs.Float64("radius", 450, "map radius around the property in meters")
	buildings := fs.Bool("buildings", false, "include building outlines (denser and slower)")
	noColor := fs.Bool("no-color", false, "disable ANSI map colors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: funda map [--source NAME] [--width 90] [--height 26] [--radius 450] [--buildings] [--no-color] <listing-id>")
	}
	id := fs.Arg(0)
	items, err := s.Search(ctx, store.SearchQuery{ID: id, Source: strings.ToLower(*source), Limit: 2})
	if err != nil {
		return err
	}
	var matches []model.Listing
	for _, l := range items {
		if l.ID == id && l.HasDetails {
			matches = append(matches, l)
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("listing %s has no fetched details/coordinates; run funda fetch first", id)
	}
	if len(matches) > 1 {
		return fmt.Errorf("listing ID %s exists in multiple sources; use --source", id)
	}
	l := matches[0]
	fmt.Printf("%s, %s  (%.5f, %.5f)\n", l.Address, l.City, l.Latitude, l.Longitude)
	fmt.Println("OpenStreetMap:")
	m, err := termmap.Render(ctx, termmap.Options{Lat: l.Latitude, Lon: l.Longitude, Width: *width, Height: *height, RadiusMeters: *radius, Buildings: *buildings, Color: !*noColor})
	if err != nil {
		return err
	}
	fmt.Print(m)

	return nil
}

func runFetch(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	source := fs.String("source", "funda", sourceHelp(false))
	profile := fs.String("profile", "chrome", "Chrome, ChromeAndroid, Firefox, Safari, Edge, IOS")
	timeout := fs.Duration("timeout", 30*time.Second, "HTTP request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: funda fetch [--source NAME] <listing-id>")
	}
	id := fs.Arg(0)
	src, err := sources.Get(*source)
	if err != nil {
		return err
	}
	r, err := s.GetRef(ctx, src.Key(), id)
	if err != nil {
		return err
	}
	if _, err := fetchAndStore(ctx, s, r, *profile, *timeout); err != nil {
		return err
	}
	fmt.Printf("fetched %s from %s\n", id, strings.ToLower(*source))
	return nil
}

// sourceHelp lists the registered sources for flag help.
func sourceHelp(withAll bool) string {
	keys := sources.Keys()
	if withAll {
		keys = append(keys, "all")
	}
	return strings.Join(keys, ", ")
}

func normalizeCategory(v string) string { return model.NormalizeCategory(v) }

func truncate(v string, max int) string {
	if len(v) <= max {
		return v
	}
	if max <= 1 {
		return v[:max]
	}
	return v[:max-1] + "…"
}

func getenv(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

func usage() {
	fmt.Print(`funda - lightweight local housing search CLI

Commands:
  funda check --config monitor.json    fetch, enrich, match and notify once
  funda watch --config monitor.json    repeat checks on an interval
  funda watch list --config monitor.json  show saved preferences and destinations
  funda notify test --config monitor.json --provider telegram_personal
  funda game guess  --mode buy|rent [--city utrecht] [--postcode 3511] [--rounds 5] [--seed 42]
  funda game hunter --mode buy|rent [--city utrecht] [--postcode 3511] [--budget 375000] [--income 4500] [--income-multiplier 3]
  funda sync    --source funda --category rent|buy|newbuild|all [--sitemap URL]
  funda sync    --source mvgm|housinganywhere|canvas|ourdomain --city utrecht
  funda sync    --source kamernet|vesteda          (nationwide; see SOURCES.md)
  funda enrich  --source funda --city utrecht --category rent --limit 25
  funda enrich  --source NAME --city utrecht --limit 25
  funda search  --source all|NAME  [--city utrecht] [--postcode 3511,3512AB] [--category rent] [--unfetched|--fetched] [--removed] [--max-price 2000] [--min-area 50] [--json]
  funda view    [--source NAME] [--map] [--json] <listing-id>
  funda flood   [--refresh] [--json] <postcode> [house-number] | <listing-id>
  funda flood   --city utrecht [--limit 50]   flood depth from LIWO / overstroomik.nl, cached
  funda area    [--refresh] [--json] <postcode> [house-number] | <listing-id>
  funda area    --city utrecht [--limit 50]   safety, livability, crime and neighbourhood figures, cached
  funda stats   [--category rent|buy|newbuild|all] [--city A,B] [--postcode 35,1181-1189] [--by day|month|year] [--from 2026-11] [--to 2026-12] [--json]
  funda stats build [--city A,B] [--category rent|buy|newbuild|all] [--limit 200] [--older-than 24h] [--delay 1s] [--dry-run]
                                       listings on the market, new and gone per period
  funda serve   [--addr 127.0.0.1:8787] [--config monitor.yaml] [--watch [--no-notify]]
                                       web UI and JSON API on localhost (no authentication);
                                       --watch also runs the monitor loop
  funda apply   [--config monitor.json] [--source NAME] [--no-browser] <listing-id>
                                       fill a listing's contact form in Chrome; you send it
  funda apply list [--json]            listings you applied to
  funda apply remove [--source S] [--site [--force]] ID
  funda agent [--server URL] [--config FILE] [--once]   run automatic applications for a funda serve
  funda app [--config FILE] [--watch]   open the web UI in its own app window
  funda service install|status|uninstall [--agent]   run the monitor or agent in the background
                                       forget an application; --site also removes it
                                       on the site (MVGM), after asking
  funda apply fields [--host H] [--clear] [--json]
                                       form values remembered from your applications
  funda version                        print the version
  funda map     [--source NAME] [--width 90] [--height 26] [--radius 450] [--buildings] [--no-color] <listing-id>
  funda fetch    [--source NAME] <listing-id> fetch a single listing for debuging purpose

Global options (before the command):
  --log-level LEVEL[,AREA=LEVEL...]   log verbosity on stderr (default: info)
                                      levels: debug, info, warn, error
                                      areas: client, sync, monitor
                                      e.g. --log-level info,client=debug
  --log-format text|json              log format (default: text)

Environment:
  FUNDA_DB          SQLite path (default: ./funda.db)
  FUNDA_LOG_LEVEL   default for --log-level
  FUNDA_LOG_FORMAT  default for --log-format
  FUNDA_BROWSER_PROFILE  Chrome profile folder for "apply" (keeps your logins)
`)
}
