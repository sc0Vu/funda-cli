package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/apply"
	"github.com/sc0vu/funda-cli/internal/browser"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// prepareApply refreshes the listing's details when they are missing (they
// fill {address} and {price}, and older listings have no ContactURL) and
// returns the rendered message and the page to open.
func prepareApply(ctx context.Context, s *store.Store, p apply.Profile, l model.Listing) (model.Listing, string, string) {
	if !l.HasDetails || l.ContactURL == "" {
		ref := model.ListingRef{Source: l.Source, ID: l.ID, URL: l.URL, City: l.City, TransactionType: l.TransactionType}
		if fresh, err := fetchAndStore(ctx, s, ref, "chrome", 30*time.Second); err != nil {
			logging.From(ctx).Warn("could not refresh listing details; using stored data", "source", l.Source, "id", l.ID, "err", err)
		} else {
			l, l.HasDetails = fresh, true
		}
	}
	target := l.URL
	if l.ContactURL != "" {
		target = l.ContactURL
	}
	return l, p.Render(l), target
}

// applySession is one open Chrome window with the fill script, collecting
// the fields the user typed so they can be remembered.
type applySession struct {
	session *browser.Session
	entered apply.Fields
	ended   sync.Once
}

// openApply opens target in apply's Chrome profile with the fill script.
// ctx must outlive the window: cancelling it closes Chrome.
func openApply(ctx context.Context, s *store.Store, p apply.Profile, message, target string) (*applySession, error) {
	profile, err := apply.ProfileDir()
	if err != nil {
		return nil, err
	}
	saved, err := s.ApplyFields(ctx)
	if err != nil {
		return nil, err
	}
	script, err := apply.FillScript(p, message, saved)
	if err != nil {
		return nil, err
	}
	log := logging.From(ctx)
	a := &applySession{}
	a.session, err = browser.Open(ctx, target, profile, browser.Options{
		Script:  script,
		World:   apply.World,
		Binding: apply.Binding,
		OnBinding: func(payload string) {
			if host, fields, ok := apply.ParseFormReport(payload); ok {
				log.Debug("form fields on page (tag|type|name|id|label|form)", "host", host, "fields", "\n"+fields)
				return
			}
			if f, err := apply.ParseField(payload); err == nil {
				a.entered.Add(f)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// recordApplication records that the user sent the application and saves
// the form fields they typed, per host. It returns the hosts and how many
// fields were saved for each.
func recordApplication(ctx context.Context, s *store.Store, source, id string, entered *apply.Fields) (map[string]int, error) {
	now := time.Now()
	if err := s.RecordApplication(ctx, source, id, now); err != nil {
		return nil, err
	}
	saved := map[string]int{}
	if entered == nil {
		return saved, nil
	}
	for host, fields := range entered.ByHost() {
		if err := s.SaveApplyFields(ctx, host, fields, now); err != nil {
			return saved, err
		}
		saved[host] = len(fields)
	}
	return saved, nil
}

// applyLimit reports a source's cap on open applications, or nil when it
// has none. The listing id itself is not counted.
func applyLimit(ctx context.Context, s *store.Store, source, id string) (*api.ApplyLimit, error) {
	src, err := sources.Get(source)
	if err != nil {
		return nil, err
	}
	limiter, ok := src.(sources.ApplyLimiter)
	if !ok {
		return nil, nil
	}
	max, manage, keep := limiter.ApplyLimit()
	open, err := s.OpenApplications(ctx, source)
	if err != nil {
		return nil, err
	}
	lim := &api.ApplyLimit{Source: source, Max: max, ManageURL: manage, KeepHint: keep, Open: []store.Application{}}
	for _, a := range open {
		if a.ListingID != id {
			lim.Open = append(lim.Open, a)
		}
	}
	lim.Reached = len(lim.Open) >= max
	return lim, nil
}

// uiActions implements api.Actions for funda serve: it opens Chrome on this
// machine. One browser session at a time, because apply's Chrome profile
// can only be open once.
type uiActions struct {
	ctx     context.Context // serve's context: windows close when serve stops
	store   *store.Store
	profile *apply.Profile

	mu       sync.Mutex
	busy     string // what holds the browser, "" when free
	applying map[string]*applySession
	pending  map[string]*withdrawal
}

type withdrawal struct {
	source, id string
	desc       chan string // the site's description, once found
	answer     chan bool
	done       chan error
}

func newUIActions(ctx context.Context, s *store.Store, p *apply.Profile) *uiActions {
	return &uiActions{ctx: ctx, store: s, profile: p, applying: map[string]*applySession{}, pending: map[string]*withdrawal{}}
}

var errBrowserBusy = errors.New("apply's Chrome window is in use; finish or close it first")

func (u *uiActions) claim(what string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.busy != "" {
		return fmt.Errorf("%w (%s)", errBrowserBusy, u.busy)
	}
	u.busy = what
	return nil
}

func (u *uiActions) release() {
	u.mu.Lock()
	u.busy = ""
	u.mu.Unlock()
}

func (u *uiActions) listing(ctx context.Context, source, id string) (model.Listing, error) {
	return findListing(ctx, u.store, source, id)
}

// Apply opens the listing's contact form in Chrome, prefilled.
func (u *uiActions) Apply(ctx context.Context, source, id string) (api.ApplyStarted, error) {
	if u.profile == nil {
		return api.ApplyStarted{}, api.ErrNoApplyProfile
	}
	l, err := u.listing(ctx, source, id)
	if err != nil {
		return api.ApplyStarted{}, err
	}
	key := l.Source + "|" + l.ID
	if err := u.claim("applying to " + key); err != nil {
		return api.ApplyStarted{}, err
	}
	l, message, target := prepareApply(u.ctx, u.store, *u.profile, l)
	lim, err := applyLimit(ctx, u.store, l.Source, l.ID)
	if err != nil {
		u.release()
		return api.ApplyStarted{}, err
	}
	a, err := openApply(u.ctx, u.store, *u.profile, message, target)
	if err != nil {
		u.release()
		return api.ApplyStarted{}, uiError(err)
	}
	u.mu.Lock()
	u.applying[key] = a
	u.mu.Unlock()
	// Closing the window ends the session too: Chrome quits and other
	// actions can use the browser. The session stays listed, so I sent
	// it / Not sent still record the typed fields.
	go func() {
		select {
		case <-a.session.Done():
			u.endApply(a)
		case <-u.ctx.Done():
		}
	}()
	return api.ApplyStarted{Source: l.Source, ID: l.ID, Target: target, Message: message, Limit: lim}, nil
}

// endApply closes a's window and frees the browser, once.
func (u *uiActions) endApply(a *applySession) {
	a.ended.Do(func() {
		a.session.Close()
		u.release()
	})
}

// FinishApply closes the window; sent records the application.
func (u *uiActions) FinishApply(ctx context.Context, source, id string, sent bool) (map[string]int, error) {
	key := source + "|" + id
	u.mu.Lock()
	a := u.applying[key]
	delete(u.applying, key)
	u.mu.Unlock()
	if a != nil {
		u.endApply(a)
	}
	if !sent {
		return nil, nil
	}
	var entered *apply.Fields
	if a != nil {
		entered = &a.entered
	}
	return recordApplication(ctx, u.store, source, id, entered)
}

// Applications lists recorded applications and each capped source's limit.
func (u *uiActions) Applications(ctx context.Context) ([]store.Application, []api.ApplyLimit, error) {
	apps, err := u.store.Applications(ctx)
	if err != nil {
		return nil, nil, err
	}
	var limits []api.ApplyLimit
	for _, k := range sources.Keys() {
		lim, err := applyLimit(ctx, u.store, k, "")
		if err != nil {
			return nil, nil, err
		}
		if lim != nil {
			limits = append(limits, *lim)
		}
	}
	return apps, limits, nil
}

// Forget removes a recorded application locally.
func (u *uiActions) Forget(ctx context.Context, source, id string) error {
	removed, err := u.store.DeleteApplication(ctx, source, id)
	if err == nil && !removed {
		err = fmt.Errorf("no application recorded for %s %s", source, id)
	}
	return err
}

// PrepareWithdraw opens the source's manage page, finds the listing's
// request and returns a token and the site's own description. Nothing is
// clicked until ConfirmWithdraw(token, true).
func (u *uiActions) PrepareWithdraw(ctx context.Context, source, id string, force bool) (string, string, error) {
	l, err := u.listing(ctx, source, id)
	if err != nil {
		return "", "", err
	}
	src, err := sources.Get(l.Source)
	if err != nil {
		return "", "", err
	}
	wd, ok := src.(sources.Withdrawer)
	if !ok {
		return "", "", fmt.Errorf("%s: removing on the site is not supported", l.Source)
	}
	if err := u.claim("removing " + l.Source + "|" + l.ID); err != nil {
		return "", "", err
	}
	profile, err := apply.ProfileDir()
	if err != nil {
		u.release()
		return "", "", err
	}
	sess, err := browser.Open(u.ctx, wd.WithdrawURL(), profile, browser.Options{})
	if err != nil {
		u.release()
		return "", "", uiError(err)
	}
	w := &withdrawal{source: l.Source, id: l.ID, desc: make(chan string, 1), answer: make(chan bool, 1), done: make(chan error, 1)}
	token := newToken()
	u.mu.Lock()
	u.pending[token] = w
	u.mu.Unlock()
	go func() {
		defer func() {
			sess.Close()
			u.mu.Lock()
			delete(u.pending, token)
			u.mu.Unlock()
			u.release()
		}()
		run := func(js string) (string, error) { return chromedp.Run(sess.Context(), chromedp.Evaluate[string](js)) }
		confirm := func(desc string) bool {
			w.desc <- desc
			select {
			case ok := <-w.answer:
				return ok
			case <-time.After(2 * time.Minute):
				return false
			case <-u.ctx.Done():
				return false
			}
		}
		err := wd.Withdraw(u.ctx, l.URL, force, run, confirm)
		if err == nil {
			_, err = u.store.DeleteApplication(u.ctx, l.Source, l.ID)
		}
		w.done <- err
	}()
	select {
	case desc := <-w.desc:
		return token, desc, nil
	case err := <-w.done:
		return "", "", err
	case <-ctx.Done():
		w.answer <- false
		return "", "", ctx.Err()
	}
}

// ConfirmWithdraw answers a prepared removal; true removes it on the site.
func (u *uiActions) ConfirmWithdraw(ctx context.Context, token string, ok bool) error {
	u.mu.Lock()
	w := u.pending[token]
	u.mu.Unlock()
	if w == nil {
		return api.ErrUnknownToken
	}
	w.answer <- ok
	select {
	case err := <-w.done:
		if !ok && err != nil {
			return nil // declined: nothing changed
		}
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// defaultDrawGrace is how long after a draw closes a request that was not
// invited counts as lost and may be removed to free a slot.
const defaultDrawGrace = 24 * time.Hour

// autoApply sends an application without the user clicking through the
// form, for sources that support it (sources.AutoApplier), in apply's
// Chrome profile. Requests the source removed to free a slot are forgotten
// locally; a sent application is recorded. dryRun sends nothing.
func autoApply(ctx context.Context, s *store.Store, who model.Applicant, l model.Listing, dryRun bool, grace time.Duration) (sent bool, removed []string, err error) {
	sent, removed, err = runAutoApplier(ctx, who, l, dryRun, grace)
	if len(removed) > 0 {
		forgetRemoved(ctx, s, l.Source, removed)
	}
	if err != nil || !sent || dryRun {
		return sent, removed, err
	}
	_, err = recordApplication(ctx, s, l.Source, l.ID, nil)
	return true, removed, err
}

// runAutoApplier runs the source's automatic application in apply's
// Chrome profile, without touching the store (agents have none).
func runAutoApplier(ctx context.Context, who model.Applicant, l model.Listing, dryRun bool, grace time.Duration) (sent bool, removed []string, err error) {
	src, err := sources.Get(l.Source)
	if err != nil {
		return false, nil, err
	}
	aa, ok := src.(sources.AutoApplier)
	if !ok {
		return false, nil, unsupportedError(l.Source)
	}
	nav, run, closeBrowser, err := openAutoBrowser(ctx)
	if err != nil {
		return false, nil, err
	}
	defer closeBrowser()
	log := logging.From(ctx)
	removed, sent, err = aa.AutoApply(ctx, who, l.URL, dryRun, grace, nav, run, func(msg string, args ...any) {
		log.Info(msg, append([]any{"source", l.Source, "listing", l.ID}, args...)...)
	})
	return sent, removed, err
}

// openAutoBrowser opens apply's Chrome profile for autoApply: nav opens a
// URL, run evaluates JavaScript. Tests replace it.
var openAutoBrowser = func(ctx context.Context) (nav func(string) error, run func(string) (string, error), closeFn func(), err error) {
	profile, err := apply.ProfileDir()
	if err != nil {
		return nil, nil, nil, err
	}
	sess, err := browser.Open(ctx, "about:blank", profile, browser.Options{})
	if err != nil {
		return nil, nil, nil, err
	}
	nav = func(u string) error { _, err := chromedp.Run(sess.Context(), chromedp.Navigate(u)); return err }
	run = func(js string) (string, error) { return chromedp.Run(sess.Context(), chromedp.Evaluate[string](js)) }
	return nav, run, func() { sess.Close() }, nil
}

// forgetRemoved forgets the recorded applications whose listing ID or URL
// ends with one of the removed keys (the source's own IDs, e.g. MVGM
// object hashes).
func forgetRemoved(ctx context.Context, s *store.Store, source string, removed []string) {
	apps, err := s.OpenApplications(ctx, source)
	if err != nil {
		return
	}
	for _, a := range apps {
		for _, key := range removed {
			if key != "" && (strings.HasSuffix(a.ListingID, key) || strings.Contains(a.URL, key)) {
				_, _ = s.DeleteApplication(ctx, source, a.ListingID)
			}
		}
	}
}

// AutoApply sends the application by itself (see autoApply), holding the
// browser like Apply does.
func (u *uiActions) AutoApply(ctx context.Context, source, id string, dryRun bool) (api.AutoApplied, error) {
	l, err := u.listing(ctx, source, id)
	if err != nil {
		return api.AutoApplied{}, err
	}
	if err := u.claim("applying automatically to " + l.Source + "|" + l.ID); err != nil {
		return api.AutoApplied{}, err
	}
	defer u.release()
	sent, removed, err := autoApply(ctx, u.store, applicant(u.profile), l, dryRun, defaultDrawGrace)
	return api.AutoApplied{Sent: sent, DryRun: dryRun, Removed: removed}, uiError(err)
}

// applicant is the data automatic applications may send; empty without an
// apply section (sources that need it then refuse).
func applicant(p *apply.Profile) model.Applicant {
	if p == nil {
		return model.Applicant{}
	}
	return p.Applicant()
}

// unsupportedError: the source has no automatic applications (permanent).
type unsupportedError string

func (e unsupportedError) Error() string {
	return string(e) + ": automatic applications are not supported"
}
func (unsupportedError) Permanent() bool { return true }

// uiError turns errors the UI should show plainly into api errors.
func uiError(err error) error {
	if errors.Is(err, browser.ErrProfileInUse) {
		return api.ErrBrowserBusy
	}
	return err
}
