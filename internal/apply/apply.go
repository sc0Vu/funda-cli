// Package apply prepares rental applications that the user sends
// themselves: it renders the message from a template, builds the script that
// prefills a listing's contact form, and picks the browser profile folder
// that keeps the user's login cookies between runs.
//
// Nothing here submits a form. The user reviews the filled form in a visible
// browser, completes any check the site shows, and clicks send.
package apply

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/sc0vu/funda-cli/internal/model"
)

// Profile is the applicant's details, set in the monitor config's "apply"
// section. Message is a template; see Render for its placeholders.
type Profile struct {
	Name string `json:"name"`
	// FirstName and LastName are for forms with separate name fields.
	// Without them Name is split at its first space ("Yu Chieh Hsieh"
	// gives "Yu" and "Chieh Hsieh"), which is wrong for some names.
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Email     string `json:"email"`
	Phone     string `json:"phone,omitempty"`
	Message   string `json:"message"`
	// Residence and AutoConsent are only used by automatic applications
	// (model.Applicant). Residence: "nl", "eu" or "non_eu".
	Residence   string `json:"residence,omitempty"`
	AutoConsent bool   `json:"auto_consent,omitempty"`
}

// Applicant returns what automatic applications may send. The name is
// split like FillScript does when first_name/last_name are not set.
func (p Profile) Applicant() model.Applicant {
	first, last, _ := strings.Cut(strings.TrimSpace(p.Name), " ")
	if f := strings.TrimSpace(p.FirstName); f != "" {
		first = f
	}
	if l := strings.TrimSpace(p.LastName); l != "" {
		last = l
	}
	return model.Applicant{FirstName: first, LastName: strings.TrimSpace(last), Email: strings.TrimSpace(p.Email),
		Phone: strings.TrimSpace(p.Phone), Residence: p.Residence, Consent: p.AutoConsent}
}

// Validate reports a missing or malformed field.
func (p Profile) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("apply: name is required")
	}
	if e := strings.TrimSpace(p.Email); e == "" || !strings.Contains(e, "@") {
		return fmt.Errorf("apply: a valid email is required")
	}
	if strings.TrimSpace(p.Message) == "" {
		return fmt.Errorf("apply: message is required")
	}
	switch p.Residence {
	case "", "nl", "eu", "non_eu":
	default:
		return fmt.Errorf("apply: residence must be nl, eu or non_eu")
	}
	return nil
}

// Render fills the message template for listing l. Placeholders: {name},
// {email}, {phone}, {address}, {postcode}, {city}, {price}, {url}.
func (p Profile) Render(l model.Listing) string {
	price := ""
	if l.Price > 0 {
		price = strconv.FormatFloat(l.Price, 'f', 0, 64)
	}
	return strings.NewReplacer(
		"{name}", p.Name,
		"{email}", p.Email,
		"{phone}", p.Phone,
		"{address}", l.Address,
		"{postcode}", model.FormatPostcode(l.PostalCode),
		"{city}", l.City,
		"{price}", price,
		"{url}", l.URL,
	).Replace(p.Message)
}

// World is the isolated JavaScript world the fill script runs in, and
// Binding the function it calls there to report a field the user changed.
// Page scripts see neither, nor the saved values.
const (
	World   = "funda-cli"
	Binding = "__fundaCliField"
)

// Field matching rules of the fill script, as case-insensitive JavaScript
// regular expressions (also valid Go RE2, so tests can check them). Name
// rules are tried in this order on each of a field's name, id, autocomplete,
// placeholder and label: combined first, so "Voor- en achternaam" gets the
// full name rather than the last name. A bare "Naam" or "Name" (namePattern)
// gets the full name, or the first name when its form also has a last-name
// field (Presendoo labels first_name "Naam" next to "Achternaam").
const (
	// captchaPattern marks captcha response fields, never filled.
	captchaPattern = `captcha|recaptcha|hcaptcha|g-recaptcha|cf-turnstile`
	// fullNamePattern marks fields for the whole name.
	fullNamePattern  = `voor-?\s*en\s*achter|volledige\s*naam|full\s*-?name|first\s*(and|&)\s*last`
	firstNamePattern = `first|voornaam|given`
	lastNamePattern  = `last|achternaam|family|surname`
	// namePartPattern marks name parts the profile has no value for
	// (tussenvoegsel, initials); they are left alone, not given a name.
	namePartPattern = `tussenvoegsel|prefix|voorletter|initials|middle`
	// namePattern is the fallback for any other field about a name.
	namePattern = `(^|[^a-z])(name|naam)([^a-z]|$)`
)

