package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/sc0vu/funda-cli/internal/client"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/enrich"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/mvgm"
	"github.com/sc0vu/funda-cli/internal/store"
)

// formatListingMessage renders one alert. Example:
//
//	🏠 New match · For rent (areas-rent)
//	Oudegracht 12
//	3511 AB Utrecht
//	€1,650/month · 62 m² · 2 bedrooms
//	https://...
func formatListingMessage(watchName, eventType, eventKey string, l model.Listing, d *model.RentalDetails) string {
	var b strings.Builder
	head := "🏠 " + eventLabel(eventType)
	if offer := offerLabel(l.TransactionType); offer != "" {
		head += " · " + offer
	}
	fmt.Fprintf(&b, "%s (%s)\n", head, watchName)
	if l.Address != "" {
		b.WriteString(l.Address + "\n")
	}
	location := titleCity(l.City)
	if l.PostalCode != "" {
		location = strings.TrimSpace(model.FormatPostcode(l.PostalCode) + " " + location)
	}
	if location != "" {
		b.WriteString(location + "\n")
	}
	var facts []string
	if l.Price > 0 {
		price := formatEuro(l.Price)
		if isRent(l.TransactionType) {
			price += "/month"
		}
		facts = append(facts, price)
	}
	if l.LivingArea > 0 {
		facts = append(facts, fmt.Sprintf("%.0f m²", l.LivingArea))
	}
	if l.Bedrooms > 0 {
		facts = append(facts, fmt.Sprintf("%d bedrooms", l.Bedrooms))
	}
	if len(facts) > 0 {
		b.WriteString(strings.Join(facts, " · ") + "\n")
	}
	if eventType == "price_drop" {
		var before, after float64
		if _, err := fmt.Sscanf(eventKey, "%f-to-%f", &before, &after); err == nil && before > after {
			fmt.Fprintf(&b, "📉 Was %s, now %s\n", formatEuro(before), formatEuro(after))
		}
	}
	if d != nil && l.Source == "mvgm" {
		if d.HasDrawing {
			b.WriteString("📐 Drawing: yes\n")
			if len(d.DrawingURLs) > 0 {
				b.WriteString("📐 " + d.DrawingURLs[0] + "\n")
			}
		} else {
			b.WriteString("📐 Drawing: no\n")
		}
	}
	b.WriteString(l.URL)
	return b.String()
}

func eventLabel(eventType string) string {
	switch eventType {
	case "new_match":
		return "New match"
	case "reopened":
		return "Back on the market"
	case "price_drop":
		return "Price drop"
	}
	return eventType
}

func isRent(transactionType string) bool {
	t := strings.ToLower(transactionType)
	return t == "rent" || t == "rental" || t == "huur"
}

func offerLabel(transactionType string) string {
	switch strings.ToLower(transactionType) {
	case "rent", "rental", "huur":
		return "For rent"
	case "buy", "sale", "koop":
		return "For sale"
	case "newbuild", "nieuwbouw":
		return "New build"
	}
	return ""
}

// titleCity capitalizes URL-style city names: "den-haag" stays hyphenated
// but becomes "Den-Haag", "amstelveen" becomes "Amstelveen".
func titleCity(city string) string {
	r := []rune(strings.TrimSpace(city))
	upper := true
	for i, c := range r {
		if upper && c >= 'a' && c <= 'z' {
			r[i] = c - 'a' + 'A'
		}
		upper = c == ' ' || c == '-'
	}
	return string(r)
}

// formatEuro renders whole euros with thousands separators, e.g. €1,650.
func formatEuro(v float64) string {
	digits := strconv.FormatInt(int64(v+0.5), 10)
	var out []byte
	for i := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, digits[i])
	}
	return "€" + string(out)
}

