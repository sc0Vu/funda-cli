package mvgm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// manageURLEnglish opens /mijnwoning/ in English: ?lang=en sets the
// session's language and redirects to the plain URL. The card texts
// AutoApply reads ("no more viewings possible", "closes at") are then
// English whatever language the user picked on the site.
const manageURLEnglish = ManageURL + "?lang=en"

// MaxOpen is how many open viewing requests ikwilhuren.nu accepts.
const MaxOpen = 5

// Account request stages on /mijnwoning/, from the cards' bg-status-*
// class. Only StageRequest can end in a lost draw; later stages mean the
// user was invited and are never removed by funda.
const (
	StageInterest = "interesse" // form opened, nothing sent
	StageRequest  = "aanvraag"  // viewing request sent
)

// Req is one card on /mijnwoning/.
type Req struct {
	Hash     string    `json:"hash"`
	UUID     string    `json:"uuid"`
	Label    string    `json:"label"`
	Stage    string    `json:"stage"`
	ClosesAt time.Time `json:"-"`
	Closes   string    `json:"closes"` // "09:00 14-12" as shown
	Status   string    `json:"status"` // the card's status text
}

// fullRE matches MVGM's card text for a listing without viewings left.
// AutoApply reads the page in English (manageURLEnglish); the Dutch
// alternative is a fallback and unverified.
var fullRE = regexp.MustCompile(`(?i)no more viewings possible|geen bezichtigingen meer mogelijk`)

// Full reports a card without a stage whose status says MVGM registered
// interest but has no viewings left ("There are currently no more
// viewings possible"). A card without a stage but without that text is
// not Full: a missing status dot may also mean the page layout changed,
// and AutoApply must not remove every card then.
func (r Req) Full() bool { return r.Stage == "" && fullRE.MatchString(r.Status) }

// Unknown reports a card without a stage that is not Full: AutoApply
// leaves it alone.
func (r Req) Unknown() bool { return r.Stage == "" && !r.Full() }

// Open reports whether r holds one of the account's request slots.
func (r Req) Open() bool { return r.Stage != "" && r.Stage != StageInterest }

// Lost reports whether r's draw closed more than grace ago while it is
// still a plain request (not invited): the user was not selected.
func (r Req) Lost(now time.Time, grace time.Duration) bool {
	return r.Stage == StageRequest && !r.ClosesAt.IsZero() && now.After(r.ClosesAt.Add(grace))
}

const requestsJS = `(() => {
  const login = !!document.querySelector('form#frmLogin, input[name=txtWachtwoord]');
  const out = [];
  // cardOf: the request card around a trash link: its list item, or else
  // the largest ancestor holding this trash link only, below <body>.
  // Never the page itself: it holds the status legend (#mdlHomeSteps) and
  // other listings' links.
  const cardOf = a => {
    const li = a.closest('li.list-group-item, .list-group-item');
    if (li) return li;
    let c = a;
    while (c.parentElement && c.parentElement !== document.body && !c.parentElement.querySelector('#mdlHomeSteps') &&
      c.parentElement.querySelectorAll('a[data-postrequest="verwijderkandidatuur"]').length === 1) c = c.parentElement;
    return c === a ? null : c;
  };
  for (const a of document.querySelectorAll('a[data-postrequest="verwijderkandidatuur"]')) {
    const card = cardOf(a);
    if (!card) continue;
    const obj = card.querySelector('a[href*="/object/"]');
    const dot = card.querySelector('.status-dot[class*="bg-status-"]');
    const stage = dot ? ([...dot.classList].find(c => c.startsWith('bg-status-')) || '').slice(10) : '';
    const m = card.innerText.replace(/\s+/g, ' ').match(/closes at (\d{1,2}:\d{2} \d{1,2}-\d{1,2})|sluit (?:om|op) (\d{1,2}:\d{2} \d{1,2}-\d{1,2})/i);
    out.push({ hash: (obj && (obj.getAttribute('href').match(/([0-9a-f]{32})/) || [])[1]) || '', uuid: a.dataset.uuid || '',
      label: (a.getAttribute('aria-label') || '').replace(/^Remove your interest in /, '').trim(), stage, closes: m ? (m[1] || m[2]) : '',
      status: (card.querySelector('.status-text')?.innerText || '').replace(/\s+/g, ' ').trim().slice(0, 300) });
  }
  return JSON.stringify({ login, ready: document.readyState === 'complete', requests: out });
})()`

var amsterdam = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Amsterdam"); err == nil {
		return l
	}
	return time.FixedZone("CET", 3600)
}()

