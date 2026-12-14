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
	auto := fs.Bool("auto", false, "send the application without clicking through the form (MVGM; uses the details saved in your account)")
	dryRun := fs.Bool("dry-run", false, "with --auto: go through the form but do not send, and remove nothing")
	grace := fs.Duration("draw-grace", defaultDrawGrace, "with --auto: a request not invited this long after its draw closed may be removed to free a slot")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: funda apply [--config FILE] [--source NAME] [--no-browser | --auto [--dry-run]] <listing-id>")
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
	if *auto {
		return runAutoApply(ctx, s, applicant(c.Apply), l, *dryRun, *grace)
	}
	l, message, target := prepareApply(ctx, s, *c.Apply, l)
	if err := warnApplyLimit(ctx, s, l.Source, l.ID); err != nil {
		return err
	}
	fmt.Printf("%s, %s\n%s\n\n%s\n\n", l.Address, l.City, target, message)

	var entered *apply.Fields
	if !*noBrowser {
		a, err := openApply(ctx, s, *c.Apply, message, target)
		if err != nil {
			return err
		}
		defer a.session.Close()
		entered = &a.entered
		log.Info("Chrome opened; open the contact form, check the filled fields and send it yourself")
	}
	if !askYes(os.Stdin, os.Stdout, "Did you send the application? [y/N]: ") {
		fmt.Println("not recorded")
		return nil
	}
	saved, err := recordApplication(ctx, s, l.Source, l.ID, entered)
	if err != nil {
		return err
	}
	fmt.Printf("recorded application to %s %s; watches will not alert on it again\n", l.Source, l.ID)
	for host, n := range saved {
		fmt.Printf("saved %d form field(s) for %s; next time they are filled in for you\n", n, host)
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
	lim, err := applyLimit(ctx, s, source, id)
	if err != nil || lim == nil || !lim.Reached {
		return err
	}
	fmt.Printf("warning: %s allows %d open applications and you have %d recorded:\n", source, lim.Max, len(lim.Open))
	for _, a := range lim.Open {
		fmt.Printf("  %s  %-35s %-12s %s\n", a.AppliedAt[:min(10, len(a.AppliedAt))], a.Address, a.City, a.ListingID)
	}
	fmt.Printf("Remove one at %s (%s), then run: funda apply remove --source %s <listing-id>\n\n", lim.ManageURL, lim.KeepHint, source)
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

func runAutoApply(ctx context.Context, s *store.Store, who model.Applicant, l model.Listing, dryRun bool, grace time.Duration) error {
	if l.URL == "" {
		return fmt.Errorf("%s %s has no URL", l.Source, l.ID)
	}
	sent, removed, err := autoApply(ctx, s, who, l, dryRun, grace)
	for _, r := range removed {
		fmt.Printf("removed on the site (could no longer get a viewing): %s\n", r)
	}
	if err != nil {
		return err
	}
	switch {
	case dryRun:
		fmt.Printf("dry run: went through the form for %s, %s; nothing sent\n", l.Address, l.City)
	case sent:
		fmt.Printf("applied automatically to %s, %s (%s %s); recorded\n", l.Address, l.City, l.Source, l.ID)
	}
	return nil
}
