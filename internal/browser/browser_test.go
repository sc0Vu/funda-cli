package browser

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// TestOpenIsolatedScriptAndBinding opens a local page in a real Chrome
// window. It needs Chrome and a display, so it runs only with
// FUNDA_BROWSER_TEST=1.
func TestOpenIsolatedScriptAndBinding(t *testing.T) {
	if os.Getenv("FUNDA_BROWSER_TEST") != "1" {
		t.Skip("set FUNDA_BROWSER_TEST=1 to open a real Chrome window")
	}
	dir := t.TempDir()
	page := filepath.Join(dir, "page.html")
	html := `<!doctype html><title>start</title><form><input id="f" name="income"></form>
<script>window.pageSecret = 'page'; document.addEventListener('DOMContentLoaded', () => {
  document.body.dataset.sees = typeof window.__testBinding + '/' + typeof window.isolatedVar;
});</script>`
	if err := os.WriteFile(page, []byte(html), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `var isolatedVar = 1;
document.addEventListener('DOMContentLoaded', () => {
  document.title = 'script ran, page var ' + typeof window.pageSecret;
  document.addEventListener('change', e => { if (e.isTrusted) __testBinding(e.target.value); }, true);
});`
	got := make(chan string, 4)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := Open(ctx, "file://"+page, filepath.Join(dir, "profile"), Options{
		Script: script, World: "test-world", Binding: "__testBinding",
		OnBinding: func(p string) { got <- p },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	title, err := chromedp.Run(s.ctx, chromedp.Title())
	if err != nil || title != "script ran, page var undefined" {
		t.Fatalf("title %q, %v", title, err)
	}
	sees, err := chromedp.Run(s.ctx, chromedp.Evaluate[string](`document.body.dataset.sees`))
	if err != nil || sees != "undefined/undefined" {
		t.Fatalf("page must not see the binding or script variables: %q, %v", sees, err)
	}
	if err := chromedp.Do(s.ctx, chromedp.SendKeys(chromedp.CSS("#f"), "4500"), chromedp.Evaluate[chromedp.Void](`document.getElementById('f').blur()`)); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		if p != "4500" {
			t.Fatalf("binding payload %q", p)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("binding not called after a typed change")
	}
	if _, err := os.Stat(filepath.Join(dir, "profile", "Default")); err != nil {
		t.Fatalf("profile folder not used: %v", err)
	}
}

func TestProfileInUse(t *testing.T) {
	for msg, want := range map[string]bool{
		"chrome failed to start:\nOpening in existing browser session.":                                                           true,
		"chrome failed to start:\n[1:2:ERROR:process_singleton_posix.cc:349] Failed to create /p/SingletonLock: File exists (17)": true,
		"exec: \"google-chrome\": executable file not found in $PATH":                                                             false,
	} {
		if got := profileInUse(msg); got != want {
			t.Errorf("%q: %v", msg, got)
		}
	}
}
