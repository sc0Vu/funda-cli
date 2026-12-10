package app

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/apply"
	"github.com/sc0vu/funda-cli/internal/browser"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/monitor"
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
	if !l.HasDetails {
		log.Warn("listing details not fetched yet, so {address} and {price} are empty; run funda fetch first", "source", l.Source, "id", l.ID)
	}
	message := c.Apply.Render(l)
	fmt.Printf("%s, %s\n%s\n\n%s\n\n", l.Address, l.City, l.URL, message)

	if !*noBrowser {
		profile, err := apply.ProfileDir()
		if err != nil {
			return err
		}
		script, err := apply.FillScript(*c.Apply, message)
		if err != nil {
			return err
		}
		session, err := browser.Open(ctx, l.URL, profile, script)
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
	if err := s.RecordApplication(ctx, l.Source, l.ID, time.Now()); err != nil {
		return err
	}
	fmt.Printf("recorded application to %s %s; watches will not alert on it again\n", l.Source, l.ID)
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
