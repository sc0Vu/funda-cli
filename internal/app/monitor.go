package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/sc0vu/funda-cli/internal/client"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/alert"
	"github.com/sc0vu/funda-cli/internal/area"
	"github.com/sc0vu/funda-cli/internal/flood"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

func runNotify(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "test" {
		return fmt.Errorf("usage: funda notify test --config monitor.json --provider NAME")
	}
	fs := flag.NewFlagSet("notify test", flag.ContinueOnError)
	path := fs.String("config", monitor.DefaultPath(), "monitor config path (JSON or YAML; default $FUNDA_CONFIG or ./monitor.{json,yaml,yml})")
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
	path := fs.String("config", monitor.DefaultPath(), "monitor config path (JSON or YAML; default $FUNDA_CONFIG or ./monitor.{json,yaml,yml})")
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
	if command == "check" {
		return runCheck(ctx, s, c, *noNotify)
	}
	return watchLoop(ctx, s, c, *path, *noNotify, nil)
}

// runCheck runs one check cycle and records the heartbeat.
func runCheck(ctx context.Context, s *store.Store, c monitor.Config, noNotify bool) error {
	if err := checkCycle(ctx, s, c, noNotify); err != nil {
		return err
	}
	return writeMonitorHeartbeat(os.Getenv("FUNDA_HEALTH_FILE"))
}

// watchLoop runs a check now and then every c.Interval until ctx ends. A
// failed cycle is logged and retried on the next tick. rec, if not nil,
// records each cycle for `serve --watch`.
func watchLoop(ctx context.Context, s *store.Store, c monitor.Config, path string, noNotify bool, rec *monitorRecorder) error {
	log := logging.For(ctx, logging.ComponentMonitor)
	interval, _ := time.ParseDuration(c.Interval)
	log.Info("watch started", "config", path, "interval", interval.String(), "watches", len(c.Watches))
	// cycle runs one check; nextTick is when the ticker fires next.
	cycle := func(nextTick func() time.Time) {
		rec.started()
		err := runCheck(ctx, s, c, noNotify)
		rec.finished(err, nextTick())
		logCheckErr(log, err)
	}
	// The ticker starts after the first check, as it always has.
	cycle(func() time.Time { return time.Now().Add(interval) })
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Info("watch stopped")
			return nil
		case t := <-ticker.C:
			cycle(func() time.Time {
				next := t.Add(interval)
				for !next.After(time.Now()) {
					next = next.Add(interval) // a slow check skips ticks
				}
				return next
			})
		}
	}
}

// errCheckRunning means another process holds the check lock.
var errCheckRunning = errors.New("another funda check is already running")

// logCheckErr logs a failed watch cycle. A cycle skipped because another
// check holds the lock is expected and logged as a warning.
func logCheckErr(log logging.Logger, err error) {
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		// Ctrl+C or SIGTERM; checkCycle already logged where it stopped.
	case errors.Is(err, errCheckRunning):
		log.Warn("check skipped", "err", err)
	default:
		log.Error("check failed", "err", err)
	}
}

// logFetchFailure picks the level for a failed listing fetch. 404 and 410
// are the normal way a listing disappears, so they log at info; other
// failures log at warn.
func logFetchFailure(log logging.Logger, code int) func(msg string, args ...any) {
	if code == http.StatusNotFound || code == http.StatusGone {
		return log.Info
	}
	return log.Warn
}