var closesRE = regexp.MustCompile(`^(\d{1,2}):(\d{2}) (\d{1,2})-(\d{1,2})$`)

// parseCloses reads "09:00 14-12" (Amsterdam time, no year): the year is
// the one that puts it nearest to now.
func parseCloses(s string, now time.Time) time.Time {
	m := closesRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return time.Time{}
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	now = now.In(amsterdam)
	best := time.Time{}
	for _, y := range []int{now.Year() - 1, now.Year(), now.Year() + 1} {
		t := time.Date(y, time.Month(n(4)), n(3), n(1), n(2), 0, 0, amsterdam)
		if best.IsZero() || t.Sub(now).Abs() < best.Sub(now).Abs() {
			best = t
		}
	}
	return best
}

// Requests reads the cards on /mijnwoning/, which must be open in run's
// browser.
func Requests(ctx context.Context, run func(string) (string, error), now time.Time) ([]Req, error) {
	var page struct {
		Login, Ready bool
		Requests     []Req
	}
	err := waitFor(ctx, 20*time.Second, func() (bool, error) {
		out, err := run(requestsJS)
		if err != nil {
			return false, nil
		}
		if err := json.Unmarshal([]byte(out), &page); err != nil {
			return false, err
		}
		return page.Ready || page.Login, nil
	})
	if err != nil {
		return nil, err
	}
	if page.Login {
		return nil, errors.New("mvgm: not logged in: log in to ikwilhuren.nu in apply's Chrome window first")
	}
	for i := range page.Requests {
		page.Requests[i].ClosesAt = parseCloses(page.Requests[i].Closes, now)
	}
	return page.Requests, nil
}

// --- the viewing-request form --------------------------------------------

// Steps of the form, in order; each is a tab with its own submit button.
var steps = []string{"naw", "woonwerk", "documenten", "verklaring"}

const stepJS = `(() => {
  const login = !!document.querySelector('form#frmLogin, input[name=txtWachtwoord]');
  const vis = el => el && (el.offsetParent !== null || el.getClientRects().length > 0);
  const tab = [...document.querySelectorAll('#naw, #woonwerk, #documenten, #verklaring')].find(t => vis(t));
  const errors = [...document.querySelectorAll('.invalid-feedback, .alert-danger, .text-danger, .error')]
    .filter(vis).map(e => e.innerText.replace(/\s+/g, ' ').trim()).filter(Boolean).slice(0, 8);
  const done = /bedankt|thank you|has been received|is ontvangen/i.test(document.body.innerText) && !tab;
  // MVGM sends you elsewhere with an alert when no request is possible,
  // e.g. "Het object is verhuurd onder voorbehoud, bezichtigingsaanvraag
  // momenteel niet mogelijk".
  const away = !location.pathname.startsWith('/bezichtigingsaanvraag/');
  const alert = [...document.querySelectorAll('.alert-danger, .alert-warning')].map(e => e.innerText.replace(/\s+/g, ' ').trim()).filter(Boolean)[0] || '';
  return JSON.stringify({ login, ready: document.readyState === 'complete', step: tab ? tab.id : '', errors, done: done && !away,
    refused: away && !login ? (alert || 'redirected to ' + location.href) : '' });
})()`

type formState struct {
	Login, Ready, Done bool
	Step               string
	Errors             []string
	Refused            string // the site's message when it sent us away
}

// RefusedError: MVGM does not accept a viewing request for the listing
// now (rented subject to conditions, withdrawn, ...).
type RefusedError struct{ Message string }

func (RefusedError) Permanent() bool { return true }

func (e RefusedError) Error() string { return "mvgm: viewing request not possible: " + e.Message }

func readForm(ctx context.Context, run func(string) (string, error)) (formState, error) {
	var st formState
	err := waitFor(ctx, 25*time.Second, func() (bool, error) {
		out, err := run(stepJS)
		if err != nil {
			return false, nil // navigating
		}
		if err := json.Unmarshal([]byte(out), &st); err != nil {
			return false, err
		}
		return st.Ready && (st.Login || st.Step != "" || st.Done || st.Refused != ""), nil
	})
	return st, err
}

