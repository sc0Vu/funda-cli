package app

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/sc0vu/funda-cli/internal/apply"
	"github.com/sc0vu/funda-cli/internal/browser"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// runApply prepares an application for one listing: it prints the message
// from the config's apply template, opens the listing in a visible Chrome
// window that prefills the contact form, and records the application once
// the user confirms they sent it. It never submits the form itself.
func runApply(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	path := fs.String("config", monitor.DefaultPath(), "monitor config path with an apply section")
	source := fs.String("source", "all", sourceHelp(true))
	noBrowser := fs.Bool("no-browser", false, "only print the message; do not open Chrome")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: funda apply [--config FILE] [--source NAME] [--no-browser] <listing-id>")
	}
	c, err := monitor.Load(*path)
	if err != nil {
		return err
	}
	if c.Apply == nil {
		return fmt.Errorf("%s has no apply section (name, email, phone, message)", *path)
	}
	l, err := findListing(ctx, s, *source, fs.Arg(0))
	if err != nil {
		return err
	}
	log := logging.From(ctx)
	if at, err := s.AppliedAt(ctx, l.Source, l.ID); err != nil {
		return err
	} else if at != "" {
		log.Warn("already applied to this listing", "source", l.Source, "id", l.ID, "applied_at", at)
	}
	if !l.HasDetails || l.ContactURL == "" {
		// Fetch details now: they fill {address} and {price}, and listings
		// stored before contact pages were recorded have no ContactURL.
		ref := model.ListingRef{Source: l.Source, ID: l.ID, URL: l.URL, City: l.City, TransactionType: l.TransactionType}
		if fresh, err := fetchAndStore(ctx, s, ref, "chrome", 30*time.Second); err != nil {
			log.Warn("could not refresh listing details; using stored data", "source", l.Source, "id", l.ID, "err", err)
		} else {
			l, l.HasDetails = fresh, true
		}
	}
	if err := warnApplyLimit(ctx, s, l.Source, l.ID); err != nil {
		return err
	}
	message := c.Apply.Render(l)
	target := l.URL
	if l.ContactURL != "" {
		target = l.ContactURL
	}
	fmt.Printf("%s, %s\n%s\n\n%s\n\n", l.Address, l.City, target, message)

	var entered apply.Fields
	if !*noBrowser {
		profile, err := apply.ProfileDir()
		if err != nil {
			return err
		}
		saved, err := s.ApplyFields(ctx)
		if err != nil {
			return err
		}
		script, err := apply.FillScript(*c.Apply, message, saved)
		if err != nil {
			return err
		}
		session, err := browser.Open(ctx, target, profile, browser.Options{
			Script:  script,
			World:   apply.World,
			Binding: apply.Binding,
			OnBinding: func(payload string) {
				if host, fields, ok := apply.ParseFormReport(payload); ok {
					log.Debug("form fields on page (tag|type|name|id|label|form)", "host", host, "fields", "\n"+fields)
					return
				}
				if f, err := apply.ParseField(payload); err == nil {
					entered.Add(f)
				}
			},
		})
		if err != nil {
			return err
		}
		defer session.Close()
		log.Info("Chrome opened; open the contact form, check the filled fields and send it yourself", "profile", profile)
	}
	if !askYes(os.Stdin, os.Stdout, "Did you send the application? [y/N]: ") {
		fmt.Println("not recorded")
		return nil
	}
	now := time.Now()
	if err := s.RecordApplication(ctx, l.Source, l.ID, now); err != nil {
		return err
	}
	fmt.Printf("recorded application to %s %s; watches will not alert on it again\n", l.Source, l.ID)
	for host, fields := range entered.ByHost() {
		if err := s.SaveApplyFields(ctx, host, fields, now); err != nil {
			return err
		}
		fmt.Printf("saved %d form field(s) for %s; next time they are filled in for you\n", len(fields), host)
	}
	return nil
}