func checkCycle(ctx context.Context, s *store.Store, c monitor.Config, noNotify bool) error {
	log := logging.For(ctx, logging.ComponentMonitor)
	started := time.Now()
	owner := strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.Itoa(os.Getpid())
	locked, lockErr := s.AcquireCheckLock(ctx, owner, 2*time.Hour)
	if lockErr != nil {
		return lockErr
	}
	if !locked {
		return errCheckRunning
	}
	defer s.ReleaseCheckLock(context.Background(), owner)
	log.Info("check started", "watches", len(c.Watches), "notify", !noNotify)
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
			log.Info("baselining existing listings for new watch", "watch", w.Name)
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
	// A failed sync (403, a site redesign) only means no new references
	// from that source this cycle: its known listings are still refreshed
	// one by one and alert or auto-apply only on a fresh, successful
	// detail fetch, and the other sources carry on. The check fails only
	// when every sync failed.
	discovered := map[string]bool{}
	syncs, syncFailures := 0, 0
	var lastSyncErr error
	for _, w := range c.Watches {
		for _, city := range w.Cities {
			if err := ctx.Err(); err != nil {
				return err
			}
			src, err := sources.Get(w.Source)
			if err != nil {
				return err
			}
			// Nationwide sources (Funda, Kamernet, Vesteda) are synced once
			// per category with no city, so every watch city is covered;
			// passing the first watch city made Vesteda drop the others.
			key, syncCity := w.Source+"|"+city+"|"+w.Category, city
			if !src.CityScoped() {
				key, syncCity = w.Source+"|"+w.Category, ""
			}
			if discovered[key] {
				continue
			}
			discovered[key] = true
			syncs++
			if _, err := syncSource(ctx, s, w.Source, syncCity, w.Category, defaultIndex, "chrome", 30*time.Second); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				syncFailures++
				lastSyncErr = fmt.Errorf("sync %s: %w", key, err)
				log.Warn("source sync failed; no new references from it this cycle", "source", w.Source, "city", city, "category", w.Category, "err", err)
			}
		}
	}
	if syncs > 0 && syncFailures == syncs {
		return lastSyncErr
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
			log.Debug("refresh candidates", "watch", w.Name, "city", city, "count", len(refs))
			candidates = append(candidates, refs...)
		}
	}
	fetchedOK, fetchFailed := 0, 0
	for _, r := range candidates {
		if err := ctx.Err(); err != nil {
			log.Info("check interrupted", "fetched", fetchedOK, "failed", fetchFailed)
			return err
		}
		key := r.Source + "|" + r.ID
		if refreshed[key] {
			continue
		}
		refreshed[key] = true
		_, drop, code, retry, fetchErr, err := refreshListing(ctx, s, r, c.StatusRefresh.Interval)
		if (err != nil || fetchErr != nil) && ctx.Err() != nil {
			// Interrupted mid-fetch: the failure says nothing about the listing.
			log.Info("check interrupted", "fetched", fetchedOK, "failed", fetchFailed)
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if fetchErr != nil {
			fetchFailed++
			logFetchFailure(log, code)("listing fetch failed", "source", r.Source, "id", r.ID, "http_status", code, "retry_in", retry.String(), "err", fetchErr)
			continue
		}
		if drop != "" {
			priceDrops[key] = drop
		}
		fetchedOK++
		log.Debug("listing refreshed", "source", r.Source, "id", r.ID, "city", r.City)
	}
	log.Info("listings refreshed", "fetched", fetchedOK, "failed", fetchFailed)
	if err := runStatusCheck(ctx, s, c, refreshed); err != nil {
		return err
	}
	var floodClient *flood.Client
	var areaClient *area.Client
	for _, w := range c.Watches {
		initialized := initializedAtStart[w.Name]
		// Query all matching listings; use fetched_at to exclude stale records.
		var listings []model.Listing
		for _, city := range w.Cities {
			found, err := s.Search(ctx, w.Query(city))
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
			if !w.Accepts(l) {
				continue
			}
			// Listings known before the watch's first scan never alert,
			// in that scan or later, unless they come back on the market
			// (a new generation). References discovered during the first
			// scan are not baselined and remain eligible.
			if !c.NotifyExisting && generation == 0 {
				baseline, err := s.WasBaselineRef(ctx, w.Name, l.Source, l.ID)
				if err != nil {
					return err
				}
				if baseline {
					continue
				}
			}
			// Listings the user already applied to need no more alerts.
			appliedAt, err := s.AppliedAt(ctx, l.Source, l.ID)
			if err != nil {
				return err
			}
			if appliedAt != "" {
				continue
			}
			fetched, err := time.Parse(time.RFC3339, l.FetchedAt)
			if err != nil || fetched.Before(cutoff) {
				continue
			}
			if w.UsesFlood() {
				// Cached per postcode, so each location costs one lookup.
				if floodClient == nil {
					floodClient = newFloodClient(20 * time.Second)
				}
				risk, known, err := listingFlood(ctx, s, floodClient, l, false)
				if err != nil {
					log.Warn("flood lookup failed; listing kept", "watch", w.Name, "listing", l.Source+"/"+l.ID, "err", err)
					known = false
				}
				if !w.AcceptsFlood(risk, known) {
					log.Debug("listing skipped by max_flood_depth", "watch", w.Name, "listing", l.Source+"/"+l.ID, "depth", risk.MaxDepth)
					continue
				}
			}
			if w.UsesArea() {
				// Cached per postcode, so each location costs one lookup.
				if areaClient == nil {
					areaClient = newAreaClient(20 * time.Second)
				}
				info, known, err := listingArea(ctx, s, areaClient, l, false)
				if err != nil {
					log.Warn("area lookup failed; listing kept", "watch", w.Name, "listing", l.Source+"/"+l.ID, "err", err)
					known = false
				}
				if !w.AcceptsArea(info, known) {
					log.Debug("listing skipped by min_safety", "watch", w.Name, "listing", l.Source+"/"+l.ID, "safety", info.Safety)
					continue
				}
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
				drop, err = s.LatestPriceDrop(ctx, l.Source, l.ID, l.Price)
				if err != nil {
					return err
				}
			}
			if drop != "" {
				events = append(events, [2]string{"price_drop", drop})
			}
			note := ""
			if w.AutoApply && c.Agent != nil {
				// An agent on another machine applies (see agent.go).
				queued, err := s.EnqueueJob(ctx, w.Name, l.Source, l.ID, autoApplyJob, generation, "auto_apply", strconv.Itoa(generation))
				if err != nil {
					return err
				}
				if queued {
					note = "⏳ Queued for automatic application by your funda agent.\n"
				}
			} else if w.AutoApply {
				applied, gaveUp, n, err := monitorAutoApply(ctx, s, applicant(c.Apply), w.Name, l, generation)
				if err != nil {
					return err
				}
				note = n
				if applied {
					// One alert says it all; the listing is now applied
					// and gets no further alerts.
					events = [][2]string{{"auto_applied", strconv.Itoa(generation)}}
				}
				if gaveUp {
					// Retries run in later cycles, after the match alert
					// went out: the last failure gets its own alert.
					events = append(events, [2]string{"auto_apply_failed", strconv.Itoa(generation)})
				}
			}
			for _, event := range events {
				if err := notifyWatch(ctx, s, c, w, l, generation, event[0], event[1], note); err != nil {
					return err
				}
			}
		}
		if !initialized {
			if err := s.InitializeWatch(ctx, w.Name); err != nil {
				return err
			}
		}
		log.Info("watch checked", "watch", w.Name, "candidates", len(listings), "fresh_matches", matches)
	}
	if !noNotify {
		if err := retryAlerts(ctx, s, c); err != nil {
			return err
		}
		if err := checkAgentOnline(ctx, s, c, time.Now()); err != nil {
			return err
		}
	}
	log.Info("check finished", "duration", time.Since(started).Round(time.Millisecond).String())
	return nil
}

