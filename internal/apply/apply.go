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
	Name    string `json:"name"`
	Email   string `json:"email"`
	Phone   string `json:"phone,omitempty"`
	Message string `json:"message"`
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

// FillScript returns JavaScript that fills empty form fields. Profile
// values go first: the first textarea gets the message, inputs are matched
// by type, name, id, autocomplete and placeholder. Then fields saved for the
// page's host (saved: host, then field name or id, then value) are restored,
// including selects and radio buttons. It watches the page so a form that
// opens later is filled too, fills each field at most once, and never
// submits or clicks anything.
//
// When the user changes a field by hand, the script reports it through
// Binding (see ParseField); checkboxes, passwords, hidden, file and payment
// fields and textareas are never reported or restored.
func FillScript(p Profile, message string, saved map[string]map[string]string) (string, error) {
	first, last, _ := strings.Cut(strings.TrimSpace(p.Name), " ")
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
	return strings.NewReplacer("__VALUES__", string(values), "__SAVED__", string(savedJSON), "__BINDING__", Binding).Replace(fillScript), nil
}

const fillScript = `(() => {
  const v = __VALUES__;
  const saved = (__SAVED__)[location.hostname] || {};
  const done = new WeakSet();
  const proto = el => el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype
    : el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  const fire = el => {
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  };
  const set = (el, val) => {
    if (!val || done.has(el) || el.value || el.disabled || el.readOnly) return;
    done.add(el);
    Object.getOwnPropertyDescriptor(proto(el), 'value').set.call(el, val);
    fire(el);
  };
  const key = el => [el.name, el.id, el.getAttribute('autocomplete'), el.placeholder].join(' ').toLowerCase();
  const fieldKey = el => el.name || el.id || '';
  const remembered = el => {
    if (el instanceof HTMLTextAreaElement) return false;
    const t = (el.type || '').toLowerCase();
    if (['password', 'hidden', 'file', 'checkbox', 'submit', 'button', 'reset', 'image'].includes(t)) return false;
    return !/^cc-/.test(el.getAttribute('autocomplete') || '');
  };
  const fillProfile = () => {
    for (const el of document.querySelectorAll('form textarea')) set(el, v.message);
    for (const el of document.querySelectorAll('form input')) {
      const k = key(el), t = (el.type || 'text').toLowerCase();
      if (t === 'email' || k.includes('email')) set(el, v.email);
      else if (t === 'tel' || /phone|telefoon|tel-national/.test(k)) set(el, v.phone);
      else if (t !== 'text') continue;
      else if (/first|voornaam|given/.test(k)) set(el, v.first);
      else if (/last|achternaam|family|surname/.test(k)) set(el, v.last);
      else if (/(^|[^a-z])(name|naam)([^a-z]|$)/.test(k)) set(el, v.name);
    }
  };
  const fillSaved = () => {
    for (const el of document.querySelectorAll('form input, form select')) {
      const k = fieldKey(el);
      if (!k || !(k in saved) || done.has(el) || el.disabled || !remembered(el)) continue;
      const val = saved[k];
      if (el.type === 'radio') {
        const group = el.form.querySelectorAll('input[type=radio]');
        if (el.value !== val || [...group].some(r => fieldKey(r) === k && r.checked)) continue;
        done.add(el);
        el.checked = true;
        fire(el);
      } else if (el instanceof HTMLSelectElement) {
        if (el.selectedIndex > 0 || ![...el.options].some(o => o.value === val)) continue;
        done.add(el);
        Object.getOwnPropertyDescriptor(proto(el), 'value').set.call(el, val);
        fire(el);
      } else {
        set(el, val);
      }
    }
  };
  const fill = () => { fillProfile(); fillSaved(); };
  document.addEventListener('change', e => {
    const el = e.target;
    if (!e.isTrusted || typeof __BINDING__ !== 'function') return;
    if (!(el instanceof HTMLInputElement || el instanceof HTMLSelectElement) || !el.form || !remembered(el)) return;
    if (el.type === 'radio' && !el.checked) return;
    const k = fieldKey(el);
    if (k) __BINDING__(JSON.stringify({ host: location.hostname, field: k, value: el.value }));
  }, true);
  const start = () => {
    fill();
    new MutationObserver(fill).observe(document.documentElement, { childList: true, subtree: true });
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
	var f Field
	if err := json.Unmarshal([]byte(payload), &f); err != nil {
		return Field{}, fmt.Errorf("field payload: %w", err)
	}
	f.Host = strings.ToLower(strings.TrimSpace(f.Host))
	if f.Host == "" || len(f.Host) > 253 || f.Field == "" || len(f.Field) > maxFieldName || len(f.Value) > maxFieldValue {
		return Field{}, fmt.Errorf("field payload out of bounds")
	}
	return f, nil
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