// fillWindowMS is how long the script keeps watching the page for forms that
// appear or fields that a framework empties, in milliseconds.
const fillWindowMS = 60000

// FillScript returns JavaScript that fills empty form fields. Only visible,
// enabled, writable fields are filled, never captcha response fields.
// Profile values go first: the first such textarea gets the message, inputs
// are matched by type, name, id, autocomplete, placeholder and label. Then
// fields saved for the page's host (saved: host, then field name or id, then
// value) are restored, including selects and radio buttons. For a minute it
// watches the page so a form that opens later is filled too and a field the
// page empties is filled again (unless the user edited it). It never
// overwrites a value, submits or clicks anything.
//
// When the user changes a field by hand, the script reports it through
// Binding (see ParseField); checkboxes, passwords, hidden, file and payment
// fields and textareas are never reported or restored.
func FillScript(p Profile, message string, saved map[string]map[string]string) (string, error) {
	first, last, _ := strings.Cut(strings.TrimSpace(p.Name), " ")
	if f := strings.TrimSpace(p.FirstName); f != "" {
		first = f
	}
	if l := strings.TrimSpace(p.LastName); l != "" {
		last = l
	}
	values, err := json.Marshal(map[string]string{
		"name": p.Name, "first": first, "last": strings.TrimSpace(last),
		"email": p.Email, "phone": p.Phone, "message": message,
	})
	if err != nil {
		return "", err
	}
	if saved == nil {
		saved = map[string]map[string]string{}
	}
	savedJSON, err := json.Marshal(saved)
	if err != nil {
		return "", err
	}
	rules, err := json.Marshal(map[string]string{
		"captcha": captchaPattern, "full": fullNamePattern, "first": firstNamePattern,
		"last": lastNamePattern, "name": namePattern, "part": namePartPattern,
	})
	if err != nil {
		return "", err
	}
	return strings.NewReplacer("__VALUES__", string(values), "__SAVED__", string(savedJSON), "__RULES__", string(rules),
		"__BINDING__", Binding, "__WINDOW_MS__", strconv.Itoa(fillWindowMS)).Replace(fillScript), nil
}