func runWatchList(args []string) error {
	fs := flag.NewFlagSet("watch list", flag.ContinueOnError)
	path := fs.String("config", monitor.DefaultPath(), "monitor config path (JSON or YAML; default $FUNDA_CONFIG or ./monitor.{json,yaml,yml})")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := monitor.Load(*path)
	if err != nil {
		return err
	}
	fmt.Printf("Monitoring preferences (%s)\n", *path)
	fmt.Printf("Interval: %s | Refresh after: %s | Notify existing: %t\n", c.Interval, c.RefreshAfter, c.NotifyExisting)
	if sc := c.StatusCheck; sc != nil {
		fmt.Printf("Status check: %s %s in %s, up to %d listings per cycle, each at most every %s\n", sc.Source, sc.Category, strings.Join(sc.Cities, ", "), sc.Limit, sc.OlderThan)
	}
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
		if w.MaxFloodDepth != nil {
			fmt.Printf("  Flood: max depth %s, shown in alerts\n", model.FormatDepth(*w.MaxFloodDepth))
		} else if w.ShowFlood {
			fmt.Println("  Flood: shown in alerts")
		}
		if w.MinSafety != nil {
			fmt.Printf("  Neighbourhood: safety at least %d/9, shown in alerts\n", *w.MinSafety)
		} else if w.ShowArea {
			fmt.Println("  Neighbourhood: shown in alerts")
		}
		if w.AutoApply {
			fmt.Println("  Auto-apply: on (sends viewing requests by itself)")
		}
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

// sendNotification sends an alert; tests replace it.
var sendNotification = monitor.Send

// autoApplyJob is the notification_jobs provider name under which
// automatic applications are tracked: one job per watch, listing and
// generation, retried with the jobs' backoff (at most 5 attempts) and
// listed in the alert history.
const autoApplyJob = "auto_apply"

// monitorAutoApply applies to l for watch if its auto-apply job is due.
// applied reports a sent application; note is a line for this cycle's
// alerts (why it failed, or what it removed). Only store errors are
// returned; a failed application is recorded on the job.
func monitorAutoApply(ctx context.Context, s *store.Store, who model.Applicant, watch string, l model.Listing, generation int) (applied, gaveUp bool, note string, err error) {
	key := strconv.Itoa(generation)
	if err := s.QueueJob(ctx, watch, l.Source, l.ID, autoApplyJob, generation, "auto_apply", key); err != nil {
		return false, false, "", err
	}
	claimed, err := s.ClaimJob(ctx, watch, l.Source, l.ID, autoApplyJob, generation, "auto_apply", key)
	if err != nil || !claimed {
		return false, false, "", err
	}
	log := logging.From(ctx)
	sent, removed, applyErr := autoApply(ctx, s, who, l, false, defaultDrawGrace)
	if applyErr == nil && !sent {
		applyErr = errors.New("not sent")
	}
	permanent := applyErr != nil && sources.Permanent(applyErr)
	finish := s.CompleteJob
	if permanent {
		finish = s.SkipJob
	}
	if err := finish(context.WithoutCancel(ctx), watch, l.Source, l.ID, autoApplyJob, generation, "auto_apply", key, applyErr); err != nil {
		return false, false, "", err
	}
	if len(removed) > 0 {
		note = fmt.Sprintf("🗑 Removed %d request(s) on %s that could no longer get a viewing.\n", len(removed), l.Source)
	}
	if permanent {
		log.Info("automatic application skipped", "watch", watch, "listing", l.Source+"/"+l.ID, "reason", applyErr)
		return false, false, note + "⏭ Not applied automatically: " + applyErr.Error() + "\n", nil
	}
	if applyErr != nil {
		log.Warn("automatic application failed", "watch", watch, "listing", l.Source+"/"+l.ID, "err", applyErr)
		attempts, err := s.JobAttempts(context.WithoutCancel(ctx), watch, l.Source, l.ID, autoApplyJob, generation, "auto_apply", key)
		if err != nil {
			return false, false, "", err
		}
		if attempts >= store.MaxJobAttempts {
			return false, true, note + gaveUpNote(attempts, applyErr.Error()), nil
		}
		return false, false, note + "⚠️ Automatic application failed: " + applyErr.Error() + "\n", nil
	}
	log.Info("applied automatically", "watch", watch, "listing", l.Source+"/"+l.ID)
	return true, false, note, nil
}

// gaveUpNote is the alert line when automatic applications stop retrying.
func gaveUpNote(attempts int, reason string) string {
	return fmt.Sprintf("❌ Gave up applying automatically after %d tries: %s\nApply yourself from the listing page.\n", attempts, reason)
}

// notifyWatch sends one alert event for l to each of w's providers, once
// per provider (notification jobs). note is put before the message and
// kept with the job, so a retry sends the same message.
func notifyWatch(ctx context.Context, s *store.Store, c monitor.Config, w monitor.Watch, l model.Listing, generation int, eventType, eventKey, note string) error {
	for _, name := range w.Notify {
		if err := s.QueueAlert(ctx, w.Name, l.Source, l.ID, name, generation, eventType, eventKey, note); err != nil {
			return err
		}
		if err := sendAlert(ctx, s, c, w, l, name, generation, eventType, eventKey, note); err != nil {
			return err
		}
	}
	return nil
}

// sendAlert claims a queued alert job and sends it to provider name. A
// job that is not due (sent, leased, waiting for its backoff) is left.
func sendAlert(ctx context.Context, s *store.Store, c monitor.Config, w monitor.Watch, l model.Listing, name string, generation int, eventType, eventKey, note string) error {
	log := logging.From(ctx)
	claimed, err := s.ClaimJob(ctx, w.Name, l.Source, l.ID, name, generation, eventType, eventKey)
	if err != nil || !claimed {
		return err
	}
	var details *model.RentalDetails
	if d, err := s.RentalDetails(ctx, l.Source, l.ID); err == nil {
		details = &d
	}
	var floodRisk *model.FloodRisk
	if key := model.FloodKey(l); w.UsesFlood() && key != "" {
		// The match loop filled the cache; read it, never fetch here.
		if r, ok, err := s.Flood(ctx, key); err == nil && ok {
			floodRisk = &r
		}
	}
	var areaInfo *model.AreaInfo
	if key := model.LocationKey(l); w.UsesArea() && key != "" {
		// The match loop filled the cache; read it, never fetch here.
		if a, ok, err := s.Area(ctx, key); err == nil && ok {
			areaInfo = &a
		}
	}
	message := note + alert.FormatWith(w.Name, eventType, eventKey, l, details, floodRisk, areaInfo)
	sendErr := sendNotification(ctx, c.Providers[name], message)
	// Record the outcome even if Ctrl+C arrived during Send:
	// a job left "sending" would be resent after 3 minutes.
	if err := s.CompleteJob(context.WithoutCancel(ctx), w.Name, l.Source, l.ID, name, generation, eventType, eventKey, sendErr); err != nil {
		return err
	}
	if sendErr != nil {
		log.Error("notification failed", "watch", w.Name, "provider", name, "event", eventType, "listing", l.Source+"/"+l.ID, "err", sendErr)
	} else {
		log.Info("notification sent", "watch", w.Name, "provider", name, "event", eventType, "listing", l.Source+"/"+l.ID)
	}
	return nil
}

// listingEvents are alerts about a listing on the market; they are only
// worth retrying while it still is, in the same generation. Other events
// (automatic application outcomes) report something that happened and
// are retried regardless.
var listingEvents = map[string]bool{"new_match": true, "reopened": true, "price_drop": true}

// retryAlerts sends alert jobs that are due again (failed past their
// backoff, a lease that ran out, or queued and never sent), independent
// of whether their listing still matches: an applied listing is skipped
// by the match loop, but its "Applied automatically" alert must still go
// out. Jobs whose watch or provider left the config are left alone.
func retryAlerts(ctx context.Context, s *store.Store, c monitor.Config) error {
	log := logging.From(ctx)
	due, err := s.DueAlerts(ctx, store.AutoApplyProvider, 24*time.Hour, 100)
	if err != nil {
		return err
	}
	watches := map[string]monitor.Watch{}
	for _, w := range c.Watches {
		watches[w.Name] = w
	}
	for _, j := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		w, ok := watches[j.Watch]
		if !ok || !slices.Contains(w.Notify, j.Provider) {
			continue
		}
		if _, ok := c.Providers[j.Provider]; !ok {
			continue
		}
		if listingEvents[j.EventType] {
			gen, active, err := s.ActiveGeneration(ctx, j.Source, j.ListingID)
			if err != nil {
				return err
			}
			if !active || gen != j.Generation {
				if err := s.SkipJob(ctx, j.Watch, j.Source, j.ListingID, j.Provider, j.Generation, j.EventType, j.EventKey, errors.New("listing no longer on the market")); err != nil {
					return err
				}
				continue
			}
		}
		l, err := findListing(ctx, s, j.Source, j.ListingID)
		if err != nil {
			log.Warn("alert retry: listing not found", "watch", j.Watch, "listing", j.Source+"/"+j.ListingID, "err", err)
			continue
		}
		if err := sendAlert(ctx, s, c, w, l, j.Provider, j.Generation, j.EventType, j.EventKey, j.Note); err != nil {
			return err
		}
	}
	return nil
}