// Submit sends the viewing-request form for object hash, which must be
// open in run's browser. MVGM prefills every step from the account (the
// user's details and uploaded documents from an earlier request), so it
// clicks "Save and next" on each step and "Send form" on the declaration,
// with only this listing ticked there (similar homes keep the site's
// choice). It stops with the site's messages when a step does not advance
// (something required is missing). dryRun stops before "Send form".
func Submit(ctx context.Context, run func(string) (string, error), hash string, dryRun bool, log func(string, ...any)) error {
	for i := 0; i < len(steps)+2; i++ {
		st, err := readForm(ctx, run)
		if err != nil {
			return fmt.Errorf("mvgm form: %w", err)
		}
		switch {
		case st.Login:
			return errors.New("mvgm: not logged in: log in to ikwilhuren.nu in apply's Chrome window first")
		case st.Refused != "":
			return RefusedError{st.Refused}
		case st.Done:
			return nil
		}
		idx := indexOf(steps, st.Step)
		if idx < 0 {
			return fmt.Errorf("mvgm form: unknown step %q (page layout changed?)", st.Step)
		}
		log("form step", "step", st.Step)
		if st.Step == "verklaring" {
			ticked, err := run(`(() => { const c = document.querySelector('#verklaring input[type=checkbox][name="obj` + hash + `"]'); if (c && !c.checked) c.click(); return String(!!c && c.checked); })()`)
			if err != nil {
				return err
			}
			// Without this listing ticked, "Send form" would request only
			// the similar homes.
			if ticked != "true" {
				return fmt.Errorf("mvgm form: this listing's checkbox (obj%s) is missing on step verklaring (page layout changed?); nothing sent", hash)
			}
			if dryRun {
				log("dry run: stopping before Send form")
				return nil
			}
		}
		clicked, err := run(`(() => { const b = document.querySelector('#` + st.Step + ` button[type=submit]'); if (!b) return 'none'; b.click(); return 'ok'; })()`)
		if err != nil {
			return err
		}
		if clicked != "ok" {
			return fmt.Errorf("mvgm form: no submit button on step %s", st.Step)
		}
		// Wait for the post and reload, then check the step advanced.
		time.Sleep(stepPause)
		next, err := readForm(ctx, run)
		if err != nil {
			return fmt.Errorf("mvgm form: %w", err)
		}
		if next.Done {
			return nil
		}
		if next.Step == st.Step {
			msg := strings.Join(next.Errors, "; ")
			if msg == "" {
				msg = "the step did not advance"
			}
			return fmt.Errorf("mvgm form: step %s needs your input: %s", st.Step, msg)
		}
		if st.Step == "verklaring" {
			return nil // sent; caller verifies on /mijnwoning/
		}
	}
	return errors.New("mvgm form: too many steps")
}

// stepPause gives the site time to post a step before it is read again.
var stepPause = 1500 * time.Millisecond

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// ErrSlotsFull: MaxOpen requests are open and none can be freed.
var ErrSlotsFull = errors.New("mvgm: 5 viewing requests are open and none has a finished draw; free one at " + ManageURL)

// ErrAlreadyRequested: the account already has an open request for it.
var ErrAlreadyRequested error = permanentError{"mvgm: you already requested a viewing of this listing"}

type permanentError struct{ msg string }

func (e permanentError) Error() string   { return e.msg }
func (e permanentError) Permanent() bool { return true }

// FullError: the listing has no viewings left; MVGM only registers
// interest. Sending the form again changes nothing.
type FullError struct{ Status string }

func (FullError) Permanent() bool { return true }

func (e FullError) Error() string {
	return "mvgm: no viewings possible for this listing; MVGM registered your interest only (" + e.Status + ")"
}

// PopularError: MVGM marks the listing as having many viewing requests
// ("This house has many viewing requests. Increase you chance by
// selecting a different property."). AutoApply skips such listings.
type PopularError struct{ Message string }

// Permanent marks outcomes that retrying does not change.
func (PopularError) Permanent() bool { return true }

func (e PopularError) Error() string { return "mvgm: skipped, too many viewing requests: " + e.Message }

const popularJS = `(() => {
  const login = !!document.querySelector('form#frmLogin, input[name=txtWachtwoord]');
  const re = /many viewing requests|veel bezichtigingsaanvragen/i;
  const hit = [...document.querySelectorAll('p, strong, span, div')].find(e => re.test(e.textContent) && ![...e.children].some(c => re.test(c.textContent)));
  return JSON.stringify({ login, ready: document.readyState === 'complete', popular: hit ? hit.textContent.replace(/\s+/g, ' ').trim().slice(0, 300) : '' });
})()`

