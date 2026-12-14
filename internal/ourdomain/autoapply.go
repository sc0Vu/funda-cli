package ourdomain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

// Automatic applications for flats listed on Presendoo (OurDomain
// Bullewijk). A Presendoo signup is "Schrijf je in met jouw favorieten!":
// the units in the browser's favourites (localStorage
// presendoo.favourites.<project>) plus a dialog with email, first and last
// name, phone, "Ben je ingeschreven bij een gemeente in Nederland?" and two
// consent switches: the privacy statement, which includes consent to a
// credit check by EDR, and the terms. There is no CAPTCHA.

// permanentError is an outcome retrying does not change (Permanent()).
type permanentError struct{ msg string }

func (e permanentError) Error() string   { return e.msg }
func (e permanentError) Permanent() bool { return true }

var unitRE = regexp.MustCompile(`^https://[a-z0-9-]+\.presendoo\.app/units/([0-9a-f-]{36})`)

// residenceOption maps model.Applicant.Residence to the dialog's option.
var residenceOption = map[string]int{"nl": 0, "eu": 1, "non_eu": 2}

// presendooStepPause gives the page time between clicks; tests set it to 0.
var presendooStepPause = 1500 * time.Millisecond

// AutoApply signs up for the Presendoo flat at listing (its unit URL) with
// only that flat as favourite. Other OurDomain listings are not supported.
// It needs who's names, email, residence, and who.Consent (the consent
// switches include an EDR credit check). It refuses flats the dialog shows
// as rented. dryRun fills the dialog but does not press Verzend.
func (Source) AutoApply(ctx context.Context, who model.Applicant, listing string, dryRun bool, _ time.Duration,
	nav func(string) error, run func(string) (string, error), log func(string, ...any)) ([]string, bool, error) {
	m := unitRE.FindStringSubmatch(listing)
	if m == nil {
		return nil, false, permanentError{"ourdomain: automatic applications work for Presendoo flats only (OurDomain Bullewijk)"}
	}
	unit := m[1]
	switch {
	case who.FirstName == "" || who.LastName == "" || !strings.Contains(who.Email, "@"):
		return nil, false, permanentError{"ourdomain: the apply section needs a first and last name and an email"}
	case residenceOption[who.Residence] == 0 && who.Residence != "nl":
		return nil, false, permanentError{"ourdomain: set apply.residence (nl, eu or non_eu) to answer Presendoo's municipality question"}
	case !who.Consent:
		return nil, false, permanentError{"ourdomain: Presendoo's consent includes an EDR credit check; set apply.auto_consent: true to let funda agree for you"}
	}
	if err := nav(listing); err != nil {
		return nil, false, err
	}
	// Make this flat the only favourite, so the signup is for it alone.
	if _, err := waitJS(ctx, run, `(() => { const k = Object.keys(localStorage).find(k => k.startsWith('presendoo.locale.')); if (!k) return ''; localStorage.setItem('presendoo.favourites.' + k.slice(17), JSON.stringify([`+strconv.Quote(unit)+`])); return 'ok'; })()`); err != nil {
		return nil, false, fmt.Errorf("presendoo: page did not load: %w", err)
	}
	if err := nav(listing); err != nil {
		return nil, false, err
	}
	if _, err := waitJS(ctx, run, `(() => { const b = [...document.querySelectorAll('button, a')].find(b => b.innerText.includes('Schrijf je in met jouw favorieten')); if (!b) return ''; b.click(); return 'ok'; })()`); err != nil {
		return nil, false, errors.New("presendoo: no signup button (page layout changed?)")
	}
	out, err := waitJS(ctx, run, dialogJS)
	if err != nil {
		return nil, false, errors.New("presendoo: the signup dialog did not open")
	}
	var d struct {
		Rented bool   `json:"rented"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		return nil, false, err
	}
	if d.Rented {
		return nil, false, permanentError{"ourdomain: the flat is rented (" + d.Text + ")"}
	}
	vals, _ := json.Marshal(map[string]any{"email": who.Email, "first_name": who.FirstName, "last_name": who.LastName, "phone": who.Phone})
	if res, err := run(`(() => { const v = ` + string(vals) + `; const d = document.querySelector('[role=dialog]');
  const set = (el, x) => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, x); el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); };
  for (const id of ['email', 'first_name', 'last_name', 'phone']) { const el = d.querySelector('#' + id); if (!el) return 'missing ' + id; if (v[id]) set(el, v[id]); }
  const sel = d.querySelector('.p-select'); if (!sel) return 'missing select'; sel.click(); return 'ok'; })()`); err != nil || res != "ok" {
		return nil, false, fmt.Errorf("presendoo: fill: %s %v", res, err)
	}
	time.Sleep(presendooStepPause)
	if res, err := run(`(() => { const o = [...document.querySelectorAll('[role=option]')][` + strconv.Itoa(residenceOption[who.Residence]) + `]; if (!o) return 'no option'; o.click(); return 'ok'; })()`); err != nil || res != "ok" {
		return nil, false, fmt.Errorf("presendoo: residence: %s %v", res, err)
	}
	time.Sleep(presendooStepPause)
	if res, err := run(`(() => { const d = document.querySelector('[role=dialog]'); const s = [...d.querySelectorAll('input.p-toggleswitch-input')]; if (s.length !== 2) return 'found ' + s.length + ' consent switches'; for (const c of s) if (!c.checked) c.click(); return s.every(c => c.checked) ? 'ok' : 'not ticked'; })()`); err != nil || res != "ok" {
		return nil, false, fmt.Errorf("presendoo: consent: %s %v", res, err)
	}
	log("presendoo dialog filled", "unit", unit)
	if dryRun {
		log("dry run: stopping before Verzend")
		return nil, false, nil
	}
	if res, err := run(`(() => { const b = [...document.querySelectorAll('[role=dialog] button')].find(b => b.innerText.trim() === 'Verzend'); if (!b) return 'none'; b.click(); return 'ok'; })()`); err != nil || res != "ok" {
		return nil, false, fmt.Errorf("presendoo: no Verzend button: %s %v", res, err)
	}
	// Sent when the dialog closes without validation errors.
	out, err = waitJS(ctx, run, `(() => { const d = document.querySelector('[role=dialog] #email'); const errs = [...document.querySelectorAll('[role=dialog] .p-error, [role=dialog] .p-message-error, [role=dialog] small.p-invalid, [role=dialog] .text-red-500')].map(e => e.innerText.trim()).filter(Boolean);
  if (errs.length) return JSON.stringify({ done: false, errors: errs }); if (d) return ''; return JSON.stringify({ done: true, toast: [...document.querySelectorAll('.p-toast-message')].map(t => t.innerText.replace(/\s+/g, ' ').trim()).join(' ') }); })()`)
	if err != nil {
		return nil, false, errors.New("presendoo: pressed Verzend, but the dialog stayed open; check the page")
	}
	var r struct {
		Done   bool
		Errors []string
		Toast  string
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return nil, false, err
	}
	if !r.Done {
		return nil, false, fmt.Errorf("presendoo: the form needs your input: %s", strings.Join(r.Errors, "; "))
	}
	log("presendoo signup sent", "unit", unit, "message", r.Toast)
	return nil, true, nil
}

const dialogJS = `(() => { const d = document.querySelector('[role=dialog]'); if (!d || !d.querySelector('#email')) return '';
  const t = d.innerText.replace(/\s+/g, ' ');
  return JSON.stringify({ rented: /verhuurd/i.test(t), text: t.slice(0, 200) }); })()`

// waitJS polls js until it returns a non-empty string (20 s).
func waitJS(ctx context.Context, run func(string) (string, error), js string) (string, error) {
	deadline := time.Now().Add(20 * time.Second)
	for {
		out, err := run(js)
		if err == nil && out != "" {
			return out, nil
		}
		if time.Now().After(deadline) {
			return "", errors.New("timed out")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