// refreshListing fetches one listing, stores it, and records its lifecycle
// status, status history and price drop: the monitor's refresh, shared
// with "funda stats build". A failed fetch (or failed bookkeeping after
// it) is recorded as a fetch failure and returned as fetchErr with its HTTP
// code and retry delay, unless ctx was cancelled; err is a store error
// that should stop the caller.
func refreshListing(ctx context.Context, s *store.Store, r model.ListingRef, interval func(string) time.Duration) (l model.Listing, drop string, code int, retry time.Duration, fetchErr, err error) {
	l, fetchErr = fetchAndStore(ctx, s, r, "chrome", 30*time.Second)
	if fetchErr == nil {
		fetchErr = s.RecordFetchSuccess(ctx, r.Source, r.ID, l.Status, interval)
	}
	if fetchErr == nil && l.Price > 0 {
		if drop, err = s.CurrentPriceEvent(ctx, r.Source, r.ID, l.Price); err != nil {
			return l, "", 0, 0, nil, err
		}
		if drop != "" {
			if err = s.SavePriceDrop(ctx, r.Source, r.ID, drop); err != nil {
				return l, "", 0, 0, nil, err
			}
		}
	}
	if fetchErr == nil {
		fetchErr = s.MarkEnrichedLastmod(ctx, r.Source, r.ID, r.LastMod)
	}
	if fetchErr == nil {
		return l, drop, 0, 0, nil, nil
	}
	if ctx.Err() != nil {
		return l, "", 0, 0, fetchErr, nil
	}
	var he *client.HTTPStatusError
	if errors.As(fetchErr, &he) {
		code = he.Code
	}
	retry = interval("unknown")
	switch code {
	case http.StatusNotFound:
		retry = interval("suspected_removed")
	case http.StatusGone:
		retry = interval("removed")
	case http.StatusTooManyRequests:
		retry = 2 * time.Hour
	}
	if err = s.RecordFetchFailure(ctx, r.Source, r.ID, code, retry); err != nil {
		return l, "", code, retry, fetchErr, err
	}
	return l, "", code, retry, fetchErr, nil
}

