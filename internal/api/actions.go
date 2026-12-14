package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/sc0vu/funda-cli/internal/store"
)

// Actions performs the UI's side effects on the machine running serve:
// opening apply's Chrome window, recording applications and removing them
// on a site. Server.Actions nil disables these endpoints.
type Actions interface {
	// Apply opens the listing's contact form in Chrome, prefilled.
	Apply(ctx context.Context, source, id string) (ApplyStarted, error)
	// FinishApply closes the window; sent records the application and
	// remembers the typed form fields (host -> count saved).
	FinishApply(ctx context.Context, source, id string, sent bool) (map[string]int, error)
	// Applications lists recorded applications and capped sources' limits.
	Applications(ctx context.Context) ([]store.Application, []ApplyLimit, error)
	// Forget removes a recorded application locally only.
	Forget(ctx context.Context, source, id string) error
	// PrepareWithdraw finds the listing's request on the site and returns a
	// token and the site's own description; nothing is clicked yet.
	PrepareWithdraw(ctx context.Context, source, id string, force bool) (token, description string, err error)
	// ConfirmWithdraw answers a prepared removal; true removes it.
	ConfirmWithdraw(ctx context.Context, token string, confirm bool) error
	// AutoApply sends the application without the user clicking through
	// the form (sources.AutoApplier); dryRun sends and removes nothing.
	AutoApply(ctx context.Context, source, id string, dryRun bool) (AutoApplied, error)
}

// ApplyLimit is a source's cap on open applications.
type ApplyLimit struct {
	Source    string              `json:"source"`
	Max       int                 `json:"max"`
	ManageURL string              `json:"manage_url"`
	KeepHint  string              `json:"keep_hint"`
	Open      []store.Application `json:"open"`
	Reached   bool                `json:"reached"`
}

// ApplyStarted describes an opened apply window.
type ApplyStarted struct {
	Source  string      `json:"source"`
	ID      string      `json:"id"`
	Target  string      `json:"target"`
	Message string      `json:"message"`
	Limit   *ApplyLimit `json:"limit,omitempty"`
}

var (
	// ErrNoApplyProfile: the monitor config has no apply section.
	ErrNoApplyProfile = errors.New("the monitor config has no apply section (name, email, phone, message)")
	// ErrUnknownToken: no pending removal with that token (expired or done).
	ErrUnknownToken = errors.New("unknown or expired removal; start again")
)

// actionHeader must be sent with every request that changes something.
// A page on another site cannot add it without a CORS preflight, which
// serve never approves, so it cannot trigger actions (CSRF).
const actionHeader = "X-Funda-Action"

// sameOrigin rejects state-changing requests from other origins: the
// custom header must be present, and an Origin, when sent, must name this
// server's host.
func sameOrigin(r *http.Request) bool {
	if r.Header.Get(actionHeader) != "1" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

func (srv Server) action(h func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		if srv.Actions == nil {
			writeError(w, http.StatusServiceUnavailable, "actions are not available in this server")
			return
		}
		h(w, r)
	}
}

func (srv Server) actionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNoApplyProfile):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrUnknownToken):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrBrowserBusy), strings.Contains(err.Error(), "in use"), strings.Contains(err.Error(), "not found"),
		strings.Contains(err.Error(), "not supported"), strings.Contains(err.Error(), "no application"),
		strings.Contains(err.Error(), "draw"), strings.Contains(err.Error(), "not logged in"),
		strings.Contains(err.Error(), "no interest"):
		writeError(w, http.StatusConflict, err.Error())
	default:
		srv.internalError(w, r, err)
	}
}

func decodeBody(r *http.Request, v any) error {
	if r.ContentLength == 0 {
		return nil
	}
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(v)
}

func (srv Server) startApply(w http.ResponseWriter, r *http.Request) {
	res, err := srv.Actions.Apply(r.Context(), r.PathValue("source"), r.PathValue("id"))
	if err != nil {
		srv.actionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (srv Server) finishApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sent bool `json:"sent"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {\"sent\": true|false}")
		return
	}
	saved, err := srv.Actions.FinishApply(r.Context(), r.PathValue("source"), r.PathValue("id"), body.Sent)
	if err != nil {
		srv.actionError(w, r, err)
		return
	}
	if saved == nil {
		saved = map[string]int{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recorded": body.Sent, "saved_fields": saved})
}

func (srv Server) listApplications(w http.ResponseWriter, r *http.Request) {
	if srv.Actions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []store.Application{}, "limits": []ApplyLimit{}, "available": false})
		return
	}
	apps, limits, err := srv.Actions.Applications(r.Context())
	if err != nil {
		srv.internalError(w, r, err)
		return
	}
	if apps == nil {
		apps = []store.Application{}
	}
	if limits == nil {
		limits = []ApplyLimit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": apps, "limits": limits, "available": true})
}

func (srv Server) forgetApplication(w http.ResponseWriter, r *http.Request) {
	if err := srv.Actions.Forget(r.Context(), r.PathValue("source"), r.PathValue("id")); err != nil {
		srv.actionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}

func (srv Server) prepareWithdraw(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Force bool `json:"force"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {\"force\": true|false}")
		return
	}
	token, desc, err := srv.Actions.PrepareWithdraw(r.Context(), r.PathValue("source"), r.PathValue("id"), body.Force)
	if err != nil {
		srv.actionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "description": desc})
}

func (srv Server) confirmWithdraw(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {\"confirm\": true|false}")
		return
	}
	if err := srv.Actions.ConfirmWithdraw(r.Context(), r.PathValue("token"), body.Confirm); err != nil {
		srv.actionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": body.Confirm})
}

// ErrBrowserBusy: apply's Chrome profile is in use elsewhere (409).
var ErrBrowserBusy = errors.New("apply's Chrome window is already open (another funda apply, an agent or a window left open); close it and try again")

// AutoApplied is the result of an automatic application.
type AutoApplied struct {
	Sent    bool     `json:"sent"`
	DryRun  bool     `json:"dry_run"`
	Removed []string `json:"removed"` // requests removed to free a slot
}

func (srv Server) autoApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "body must be {\"dry_run\": true|false}")
		return
	}
	res, err := srv.Actions.AutoApply(r.Context(), r.PathValue("source"), r.PathValue("id"), body.DryRun)
	if err != nil {
		srv.actionError(w, r, err)
		return
	}
	if res.Removed == nil {
		res.Removed = []string{}
	}
	writeJSON(w, http.StatusOK, res)
}
