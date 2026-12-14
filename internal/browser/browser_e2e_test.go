package browser

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// A session has one tab, and Done fires when the user closes it. Opens a
// real Chrome window: run with FUNDA_BROWSER_TEST=1.
func TestOpenSingleTabAndDone(t *testing.T) {
	if os.Getenv("FUNDA_BROWSER_TEST") != "1" {
		t.Skip("set FUNDA_BROWSER_TEST=1 to open a real Chrome window")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := Open(ctx, "data:text/html,<title>t</title>hi", t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var pages []*target.Info
	for range 20 { // Chrome may report the closed start tab for a moment
		infos, err := chromedp.Targets(s.Context())
		if err != nil {
			t.Fatal(err)
		}
		pages = pages[:0]
		for _, i := range infos {
			if i.Type == "page" {
				pages = append(pages, i)
			}
		}
		if len(pages) == 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(pages) != 1 {
		t.Fatalf("%d tabs open, want 1", len(pages))
	}
	select {
	case <-s.Done():
		t.Fatal("Done before the tab closed")
	default:
	}
	own := chromedp.FromContext(s.Context()).Target.TargetID
	if _, err := chromedp.CallBrowser(s.Context(), target.CloseTarget, target.CloseTargetParams{TargetID: own}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Done did not fire after the tab closed")
	}
}
