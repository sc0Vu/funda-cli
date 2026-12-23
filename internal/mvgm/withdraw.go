package mvgm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// ManageURL lists the account's interests and viewing requests, each with
// a remove (trash) link.
const ManageURL = "https://ikwilhuren.nu/mijnwoning/"

var objectIDRE = regexp.MustCompile(`([0-9a-f]{32})/?$`)

// ObjectHash returns the 32-hex object hash at the end of an MVGM listing
// URL or ID, or "".
func ObjectHash(urlOrID string) string {
	if m := objectIDRE.FindStringSubmatch(urlOrID); m != nil {
		return m[1]
	}
	return ""
}

// Request is one interest or viewing request on the manage page.
type Request struct {
	Found  bool   `json:"found"`
	Label  string `json:"label"`
	UUID   string `json:"uuid"`
	InDraw bool   `json:"inDraw"`
	Login  bool   `json:"login"`
	Ready  bool   `json:"ready"`
}

// findJS locates the request whose card links to /object/<hash>/ or
// /object/<slug>-<hash>/. The card
// is the closest ancestor of the trash link holding that object link.
// inDraw is set while "Drawing viewing requests closes at" (or the Dutch
// "Loting") shows on the card.
func findJS(hash string) string {
	return `(() => {
  const login = !!document.querySelector('form#frmLogin, input[name=txtWachtwoord]');
  const ready = document.readyState === 'complete';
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
    // Walking up until the object link appears would reach the list and
    // match another listing's trash link: stay inside the card. The link
    // is /object/<hash>/ or /object/<slug>-<hash>/.
    const card = cardOf(a);
    if (!card) continue;
    if (![...card.querySelectorAll('a[href*="/object/"]')].some(o => o.getAttribute('href').includes('` + hash + `'))) continue;
    const text = card.innerText.replace(/\s+/g, ' ');
    return JSON.stringify({ found: true, label: (a.getAttribute('aria-label') || '').trim(), uuid: a.dataset.uuid || '',
      inDraw: /drawing viewing requests closes|loting .*sluit|sluit .*loting/i.test(text), login, ready });
  }
  return JSON.stringify({ found: false, login, ready });
})()`
}

// Withdraw removes the user's interest or viewing request for the MVGM
// listing (URL or ID) on the manage page, which must be open in the
// logged-in browser that run evaluates JavaScript in. confirm gets the
// site's own description ("Remove your interest in ...") before the
// irreversible click and aborts on false. A request still in a draw is
// refused unless force is set.
//
// It clicks the request's trash link, then Yes in the site's confirm
// dialog, and waits until the request is gone from the page.
func Withdraw(ctx context.Context, listing string, force bool, run func(js string) (string, error), confirm func(desc string) bool) error {
	hash := ObjectHash(listing)
	if hash == "" {
		return fmt.Errorf("mvgm: %q is not an MVGM listing", listing)
	}
	var r Request
	if err := waitFor(ctx, 20*time.Second, func() (bool, error) {
		out, err := run(findJS(hash))
		if err != nil {
			return false, nil // page still loading
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			return false, err
		}
		return r.Found || r.Login || r.Ready, nil
	}); err != nil {
		return err
	}
	switch {
	case r.Login:
		return errors.New("mvgm: not logged in: log in to ikwilhuren.nu in the Chrome window, then run the command again")
	case !r.Found:
		return errors.New("mvgm: no interest or viewing request for this listing at " + ManageURL)
	case r.UUID == "":
		return errors.New("mvgm: the request's remove link has no id (page layout changed?)")
	case r.InDraw && !force:
		return fmt.Errorf("mvgm: %q is still in a viewing draw; keep it, or use --force", r.Label)
	}
	if !confirm(r.Label) {
		return errAborted
	}
	uuid := strconv.Quote(r.UUID)
	if _, err := run(`(() => { const a = document.querySelector('a[data-postrequest="verwijderkandidatuur"][data-uuid=` + uuid + `]'); if (a) a.click(); return String(!!a); })()`); err != nil {
		return fmt.Errorf("mvgm: click remove: %w", err)
	}
	dialog := `#dataConfirmModal.show input[name=uuid][value=` + uuid + `]`
	if err := waitFor(ctx, 10*time.Second, func() (bool, error) {
		out, err := run(`String(!!document.querySelector('` + dialog + `'))`)
		return err == nil && out == "true", nil
	}); err != nil {
		return errors.New("mvgm: the confirm dialog did not open (page layout changed?)")
	}
	if _, err := run(`(() => { const f = document.querySelector('` + dialog + `').form; f.querySelector('button[type=submit]').click(); return 'ok'; })()`); err != nil {
		return fmt.Errorf("mvgm: click Yes: %w", err)
	}
	// The form posts and the page reloads; the request must be gone.
	return waitFor(ctx, 20*time.Second, func() (bool, error) {
		out, err := run(findJS(hash))
		if err != nil {
			return false, nil // navigating
		}
		var after Request
		if json.Unmarshal([]byte(out), &after) != nil {
			return false, nil
		}
		return after.Ready && !after.Found && !after.Login, nil
	})
}

// errAborted is returned when the user declines the confirmation.
var errAborted = errors.New("not removed")

// waitFor polls ok every 300ms until it reports true, fails, the timeout
// passes or ctx ends.
func waitFor(ctx context.Context, timeout time.Duration, ok func() (bool, error)) error {
	deadline := time.Now().Add(timeout)
	for {
		done, err := ok()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("mvgm: timed out waiting for the page")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
