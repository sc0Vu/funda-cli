package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/store"
)

// AgentQueue hands automatic applications to remote "funda agent"
// processes (implemented in internal/app).
type AgentQueue interface {
	// Next leases the next due job; ok is false when there is none.
	Next(ctx context.Context) (job store.AgentJob, ok bool, err error)
	// Report records what the agent did with a leased job.
	Report(ctx context.Context, id int64, r AgentResult) error
}

// AgentResult is an agent's report. Status: "sent", "skipped" (a final
// answer such as a popular listing; Error says why) or "failed" (retry).
type AgentResult struct {
	Status  string   `json:"status"`
	Error   string   `json:"error,omitempty"`
	Removed []string `json:"removed,omitempty"`
	// Lease is the job's lease from the claim. A report whose lease is
	// no longer the job's current claim is refused (404).
	Lease int64 `json:"lease,omitempty"`
}

// agentAuth checks the agent's Bearer token. Browsers never send it on
// their own, so these endpoints need no CSRF check.
func (srv Server) agentAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if srv.Agents == nil || srv.AgentToken == "" {
			writeError(w, http.StatusNotFound, "no agent configured: set agent.token_env in the config and that variable")
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(srv.AgentToken))
		if !ok || subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
			writeError(w, http.StatusUnauthorized, "bad agent token")
			return
		}
		next(w, r)
	}
}

// agentPoll is how often a waiting agent request looks for a job.
var agentPoll = 2 * time.Second

// nextAgentJob long-polls for a job: ?wait=seconds (default 25, max 55).
// 204 when none arrived in time.
func (srv Server) nextAgentJob(w http.ResponseWriter, r *http.Request) {
	wait := 25 * time.Second
	if v := r.URL.Query().Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 55 {
			writeError(w, http.StatusBadRequest, "wait must be 0-55 seconds")
			return
		}
		wait = time.Duration(n) * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		job, ok, err := srv.Agents.Next(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if ok {
			writeJSON(w, http.StatusOK, job)
			return
		}
		if time.Now().After(deadline) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(min(agentPoll, time.Until(deadline)+time.Millisecond)):
		}
	}
}

func (srv Server) reportAgentJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad job id")
		return
	}
	var body AgentResult
	if err := decodeBody(r, &body); err != nil || (body.Status != "sent" && body.Status != "skipped" && body.Status != "failed") {
		writeError(w, http.StatusBadRequest, `body must be {"status": "sent"|"skipped"|"failed", "error": "...", "removed": [...]}`)
		return
	}
	switch err := srv.Agents.Report(r.Context(), id, body); {
	case errors.Is(err, store.ErrNoAgentJob):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
