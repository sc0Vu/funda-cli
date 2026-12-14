// Package browser opens a visible Chrome window for the user, with a
// persistent profile folder so logins survive between runs.
//
// It never runs headless and changes nothing about how Chrome presents
// itself: sites see an ordinary browser that the user drives.
package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// ErrProfileInUse: another Chrome already runs with this profile (another
// funda apply, an agent, or a window left open); Chrome allows one.
var ErrProfileInUse = errors.New("apply's Chrome window is already open (another funda apply, an agent or a window left open); close it and try again")

// Options configure the script that runs on every page the window loads.
type Options struct {
	// Script runs on every page before the page's own scripts; empty for
	// none.
	Script string
	// World, when set, runs Script in an isolated JavaScript world of that
	// name: it shares the page's DOM but not its variables, so page scripts
	// cannot read it.
	World string
	// Binding, when set, is a function exposed to Script (in World if set)
	// that takes one string; each call is passed to OnBinding.
	Binding   string
	OnBinding func(payload string)
}

// Session is an open browser window.
type Session struct {
	ctx         context.Context
	cancelTab   context.CancelFunc
	cancelAlloc context.CancelFunc
}

// Open starts Chrome with profileDir as its user data folder, sets up the
// script in opts, and navigates to url.
func Open(ctx context.Context, url, profileDir string, opts Options) (*Session, error) {
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx,
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.UserDataDir(profileDir),
	)
	tabCtx, cancelTab := chromedp.NewContext(allocCtx)
	s := &Session{ctx: tabCtx, cancelTab: cancelTab, cancelAlloc: cancelAlloc}
	setup := chromedp.Action[chromedp.Void](func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		if opts.Binding != "" {
			if _, err := cdp.Call(ctx, t, runtime.AddBinding, runtime.AddBindingParams{Name: opts.Binding, ExecutionContextName: opts.World}); err != nil {
				return chromedp.Void{}, err
			}
		}
		if opts.Script != "" {
			if _, err := cdp.Call(ctx, t, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: opts.Script, WorldName: opts.World}); err != nil {
				return chromedp.Void{}, err
			}
		}
		return chromedp.Void{}, nil
	})
	if err := chromedp.Do(tabCtx, setup); err != nil {
		s.Close()
		if profileInUse(err.Error()) {
			return nil, ErrProfileInUse
		}
		return nil, fmt.Errorf("start Chrome (is Chrome or Chromium installed?): %w", err)
	}
	closeStartTab(tabCtx)
	if opts.Binding != "" && opts.OnBinding != nil {
		calls := chromedp.Events(tabCtx, runtime.BindingCalled)
		go func() {
			for ev, err := range calls {
				if err != nil {
					return
				}
				if ev.Name == opts.Binding {
					opts.OnBinding(ev.Payload)
				}
			}
		}()
	}
	if err := chromedp.Do(tabCtx, chromedp.Navigate(url)); err != nil {
		s.Close()
		return nil, fmt.Errorf("open %s: %w", url, err)
	}
	return s, nil
}

// profileInUse reports whether Chrome failed to start because another
// Chrome has the profile: a visible one hands over ("Opening in existing
// browser session"), others fail on the lock file.
func profileInUse(msg string) bool {
	return strings.Contains(msg, "existing browser session") || strings.Contains(msg, "SingletonLock")
}

// closeStartTab closes the about:blank tab Chrome opens at start next to
// the session's own tab, so closing the session's tab closes the window
// instead of leaving an empty one behind.
func closeStartTab(ctx context.Context) {
	c := chromedp.FromContext(ctx)
	if c == nil || c.Target == nil {
		return
	}
	infos, err := chromedp.Targets(ctx)
	if err != nil {
		return
	}
	for _, t := range infos {
		if t.Type == "page" && t.TargetID != c.Target.TargetID && t.URL == "about:blank" {
			_, _ = chromedp.CallBrowser(ctx, target.CloseTarget, target.CloseTargetParams{TargetID: t.TargetID})
		}
	}
}

// Done returns a channel that closes when the session's tab is gone: the
// user closed it or the window, or Chrome quit.
func (s *Session) Done() <-chan struct{} {
	done := make(chan struct{})
	detached, err := chromedp.Detached(s.ctx)
	if err != nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		select {
		case <-detached: // tab closed
		case <-s.ctx.Done(): // Chrome quit, or the session was closed
		}
	}()
	return done
}

// Context returns the chromedp context of the window's tab, for running
// further actions in it.
func (s *Session) Context() context.Context { return s.ctx }

// Close shuts the browser down cleanly so it writes its cookies to the
// profile folder. It is safe to call after the user closed the window.
func (s *Session) Close() {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	_ = chromedp.Cancel(ctx)
	s.cancelTab()
	s.cancelAlloc()
}