const fillScript = `(() => {
  const v = __VALUES__;
  const saved = (__SAVED__)[location.hostname] || {};
  const rules = Object.fromEntries(Object.entries(__RULES__).map(([k, p]) => [k, new RegExp(p, 'i')]));
  const report = msg => { if (typeof __BINDING__ === 'function') __BINDING__(JSON.stringify(msg)); };
  // Fields the user typed in or cleared: never touched again.
  const userEdited = new WeakSet();
  document.addEventListener('input', e => { if (e.isTrusted && e.target) userEdited.add(e.target); }, true);
  const proto = el => el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype
    : el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  const fire = el => {
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  };
  const usable = el => !el.disabled && !el.readOnly && !userEdited.has(el);
  // Captcha widgets keep their response in hidden textareas and inputs.
  const captcha = el => rules.captcha.test([el.name, el.id, el.className].join(' '));
  const ariaHidden = el => !!el.closest('[aria-hidden="true"]');
  const visible = el => el.offsetParent !== null || el.getClientRects().length > 0;
  // Text fields must be visible. Sites often hide native radios and
  // selects behind styled ones, so those only skip captcha fields.
  const eligible = el => {
    if (captcha(el)) return false;
    if (el.type === 'radio' || el instanceof HTMLSelectElement) return true;
    return visible(el) && !ariaHidden(el);
  };
  // Fills el when it is empty. Frameworks such as Vue can reset a field
  // to their own empty state after it was filled, so an emptied field that
  // the user did not edit is filled again on the next pass.
  const set = (el, val) => {
    if (!val || el.value || !usable(el)) return;
    Object.getOwnPropertyDescriptor(proto(el), 'value').set.call(el, val);
    fire(el);
  };
  const label = el => [...(el.labels || [])].map(l => l.textContent).join(' ') + ' ' + (el.getAttribute('aria-label') || '');
  const key = el => [el.name, el.id, el.getAttribute('autocomplete'), el.placeholder, label(el)].join(' ').toLowerCase();
  const fieldKey = el => el.name || el.id || '';
  const skipType = t => ['password', 'hidden', 'file', 'checkbox', 'submit', 'button', 'reset', 'image', 'search'].includes(t);
  const remembered = el => {
    if (el instanceof HTMLTextAreaElement) return false;
    if (skipType((el.type || '').toLowerCase())) return false;
    return !/^cc-/.test(el.getAttribute('autocomplete') || '');
  };
  const fields = () => [...document.querySelectorAll('input, textarea, select')]
    .filter(el => el.getAttribute('role') !== 'combobox' && !skipType((el.type || '').toLowerCase()));
  // The one textarea that gets the message: the first eligible one, picked
  // again only if it leaves the page.
  let messageField = null;
  const parts = el => [el.name, el.id, el.getAttribute('autocomplete'), el.placeholder, label(el)]
    .map(s => (s || '').replace(/\s+/g, ' ').trim()).filter(Boolean);
  const nameKind = el => {
    const ps = parts(el);
    if (ps.some(p => rules.part.test(p))) return '';
    if (ps.some(p => rules.full.test(p))) return 'name';
    if (ps.some(p => rules.first.test(p))) return 'first';
    if (ps.some(p => rules.last.test(p))) return 'last';
    if (ps.some(p => rules.name.test(p))) return hasLastField(el) ? 'first' : 'name';
    return '';
  };
  // Each profile value goes into one field per form, the first eligible
  // one: a form that also asks for a co-tenant's name, phone or email
  // (shown later) keeps those fields empty.
  const assigned = new Map();
  const claim = (el, kind) => {
    const scope = el.form || document;
    if (!assigned.has(scope)) assigned.set(scope, new Map());
    const m = assigned.get(scope), cur = m.get(kind);
    if (cur && cur !== el && cur.isConnected && eligible(cur)) return false;
    m.set(kind, el);
    return true;
  };
  // hasLastField reports whether el's form (or the page, for fields outside
  // a form) has another field for the last name.
  const hasLastField = el => {
    const scope = el.form || document;
    return [...scope.querySelectorAll('input')].some(o => o !== el &&
      parts(o).some(p => rules.last.test(p) && !rules.full.test(p) && !rules.part.test(p)));
  };
  const fillProfile = () => {
    if (messageField && !messageField.isConnected) messageField = null;
    for (const el of fields()) {
      if (!eligible(el)) continue;
      if (el instanceof HTMLTextAreaElement) {
        if (!messageField && usable(el)) messageField = el;
        if (el === messageField) set(el, v.message);
        continue;
      }
      if (el instanceof HTMLSelectElement) continue;
      const k = key(el), t = (el.type || 'text').toLowerCase();
      let kind = '';
      if (t === 'email' || /e-?mail/.test(k)) kind = 'email';
      else if (t === 'tel' || /phone|telefoon|tel-national|mobiel|mobile/.test(k)) kind = 'phone';
      else if (t !== 'text') continue;
      else kind = nameKind(el);
      if (kind && claim(el, kind)) set(el, v[kind]);
    }
  };
  const fillSaved = () => {
    for (const el of fields()) {
      const k = fieldKey(el);
      if (!k || !(k in saved) || !usable(el) || !remembered(el) || !eligible(el)) continue;
      const val = saved[k];
      if (el.type === 'radio') {
        const group = document.querySelectorAll('input[type=radio]');
        if (el.value !== val || [...group].some(r => fieldKey(r) === k && (r.checked || userEdited.has(r)))) continue;
        el.checked = true;
        fire(el);
      } else if (el instanceof HTMLSelectElement) {
        if (el.selectedIndex > 0 || ![...el.options].some(o => o.value === val)) continue;
        Object.getOwnPropertyDescriptor(proto(el), 'value').set.call(el, val);
        fire(el);
      } else {
        set(el, val);
      }
    }
  };
  // Reports the page's fields (names and labels, never values) for
  // "funda --log-level debug apply", whenever the set of fields changes.
  let lastReport = '';
  const describe = () => {
    // Visible fields only: tracking pixels add dozens of hidden inputs.
    // Wizard steps that are hidden tabs are reported when they show.
    const summary = fields().filter(eligible).map(el => [el.tagName.toLowerCase(), el.type || '', el.name || '-', el.id || '-',
      label(el).replace(/\s+/g, ' ').trim().slice(0, 60) || el.placeholder || '-', el.form ? 'form' : 'no-form'].join('|')).join('\n').slice(0, 16000);
    if (summary !== lastReport) { lastReport = summary; report({ kind: 'form', host: location.hostname, fields: summary }); }
  };
  const fill = () => { fillProfile(); fillSaved(); };
  document.addEventListener('change', e => {
    const el = e.target;
    if (!e.isTrusted) return;
    if (!(el instanceof HTMLInputElement || el instanceof HTMLSelectElement) || !remembered(el)) return;
    if (el.type === 'radio') { if (!el.checked) return; userEdited.add(el); }
    const k = fieldKey(el);
    if (k && el.value) report({ kind: 'field', host: location.hostname, field: k, value: el.value });
  }, true);
  const start = () => {
    fill();
    describe();
    // Watch for forms that open later or are shown by a class or style
    // change, but only for a bounded time.
    const observer = new MutationObserver(() => { fill(); describe(); });
    observer.observe(document.documentElement, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'style', 'hidden'] });
    // Value resets do not change the DOM tree, so also re-check meanwhile.
    const timer = setInterval(() => { fill(); describe(); }, 500);
    setTimeout(() => { observer.disconnect(); clearInterval(timer); }, __WINDOW_MS__);
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();`