func runNotify(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "test" {
		return fmt.Errorf("usage: funda notify test --config monitor.json --provider NAME")
	}
	fs := flag.NewFlagSet("notify test", flag.ContinueOnError)
	path := fs.String("config", "monitor.json", "monitor config path")
	name := fs.String("provider", "", "provider name")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	c, err := monitor.Load(*path)
	if err != nil {
		return err
	}
	p, ok := c.Providers[*name]
	if !ok {
		return fmt.Errorf("unknown provider %q", *name)
	}
	return monitor.Send(ctx, p, "funda-cli: test notification")
}
func runMonitor(ctx context.Context, s *store.Store, command string, args []string) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	path := fs.String("config", "monitor.json", "monitor config path")
	noNotify := fs.Bool("no-notify", false, "fetch and enrich without sending alerts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := monitor.Load(*path)
	if err != nil {
		return err
	}
	if err := s.InitNotifications(); err != nil {
		return err
	}
	run := func() error {
		if err := checkCycle(ctx, s, c, *noNotify); err != nil {
			return err
		}
		return writeMonitorHeartbeat(os.Getenv("FUNDA_HEALTH_FILE"))
	}
	if command == "check" {
		return run()
	}
	interval, _ := time.ParseDuration(c.Interval)
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "check:", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := run(); err != nil {
				fmt.Fprintln(os.Stderr, "check:", err)
			}
		}
	}
}
func checkCycle(ctx context.Context, s *store.Store, c monitor.Config, noNotify bool) error {
	owner := strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(os.Getpid())
	locked, lockErr := s.AcquireCheckLock(ctx, owner, 2*time.Hour)
	if lockErr != nil {
		return lockErr
	}
	if !locked {
		return fmt.Errorf("another funda check is already running")
	}
	defer s.ReleaseCheckLock(context.Background(), owner)
	// Capture existing references before sync, so the initial scan can still
	// alert on genuinely newly discovered references.
	initializedAtStart := map[string]bool{}
	for _, w := range c.Watches {
		initialized, err := s.WatchInitialized(ctx, w.Name)
		if err != nil {
			return err
		}
		initializedAtStart[w.Name] = initialized
		if !initialized && !c.NotifyExisting {
			for _, city := range w.Cities {
				if err := s.BaselineKnownRefs(ctx, w.Name, w.Source, city, w.Category); err != nil {
					return err
				}
			}
		}
	}
	refresh, _ := time.ParseDuration(c.RefreshAfter)
	cutoff := time.Now().Add(-refresh)
	// Each source/city/category is discovered once, regardless of watch count.
	// The Funda sitemap covers all cities, so it is synced once per category.
	discovered := map[string]bool{}
	for _, w := range c.Watches {
		for _, city := range w.Cities {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := w.Source + "|" + city + "|" + w.Category
			if w.Source != "mvgm" {
				key = w.Source + "|" + w.Category
			}
			if discovered[key] {
				continue
			}
			discovered[key] = true
			var err error
			if w.Source == "mvgm" {
				err = runSync(ctx, s, []string{"--source", "mvgm", "--city", city})
			} else {
				err = runSync(ctx, s, []string{"--source", "funda", "--category", w.Category})
			}
			if err != nil {
				return fmt.Errorf("sync %s: %w", key, err)
			}
		}
	}
	// Refresh new and stale listings before evaluating any watch.
	refreshed := map[string]bool{}
	priceDrops := map[string]string{}
	var candidates []model.ListingRef
	for _, w := range c.Watches {
		for _, city := range w.Cities {
			refs, err := s.RefreshCandidates(ctx, w.Source, city, w.Category, cutoff, c.EnrichLimit)
			if err != nil {
				return err
			}
			candidates = append(candidates, refs...)
		}
	}
	for _, r := range candidates {
		var err error
		key := r.Source + "|" + r.ID
		if refreshed[key] {
			continue
		}
		refreshed[key] = true
		var l model.Listing
		if r.Source == "mvgm" {
			var d model.RentalDetails
			l, d, err = mvgm.Fetch(ctx, "chrome", 30*time.Second, r)
			if err == nil {
				err = s.UpsertListing(ctx, l)
			}
			if err == nil {
				err = s.UpsertRentalDetails(ctx, d)
			}
		} else {
			l, err = enrich.Fetch(ctx, "chrome", 30*time.Second, r.ID)
			if err == nil {
				l.Source = r.Source
				l.ID = r.ID
				if l.URL == "" {
					l.URL = r.URL
				}
				if l.City == "" {
					l.City = r.City
				}
				if l.TransactionType == "" {
					l.TransactionType = r.TransactionType
				}
				err = s.UpsertListing(ctx, l)
			}
		}
		if err == nil {
			err = s.RecordFetchSuccess(ctx, r.Source, r.ID, l.Status, c.StatusRefresh.Interval)
		}
		if err == nil && l.Price > 0 {
			k, pe := s.CurrentPriceEvent(ctx, r.Source, r.ID, l.Price)
			if pe != nil {
				return pe
			}
			if k != "" {
				if pe = s.SavePriceDrop(ctx, r.Source, r.ID, k); pe != nil {
					return pe
				}
				priceDrops[key] = k
			}
		}
		if err == nil {
			err = s.MarkEnrichedLastmod(ctx, r.Source, r.ID, r.LastMod)
		}
		if err != nil {
			var he *client.HTTPStatusError
			code := 0
			if errors.As(err, &he) {
				code = he.Code
			}
			retry := c.StatusRefresh.Interval("unknown")
			if code == http.StatusNotFound {
				retry = c.StatusRefresh.Interval("suspected_removed")
			}
			if code == http.StatusGone {
				retry = c.StatusRefresh.Interval("removed")
			}
			if code == http.StatusTooManyRequests {
				retry = 2 * time.Hour
			}
			if recordErr := s.RecordFetchFailure(ctx, r.Source, r.ID, code, retry); recordErr != nil {
				return recordErr
			}
			fmt.Fprintf(os.Stderr, "enrich %s/%s: %v\n", r.Source, r.ID, err)
		}
	}
	for _, w := range c.Watches {
		initialized := initializedAtStart[w.Name]
		// Query all matching listings; use fetched_at to exclude stale records.
		var listings []model.Listing
		for _, city := range w.Cities {
			found, err := s.Search(ctx, store.SearchQuery{Source: w.Source, City: city, Postcodes: w.Postcodes, Category: w.Category, MaxPrice: w.MaxPrice, MinArea: w.MinArea, Fetched: true, Limit: 100000})
			if err != nil {
				return err
			}
			listings = append(listings, found...)
		}
		matches := 0
		for _, l := range listings {
			generation, active, err := s.ActiveGeneration(ctx, l.Source, l.ID)
			if err != nil {
				return err
			}
			if !active {
				continue
			}
			if l.Price <= 0 || l.LivingArea <= 0 && w.MinArea > 0 || l.Bedrooms < w.MinBedrooms {
				continue
			}
			// Suppress only references known before the first scan. New
			// references discovered during that scan remain eligible.
			baseline, err := s.WasBaselineRef(ctx, w.Name, l.Source, l.ID)
			if err != nil {
				return err
			}
			if !initialized && !c.NotifyExisting && baseline {
				continue
			}
			fetched, err := time.Parse(time.RFC3339, l.FetchedAt)
			if err != nil || fetched.Before(cutoff) {
				continue
			}
			matches++
			if noNotify {
				continue
			}
			events := [][2]string{{"new_match", strconv.Itoa(generation)}}
			if generation > 0 {
				events[0][0] = "reopened"
			}
			drop := priceDrops[l.Source+"|"+l.ID]
			if drop == "" {
				drop, err = s.LatestPriceDrop(ctx, l.Source, l.ID)
				if err != nil {
					return err
				}
			}
			if drop != "" {
				events = append(events, [2]string{"price_drop", drop})
			}
			for _, event := range events {
				eventType, eventKey := event[0], event[1]
				for _, name := range w.Notify {
					if err := s.QueueJob(ctx, w.Name, l.Source, l.ID, name, generation, eventType, eventKey); err != nil {
						return err
					}
					claimed, err := s.ClaimJob(ctx, w.Name, l.Source, l.ID, name, generation, eventType, eventKey)
					if err != nil {
						return err
					}
					if !claimed {
						continue
					}
					var details *model.RentalDetails
					if l.Source == "mvgm" {
						if d, err := s.RentalDetails(ctx, l.Source, l.ID); err == nil {
							details = &d
						}
					}
					message := formatListingMessage(w.Name, eventType, eventKey, l, details)
					sendErr := monitor.Send(ctx, c.Providers[name], message)
					if err := s.CompleteJob(ctx, w.Name, l.Source, l.ID, name, generation, eventType, eventKey, sendErr); err != nil {
						return err
					}
					if sendErr != nil {
						fmt.Fprintf(os.Stderr, "notify %s/%s: %v\n", w.Name, name, sendErr)
					}
				}
			}
		}
		if !initialized {
			if err := s.InitializeWatch(ctx, w.Name); err != nil {
				return err
			}
		}
		fmt.Printf("watch %s: %d fresh matches\n", w.Name, matches)
	}
	return nil
}

