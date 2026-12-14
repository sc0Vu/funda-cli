// Package sources is the registry of listing sources. Each source discovers
// listing references and fetches one listing's details; the CLI, enrichment
// and the monitor go through this registry instead of switching on source
// names. To add a source, implement Source in its own package-level adapter
// here and add it to registry.
package sources

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/canvas"
	"github.com/sc0vu/funda-cli/internal/enrich"
	"github.com/sc0vu/funda-cli/internal/housinganywhere"
	"github.com/sc0vu/funda-cli/internal/kamernet"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/mvgm"
	"github.com/sc0vu/funda-cli/internal/ourdomain"
	"github.com/sc0vu/funda-cli/internal/sitemap"
	"github.com/sc0vu/funda-cli/internal/vesteda"
)

// FundaSitemapIndex is the default Funda sitemap index.
const FundaSitemapIndex = "https://www.funda.nl/sitemap_index.xml"

// Source is one listing site.
type Source interface {
	// Key is the stable lowercase name stored in every row, e.g. "funda".
	Key() string
	// Categories lists the supported transaction types: rent, buy, newbuild.
	Categories() []string
	// CityScoped reports whether discovery runs per city (true) or once per
	// category for the whole country (false).
	CityScoped() bool
	// Sync discovers listing references. city is empty for nationwide
	// sources; category is one of Categories() or "all".
	Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error)
	// Fetch loads one listing's details. Details may be nil. Errors from
	// HTTP must keep *client.HTTPStatusError reachable via errors.As.
	Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error)
}

var registry = map[string]Source{}

func register(s Source) { registry[s.Key()] = s }

// Replace registers s in place of any source with the same key and returns
// a function that restores the previous state. It lets tests of the
// commands and the monitor run against a fake source; production code
// must not call it.
func Replace(s Source) (restore func()) {
	key := s.Key()
	old, had := registry[key]
	registry[key] = s
	return func() {
		if had {
			registry[key] = old
		} else {
			delete(registry, key)
		}
	}
}

func init() {
	register(Funda{})
	register(MVGM{})
	register(kamernet.Source{})
	register(housinganywhere.Source{})
	register(vesteda.Source{})
	register(canvas.Source{})
	register(ourdomain.Source{})
}

// Get returns the source for key (case-insensitive).
func Get(key string) (Source, error) {
	if s, ok := registry[strings.ToLower(strings.TrimSpace(key))]; ok {
		return s, nil
	}
	return nil, fmt.Errorf("unknown source %q (use %s)", key, strings.Join(Keys(), ", "))
}

// Keys returns all source keys, sorted, with funda first.
func Keys() []string {
	keys := make([]string, 0, len(registry))
	for k := range registry {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i] == "funda" || keys[j] == "funda" {
			return keys[i] == "funda"
		}
		return keys[i] < keys[j]
	})
	return keys
}

// Supports reports whether s handles category ("all" is always accepted).
func Supports(s Source, category string) bool {
	if category == "" || category == "all" {
		return true
	}
	for _, c := range s.Categories() {
		if c == category {
			return true
		}
	}
	return false
}

// Funda discovers listings from the Funda sitemap and fetches details from
// the listing-detail API.
type Funda struct {
	// SitemapURL overrides FundaSitemapIndex (used by `sync --sitemap`).
	SitemapURL string
}

func (Funda) Key() string          { return "funda" }
func (Funda) Categories() []string { return []string{"rent", "buy", "newbuild"} }
func (Funda) CityScoped() bool     { return false }

func (f Funda) Sync(ctx context.Context, profile string, timeout time.Duration, _ string, category string) ([]model.ListingRef, error) {
	u := f.SitemapURL
	if u == "" {
		u = FundaSitemapIndex
	}
	return sitemap.Fetch(ctx, profile, timeout, u, category)
}

