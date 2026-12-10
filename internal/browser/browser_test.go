package browser

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// TestOpenRunsScript opens a local page in a real Chrome window. It needs
// Chrome and a display, so it runs only with FUNDA_BROWSER_TEST=1.
func TestOpenRunsScript(t *testing.T) {
	if os.Getenv("FUNDA_BROWSER_TEST") != "1" {
		t.Skip("set FUNDA_BROWSER_TEST=1 to open a real Chrome window")
	}
	dir := t.TempDir()
	page := filepath.Join(dir, "page.html")
	if err := os.WriteFile(page, []byte(`<!doctype html><title>start</title><p>local test page</p>`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := Open(ctx, "file://"+page, filepath.Join(dir, "profile"), `document.addEventListener('DOMContentLoaded', () => { document.title = 'script ran' })`)
	if err != nil {
		t.Fatal(err)
	}
	title, err := chromedp.Run(s.ctx, chromedp.Title())
	s.Close()
	if err != nil || title != "script ran" {
		t.Fatalf("title %q, %v", title, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "profile", "Default")); err != nil {
		t.Fatalf("profile folder not used: %v", err)
	}
}