func runWatchList(args []string) error {
	fs := flag.NewFlagSet("watch list", flag.ContinueOnError)
	path := fs.String("config", "monitor.json", "monitor config path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := monitor.Load(*path)
	if err != nil {
		return err
	}
	fmt.Printf("Monitoring preferences (%s)\n", *path)
	fmt.Printf("Interval: %s | Refresh after: %s | Notify existing: %t\n", c.Interval, c.RefreshAfter, c.NotifyExisting)
	if len(c.Watches) == 0 {
		fmt.Println("No watch rules configured")
	}
	for _, w := range c.Watches {
		fmt.Printf("\n%s\n  Source: %s | Category: %s | Cities: %s\n", w.Name, w.Source, w.Category, strings.Join(w.Cities, ", "))
		if len(w.Postcodes) > 0 {
			fmt.Printf("  Postcodes: %s\n", strings.Join(w.Postcodes, ", "))
		}
		fmt.Printf("  Max price: %.0f | Min area: %.0f m² | Min bedrooms: %d\n", w.MaxPrice, w.MinArea, w.MinBedrooms)
		fmt.Printf("  Notify: %s\n", strings.Join(w.Notify, ", "))
	}
	fmt.Println("\nNotification destinations:")
	names := make([]string, 0, len(c.Providers))
	for name := range c.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Printf("  %s (%s)\n", name, c.Providers[name].Type)
	}
	return nil
}

// writeMonitorHeartbeat atomically records the most recent successful monitoring cycle.
func writeMonitorHeartbeat(path string) error {
	if path == "" {
		return nil
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, []byte(time.Now().UTC().Format(time.RFC3339Nano)+"\n"), 0600); err != nil {
		return fmt.Errorf("write monitoring heartbeat: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		os.Remove(temp)
		return fmt.Errorf("commit monitoring heartbeat: %w", err)
	}
	return nil
}