func (Funda) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	l, err := enrich.Fetch(ctx, profile, timeout, ref.ID)
	if err != nil {
		return l, nil, err
	}
	l.Source = ref.Source
	l.ID = ref.ID
	if l.URL == "" {
		l.URL = ref.URL
	}
	if l.City == "" {
		l.City = ref.City
	}
	if l.TransactionType == "" {
		l.TransactionType = ref.TransactionType
	}
	return l, nil, nil
}

// MVGM scrapes ikwilhuren.nu (rent only, per city).
type MVGM struct{}

// ApplyLimiter is implemented by sources whose site caps how many open
// applications one account may have at a time.
type ApplyLimiter interface {
	// ApplyLimit returns the cap, the page where the user manages open
	// applications, and a hint on which ones to keep.
	ApplyLimit() (max int, manageURL, keepHint string)
}

// Withdrawer is implemented by sources where funda can remove the user's
// application on the site itself, in apply's logged-in browser.
type Withdrawer interface {
	// WithdrawURL is the page Withdraw expects to run on.
	WithdrawURL() string
	// Withdraw removes the application for listing (URL or ID). run
	// evaluates JavaScript in the browser; confirm gets the site's own
	// description before the irreversible step and aborts on false. A
	// request still in progress on the site (a draw) is refused unless
	// force is set.
	Withdraw(ctx context.Context, listing string, force bool, run func(js string) (string, error), confirm func(desc string) bool) error
}

// AutoApplier is implemented by sources where funda can send an
// application without the user clicking through the form, because the
// site prefills it from the user's account.
type AutoApplier interface {
	// AutoApply sends the application for listing (URL or ID) in apply's
	// logged-in browser: nav opens a URL, run evaluates JavaScript. It may
	// remove requests that can no longer succeed (removed reports
	// their listing IDs or URLs, as the source names them). dryRun sends
	// and removes nothing.
	// who is the applicant's data, for sites that do not prefill it.
	AutoApply(ctx context.Context, who model.Applicant, listing string, dryRun bool, grace time.Duration, nav func(string) error,
		run func(string) (string, error), log func(string, ...any)) (removed []string, sent bool, err error)
}

// Permanent reports whether err says retrying cannot help (the listing is
// too popular, the site refuses requests for it, ...): errors from
// AutoApply mark this with a Permanent() bool method.
func Permanent(err error) bool {
	var p interface{ Permanent() bool }
	return errors.As(err, &p) && p.Permanent()
}

func (MVGM) AutoApply(ctx context.Context, _ model.Applicant, listing string, dryRun bool, grace time.Duration, nav func(string) error,
	run func(string) (string, error), log func(string, ...any)) ([]string, bool, error) {
	res, err := mvgm.AutoApply(ctx, listing, dryRun, grace, nav, run, log)
	var removed []string
	for _, r := range res.Removed {
		removed = append(removed, r.Hash)
	}
	return removed, res.Sent, err
}

func (MVGM) WithdrawURL() string { return mvgm.ManageURL }

func (MVGM) Withdraw(ctx context.Context, listing string, force bool, run func(string) (string, error), confirm func(string) bool) error {
	return mvgm.Withdraw(ctx, listing, force, run, confirm)
}

// ApplyLimit: ikwilhuren.nu accepts 5 open viewing requests per account.
func (MVGM) ApplyLimit() (int, string, string) {
	return 5, "https://ikwilhuren.nu/mijnwoning/",
		`keep requests that show "Drawing viewing requests closes at ...": they are still in the draw`
}

func (MVGM) Key() string          { return "mvgm" }
func (MVGM) Categories() []string { return []string{"rent"} }
func (MVGM) CityScoped() bool     { return true }

func (MVGM) Sync(ctx context.Context, profile string, timeout time.Duration, city, _ string) ([]model.ListingRef, error) {
	return mvgm.Sync(ctx, profile, timeout, city)
}

func (MVGM) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error) {
	l, d, err := mvgm.Fetch(ctx, profile, timeout, ref)
	if err != nil {
		return l, nil, err
	}
	return l, &d, nil
}
