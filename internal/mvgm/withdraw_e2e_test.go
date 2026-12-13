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
	requests := map[string][3]string{ // uuid -> object hash, address, status
		"8e196006e43bff988e46b6de7b4c34bf": {"703f09ef368b25848f13b221cebd862e", "Lloyd Webberhof 39", "You are interested in this home."},
		"50379538633eb0e31c10882aa28d06e7": {"8aadeeefe5c05998efeaf085becc66b7", "CAB-Rondom 81", "Drawing viewing requests closes at 09:00 14-12"},
	}
	var posted []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodPost {
			_ = r.ParseForm()
			if r.Form.Get("postrequest") == "verwijderkandidatuur" {
				posted = append(posted, r.Form.Get("uuid"))
				delete(requests, r.Form.Get("uuid"))
			}
			http.Redirect(w, r, "/mijnwoning/", http.StatusSeeOther)
			return
		}
		var b strings.Builder
		b.WriteString(`<!doctype html><html><body>`)
		for uuid, rq := range requests {
			fmt.Fprintf(&b, `<div class="d-md-flex"><a href="/object/%s/">%s</a><p>%s</p>
<a href="/mijnwoning/" class="btn btn-outline-danger btn-sm" data-confirm="" data-titel="Remove" data-bericht="Remove your interest in '%s' permanently?" data-uuid="%s" data-postrequest="verwijderkandidatuur" aria-label="Remove your interest in %s">x</a></div>`,
				rq[0], rq[1], rq[2], rq[1], uuid, rq[1])
		}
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
	if _, ok := requests["50379538633eb0e31c10882aa28d06e7"]; !ok {
		t.Fatal("the draw request was removed")
	}
}
