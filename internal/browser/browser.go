// Package browser opens a visible Chrome window for the user, with a
// persistent profile folder so logins survive between runs.
//
// It never runs headless and changes nothing about how Chrome presents
// itself: sites see an ordinary browser that the user drives.
package browser

import (
	"context"
	"fmt"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// Session is an open browser window.
type Session struct {
	ctx         context.Context
	cancelTab   context.CancelFunc
	cancelAlloc context.CancelFunc
}

// Open starts Chrome with profileDir as its user data folder, adds script
// to run on every page it loads (may be empty), and navigates to url.
func Open(ctx context.Context, url, profileDir, script string) (*Session, error) {
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx,
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.UserDataDir(profileDir),
	)
	tabCtx, cancelTab := chromedp.NewContext(allocCtx)
	s := &Session{ctx: tabCtx, cancelTab: cancelTab, cancelAlloc: cancelAlloc}
	if script != "" {
		addScript := chromedp.Action[page.AddScriptToEvaluateOnNewDocumentResult](func(ctx context.Context, t *chromedp.Target) (page.AddScriptToEvaluateOnNewDocumentResult, error) {
			return cdp.Call(ctx, t, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: script})
		})
		if _, err := chromedp.Run(tabCtx, addScript); err != nil {
			s.Close()
			return nil, fmt.Errorf("start Chrome (is Chrome or Chromium installed?): %w", err)
		}
	}
	if err := chromedp.Do(tabCtx, chromedp.Navigate(url)); err != nil {
		s.Close()
		return nil, fmt.Errorf("open %s: %w", url, err)
	}
	return s, nil
}

// Close shuts the browser down cleanly so it writes its cookies to the
// profile folder. It is safe to call after the user closed the window.
func (s *Session) Close() {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	_ = chromedp.Cancel(ctx)
	s.cancelTab()
	s.cancelAlloc()
}