// popular opens the listing's object page (which, unlike the form,
// registers nothing) and returns MVGM's "many viewing requests" text.
func popular(ctx context.Context, listing string, nav func(string) error, run func(string) (string, error)) (string, error) {
	u := listing
	if !strings.HasPrefix(u, "http") {
		u = "https://ikwilhuren.nu/object/" + strings.Trim(listing, "/") + "/"
	}
	if err := nav(u); err != nil {
		return "", err
	}
	var page struct {
		Login, Ready bool
		Popular      string
	}
	err := waitFor(ctx, 20*time.Second, func() (bool, error) {
		out, err := run(popularJS)
		if err != nil {
			return false, nil
		}
		if err := json.Unmarshal([]byte(out), &page); err != nil {
			return false, err
		}
		return page.Ready, nil
	})
	return page.Popular, err
}

// AutoResult reports what AutoApply did.
type AutoResult struct {
	Removed []Req // cards removed: lost draws, no viewings left, interest only
	Open    int   // open requests before sending
	Sent    bool
}

// AutoApply sends a viewing request for the listing without the user
// clicking through the form. In apply's logged-in browser (nav opens a URL,
// run evaluates JavaScript) it:
//
//  0. opens the listing page and skips it (PopularError) when MVGM says it
//     has many viewing requests;
//  1. reads /mijnwoning/ and removes cards that can no longer get a
//     viewing: requests whose draw closed more than grace ago without an
//     invitation (lost draws), listings without viewings left (interest
//     registered only), and interests where no request was sent;
//  2. refuses when MaxOpen requests are still open, or one exists for
//     this listing;
//  3. opens the viewing-request form and submits it (see Submit);
//  4. checks /mijnwoning/ shows the new request.
//
// dryRun removes nothing and stops before "Send form".
func AutoApply(ctx context.Context, listing string, dryRun bool, grace time.Duration, nav func(string) error,
	run func(string) (string, error), log func(string, ...any)) (AutoResult, error) {
	var res AutoResult
	hash := ObjectHash(listing)
	if hash == "" {
		return res, fmt.Errorf("mvgm: %q is not an MVGM listing", listing)
	}
	msg, err := popular(ctx, listing, nav, run)
	if err != nil {
		return res, err
	}
	if msg != "" {
		return res, PopularError{msg}
	}
	if err := nav(manageURLEnglish); err != nil {
		return res, err
	}
	reqs, err := Requests(ctx, run, time.Now())
	if err != nil {
		return res, err
	}
	open := 0
	// remove withdraws r on the site (not in a dry run).
	remove := func(r Req, why string) error {
		if r.Hash == "" {
			log("card has no listing link; leaving it", "request", r.Label, "reason", why)
			return nil
		}
		if dryRun {
			log("dry run: would remove", "request", r.Label, "reason", why)
			return nil
		}
		log("removing", "request", r.Label, "reason", why)
		if err := Withdraw(ctx, "/object/"+r.Hash+"/", true, run, func(string) bool { return true }); err != nil {
			return fmt.Errorf("remove %s: %w", r.Label, err)
		}
		res.Removed = append(res.Removed, r)
		return nil
	}
	for _, r := range reqs {
		if r.Unknown() {
			log("card has no status (page layout changed?); leaving it", "request", r.Label, "status", r.Status)
			continue
		}
		if r.Hash == hash {
			switch {
			case r.Open():
				return res, ErrAlreadyRequested
			case r.Full():
				if err := remove(r, "no viewings left"); err != nil {
					return res, err
				}
				return res, FullError{r.Status}
			}
			continue // interest only: sending turns it into a request
		}
		var why string
		switch {
		case r.Lost(time.Now(), grace):
			why = "draw closed " + r.Closes + " without an invitation"
		case r.Full():
			why = "no viewings left"
		case r.Stage == StageInterest:
			why = "interest only, no request sent"
		}
		if why != "" {
			if err := remove(r, why); err != nil {
				return res, err
			}
			continue
		}
		if r.Open() {
			open++
		}
	}
	res.Open = open
	if open >= MaxOpen {
		return res, ErrSlotsFull
	}
	if err := nav(ContactURL("/object/x-" + hash + "/")); err != nil {
		return res, err
	}
	if err := Submit(ctx, run, hash, dryRun, log); err != nil {
		return res, err
	}
	if dryRun {
		return res, nil
	}
	if err := nav(manageURLEnglish); err != nil {
		return res, err
	}
	reqs, err = Requests(ctx, run, time.Now())
	if err != nil {
		return res, err
	}
	for _, r := range reqs {
		if r.Hash == hash && r.Open() {
			res.Sent = true
			return res, nil
		}
		if r.Hash == hash && r.Full() {
			if err := remove(r, "no viewings left"); err != nil {
				return res, err
			}
			return res, FullError{r.Status}
		}
	}
	return res, errors.New("mvgm: sent the form, but the request does not show at " + ManageURL + "; check it there")
}