func runApplyFields(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("apply fields", flag.ContinueOnError)
	clearSaved := fs.Bool("clear", false, "delete saved form values (all hosts, or --host)")
	host := fs.String("host", "", "only this host, e.g. www.funda.nl")
	jsonOut := fs.Bool("json", false, "print saved values as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *clearSaved {
		n, err := s.ClearApplyFields(ctx, strings.ToLower(*host))
		if err != nil {
			return err
		}
		fmt.Printf("deleted %d saved form value(s)\n", n)
		return nil
	}
	all, err := s.ApplyFields(ctx)
	if err != nil {
		return err
	}
	if *host != "" {
		all = map[string]map[string]string{strings.ToLower(*host): all[strings.ToLower(*host)]}
	}
	if *jsonOut {
		return writeJSON(all)
	}
	hosts := make([]string, 0, len(all))
	for h, fields := range all {
		if len(fields) > 0 {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		fmt.Println("no saved form values")
		return nil
	}
	sort.Strings(hosts)
	for _, h := range hosts {
		fmt.Println(h)
		names := make([]string, 0, len(all[h]))
		for k := range all[h] {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			fmt.Printf("  %s = %s\n", k, all[h][k])
		}
	}
	return nil
}

// askYes prints prompt to w and reports whether the answer read from r is
// y or yes. End of input counts as no.
func askYes(r io.Reader, w io.Writer, prompt string) bool {
	fmt.Fprint(w, prompt)
	line, _ := bufio.NewReader(r).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func runApplyList(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("apply list", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "print applications as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	apps, err := s.Applications(ctx)
	if err != nil {
		return err
	}
	if *jsonOut {
		if apps == nil {
			apps = []store.Application{}
		}
		return writeJSON(apps)
	}
	if len(apps) == 0 {
		fmt.Println("no applications recorded")
		return nil
	}
	for _, a := range apps {
		fmt.Printf("%s  %-15s %-10s %-35s %-12s %6.0f  %s\n", a.AppliedAt, a.Source, a.ListingID, a.Address, a.City, a.Price, a.URL)
	}
	return nil
}

// warnApplyLimit prints a warning when the listing's source caps open
// applications and the applications recorded here already reach the cap.
// It only warns: the user frees a slot on the site, then runs
// "funda apply remove". Applications sent outside funda are not counted.
func warnApplyLimit(ctx context.Context, s *store.Store, source, id string) error {
	src, err := sources.Get(source)
	if err != nil {
		return err
	}
	limiter, ok := src.(sources.ApplyLimiter)
	if !ok {
		return nil
	}
	max, manage, keep := limiter.ApplyLimit()
	open, err := s.OpenApplications(ctx, source)
	if err != nil {
		return err
	}
	others := 0
	for _, a := range open {
		if a.ListingID != id {
			others++
		}
	}
	if others < max {
		return nil
	}
	fmt.Printf("warning: %s allows %d open applications and you have %d recorded:\n", source, max, others)
	for _, a := range open {
		if a.ListingID != id {
			fmt.Printf("  %s  %-35s %-12s %s\n", a.AppliedAt[:min(10, len(a.AppliedAt))], a.Address, a.City, a.ListingID)
		}
	}
	fmt.Printf("Remove one at %s (%s), then run: funda apply remove --source %s <listing-id>\n\n", manage, keep, source)
	return nil
}

// runApplyRemove forgets a recorded application, so it no longer counts
// toward the site's cap. With --site it first removes the application on
// the site itself (sources implementing sources.Withdrawer), after asking.
func runApplyRemove(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("apply remove", flag.ContinueOnError)
	source := fs.String("source", "all", sourceHelp(true))
	site := fs.Bool("site", false, "also remove it on the site, in apply's Chrome window (asks first)")
	force := fs.Bool("force", false, "with --site: remove even a request that is still in a viewing draw")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: funda apply remove [--source NAME] [--site [--force]] <listing-id>")
	}
	src, id, url := *source, fs.Arg(0), ""
	if src == "all" || *site {
		l, err := findListing(ctx, s, src, id)
		if err != nil {
			return err
		}
		src, id, url = l.Source, l.ID, l.URL
	}
	if *site {
		if err := withdrawOnSite(ctx, src, id, url, *force); errors.Is(err, errNotRemoved) {
			fmt.Println("not removed")
			return nil
		} else if err != nil {
			return err
		}
	}
	removed, err := s.DeleteApplication(ctx, src, id)
	if *site && err == nil && !removed {
		return nil // removed on the site; never recorded here
	}
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("no application recorded for %s %s", src, id)
	}
	fmt.Printf("removed application to %s %s from funda (withdraw it on the site yourself)\n", src, id)
	return nil
}

// errNotRemoved: the user answered no; nothing changed.
var errNotRemoved = errors.New("not removed")

// withdrawOnSite removes the application on the source's site in apply's
// Chrome profile, where the user is logged in. The source asks through
// askYes before the irreversible click.
func withdrawOnSite(ctx context.Context, source, id, url string, force bool) error {
	src, err := sources.Get(source)
	if err != nil {
		return err
	}
	w, ok := src.(sources.Withdrawer)
	if !ok {
		return fmt.Errorf("%s: removing on the site is not supported; remove it there yourself, then run apply remove without --site", source)
	}
	profile, err := apply.ProfileDir()
	if err != nil {
		return err
	}
	session, err := browser.Open(ctx, w.WithdrawURL(), profile, browser.Options{})
	if err != nil {
		return err
	}
	defer session.Close()
	run := func(js string) (string, error) {
		return chromedp.Run(session.Context(), chromedp.Evaluate[string](js))
	}
	declined := false
	confirm := func(desc string) bool {
		ok := askYes(os.Stdin, os.Stdout, fmt.Sprintf("%s on %s (%s)? This cannot be undone. [y/N]: ", desc, source, id))
		declined = !ok
		return ok
	}
	if err := w.Withdraw(ctx, url, force, run, confirm); err != nil {
		if declined {
			return errNotRemoved
		}
		return err
	}
	fmt.Printf("removed on the site: %s %s\n", source, id)
	return nil
}
