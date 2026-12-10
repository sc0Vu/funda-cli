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

// FillScript returns JavaScript that fills empty contact-form fields with
// the profile and message: the first textarea gets the message, inputs are
// matched by type, name, id, autocomplete and placeholder. It watches the
// page so a form that opens later (after clicking "contact") is filled too,
// fills each field at most once, and never submits anything.
func FillScript(p Profile, message string) (string, error) {
	first, last, _ := strings.Cut(strings.TrimSpace(p.Name), " ")
	values, err := json.Marshal(map[string]string{
		"name": p.Name, "first": first, "last": strings.TrimSpace(last),
		"email": p.Email, "phone": p.Phone, "message": message,
	})
	if err != nil {
		return "", err
	}
	return strings.Replace(fillScript, "__VALUES__", string(values), 1), nil
}

const fillScript = `(() => {
  const v = __VALUES__;
  const done = new WeakSet();
  const set = (el, val) => {
    if (!val || done.has(el) || el.value || el.disabled || el.readOnly) return;
    done.add(el);
    const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(el, val);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  };
  const key = el => [el.name, el.id, el.getAttribute('autocomplete'), el.placeholder].join(' ').toLowerCase();
  const fill = () => {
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
  const start = () => {
    fill();
    new MutationObserver(fill).observe(document.documentElement, { childList: true, subtree: true });
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();`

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