// runStatusCheck is the config's status_check: up to its limit of listing
// pages in its cities, checked like the watches' listings so the market
// statistics know their status. Listings refreshed this cycle are skipped.
func runStatusCheck(ctx context.Context, s *store.Store, c monitor.Config, refreshed map[string]bool) error {
	sc := c.StatusCheck
	if sc == nil {
		return nil
	}
	log := logging.For(ctx, logging.ComponentMonitor)
	cutoff := time.Now().Add(-sc.MinAge())
	checked, failed := 0, 0
	for _, city := range sc.Cities {
		if checked >= sc.Limit {
			break
		}
		// Ask for enough to cover listings this cycle already refreshed.
		refs, err := s.StatusCandidates(ctx, sc.Source, city, sc.Category, cutoff, sc.Limit-checked+len(refreshed))
		if err != nil {
			return err
		}
		for _, r := range refs {
			if checked >= sc.Limit {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			key := r.Source + "|" + r.ID
			if refreshed[key] {
				continue
			}
			refreshed[key] = true
			_, _, code, _, fetchErr, err := refreshListing(ctx, s, r, c.StatusRefresh.Interval)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			checked++
			if fetchErr != nil {
				failed++
				logFetchFailure(log, code)("status check fetch failed", "source", r.Source, "id", r.ID, "http_status", code, "err", fetchErr)
			}
		}
	}
	if checked > 0 {
		log.Info("status check", "checked", checked, "failed", failed)
	}
	return nil
}