// Field is one form value the user entered by hand.
type Field struct {
	Host  string `json:"host"`
	Field string `json:"field"`
	Value string `json:"value"`
}

// Limits for a reported field; longer ones are dropped.
const (
	maxFieldName  = 100
	maxFieldValue = 500
	maxFields     = 200
)

// ParseField decodes a payload the fill script sent through Binding. The
// page can call the binding too, so the payload is checked like any input.
func ParseField(payload string) (Field, error) {
	var f struct {
		Field
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(payload), &f); err != nil {
		return Field{}, fmt.Errorf("field payload: %w", err)
	}
	if f.Kind != "field" {
		return Field{}, fmt.Errorf("not a field payload")
	}
	f.Host = strings.ToLower(strings.TrimSpace(f.Host))
	if f.Host == "" || len(f.Host) > 253 || f.Field.Field == "" || len(f.Field.Field) > maxFieldName || len(f.Value) > maxFieldValue {
		return Field{}, fmt.Errorf("field payload out of bounds")
	}
	return f.Field, nil
}

// ParseFormReport decodes the fill script's description of a page's form
// fields: one line per field, "tag|type|name|id|label|form or no-form".
// It holds no values. ok is false for any other payload.
func ParseFormReport(payload string) (host, fields string, ok bool) {
	var r struct {
		Kind   string `json:"kind"`
		Host   string `json:"host"`
		Fields string `json:"fields"`
	}
	if json.Unmarshal([]byte(payload), &r) != nil || r.Kind != "form" || len(r.Host) > 253 || len(r.Fields) > 20000 {
		return "", "", false
	}
	return r.Host, r.Fields, true
}

// Fields collects the values the user entered during one apply session,
// keeping the last value per host and field. It is safe for concurrent use.
type Fields struct {
	mu     sync.Mutex
	byHost map[string]map[string]string
	n      int
}

// Add records f, ignoring it once maxFields distinct fields are held.
func (c *Fields) Add(f Field) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byHost == nil {
		c.byHost = map[string]map[string]string{}
	}
	if c.byHost[f.Host] == nil {
		c.byHost[f.Host] = map[string]string{}
	}
	if _, ok := c.byHost[f.Host][f.Field]; !ok {
		if c.n >= maxFields {
			return
		}
		c.n++
	}
	c.byHost[f.Host][f.Field] = f.Value
}

// ByHost returns a copy of the collected values: host, then field, then value.
func (c *Fields) ByHost() map[string]map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]map[string]string, len(c.byHost))
	for h, fields := range c.byHost {
		out[h] = make(map[string]string, len(fields))
		for k, v := range fields {
			out[h][k] = v
		}
	}
	return out
}

// ProfileDir returns the browser profile folder that keeps the login
// cookies: $FUNDA_BROWSER_PROFILE if set, otherwise
// <user config dir>/funda-cli/browser-profile. It creates the folder with
// mode 0700.
func ProfileDir() (string, error) {
	dir := os.Getenv("FUNDA_BROWSER_PROFILE")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("browser profile folder: %w (set FUNDA_BROWSER_PROFILE)", err)
		}
		dir = filepath.Join(base, "funda-cli", "browser-profile")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}
