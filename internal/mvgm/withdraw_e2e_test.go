package mvgm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/sc0vu/funda-cli/internal/browser"
)

// TestWithdrawInChrome runs Withdraw against a local copy of the
// structure of ikwilhuren.nu/mijnwoning/: request cards with a trash link
// (data-postrequest, data-uuid) that opens a Bootstrap-style confirm
// dialog whose Yes button posts the uuid. Opens a real Chrome window; run
// with FUNDA_BROWSER_TEST=1.
func TestWithdrawInChrome(t *testing.T) {
	if os.Getenv("FUNDA_BROWSER_TEST") != "1" {
		t.Skip("set FUNDA_BROWSER_TEST=1 to open a real Chrome window")
	}
	var mu sync.Mutex
	// uuid, object hash, address, stage, status text; in page order. The
	// draw request comes first: a card search that walks up until it sees
	// the wanted object link reaches the list and matches this card.
	type card struct{ uuid, hash, address, stage, status string }
	requests := []card{
		{"50379538633eb0e31c10882aa28d06e7", "8aadeeefe5c05998efeaf085becc66b7", "CAB-Rondom 81", "aanvraag", "Your details have been received. Drawing viewing requests closes at 09:00 14-12"},
		{"8e196006e43bff988e46b6de7b4c34bf", "703f09ef368b25848f13b221cebd862e", "Lloyd Webberhof 39", "", "There are currently no more viewings possible. However, your interest is registered."},
	}
	var posted []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.Form.Get("postrequest") == "verwijderkandidatuur" {
				posted = append(posted, r.Form.Get("uuid"))
				for i, c := range requests {
					if c.uuid == r.Form.Get("uuid") {
						requests = append(requests[:i], requests[i+1:]...)
						break
					}
				}
			}
			http.Redirect(w, r, "/mijnwoning/", http.StatusSeeOther)
			return
		}
		var b strings.Builder
		b.WriteString(`<!doctype html><html><body><ul class="list-group">`)
		for _, c := range requests {
			dot := ""
			if c.stage != "" {
				dot = `<span class="status-dot bg-status-` + c.stage + ` rounded-circle me-1"></span>`
			}
			fmt.Fprintf(&b, `<li class="list-group-item d-flex"><div class="card-body">%s<a href="/object/utrecht-3543eg-%s/">%s</a><p class="status-text card-text">%s</p></div>
<div class="actions"><a href="/mijnwoning/" class="btn btn-outline-danger btn-sm" data-confirm="" data-titel="Remove" data-bericht="Remove your interest in '%s' permanently?" data-uuid="%s" data-postrequest="verwijderkandidatuur" aria-label="Remove your interest in %s">x</a></div></li>`,
				dot, c.hash, c.address, c.status, c.address, c.uuid, c.address)
		}
		// The status legend and a recommended home elsewhere on the page,
		// as on the site: neither belongs to a card.
		b.WriteString(`</ul><div id="mdlHomeSteps"><ul><li><span class="status-indicator bg-status-interesse"></span>Interest</li>
<li><span class="status-indicator bg-status-aanvraag"></span>Request viewing</li></ul></div>
<div class="recommended"><a href="/object/703f09ef368b25848f13b221cebd862e/">Lloyd Webberhof 39</a></div>`)
		b.WriteString(`<div class="modal fade" id="dataConfirmModal"><form method="post" action="/mijnwoning/">
<input type="hidden" name="postrequest"><input type="hidden" name="uuid"><p class="msg"></p>
<button type="button" class="btn btn-secondary">No</button><button type="submit" class="btn btn-primary">Yes</button></form></div>
<script>document.addEventListener('click', e => { const a = e.target.closest('a[data-confirm]'); if (!a) return; e.preventDefault();
  setTimeout(() => { const m = document.getElementById('dataConfirmModal'); m.querySelector('[name=postrequest]').value = a.dataset.postrequest;
  m.querySelector('[name=uuid]').value = a.dataset.uuid; m.querySelector('.msg').textContent = a.dataset.bericht; m.classList.add('show'); }, 200); });</script>
</body></html>`)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(b.String()))
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := browser.Open(ctx, ts.URL+"/mijnwoning/", filepath.Join(t.TempDir(), "profile"), browser.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	run := func(js string) (string, error) { return chromedp.Run(s.Context(), chromedp.Evaluate[string](js)) }
	yes := func(string) bool { return true }

	reqs, err := Requests(ctx, run, time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 2 || reqs[0].Hash != "8aadeeefe5c05998efeaf085becc66b7" || reqs[0].Stage != StageRequest || reqs[0].Closes != "09:00 14-12" ||
		reqs[1].Hash != "703f09ef368b25848f13b221cebd862e" || !reqs[1].Full() || !strings.Contains(reqs[1].Status, "no more viewings") {
		t.Fatalf("requests: %+v", reqs)
	}

	// Still in the draw: refused, nothing posted.
	if err := Withdraw(ctx, "/object/8aadeeefe5c05998efeaf085becc66b7/", false, run, yes); err == nil || !strings.Contains(err.Error(), "draw") {
		t.Fatalf("draw request: %v", err)
	}
	var asked string
	if err := Withdraw(ctx, "utrecht-3543eg-39-lloyd-webberhof-703f09ef368b25848f13b221cebd862e", false, run, func(d string) bool { asked = d; return true }); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked != "Remove your interest in Lloyd Webberhof 39" || len(posted) != 1 || posted[0] != "8e196006e43bff988e46b6de7b4c34bf" {
		t.Fatalf("asked %q, posted %v", asked, posted)
	}
	if len(requests) != 1 || requests[0].uuid != "50379538633eb0e31c10882aa28d06e7" {
		t.Fatal("the draw request was removed")
	}
	mu.Unlock()
	defer mu.Lock()

	// One card left: it must still read as a request, not take the
	// legend's first status, and a removed listing must not match it.
	reqs, err = Requests(ctx, run, time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || reqs[0].Stage != StageRequest || reqs[0].Hash != "8aadeeefe5c05998efeaf085becc66b7" {
		t.Fatalf("one card: %+v", reqs)
	}
	if err := Withdraw(ctx, "utrecht-3543eg-39-lloyd-webberhof-703f09ef368b25848f13b221cebd862e", true, run, yes); err == nil || !strings.Contains(err.Error(), "no interest or viewing request") {
		t.Fatalf("removed listing: %v", err)
	}
}
