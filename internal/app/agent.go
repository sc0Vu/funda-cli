package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// Remote apply agents. With an `agent` section in the config, the monitor
// queues watches' automatic applications (notification jobs of provider
// auto_apply) instead of opening Chrome. `funda serve` hands them to
// `funda agent` processes over HTTP (Bearer token); an agent runs the
// application in its own Chrome profile, with the apply data from its own
// config, and reports back. The server records the application and sends
// the alert. The server never sends scripts or URLs to run: only a listing
// for a source the agent's binary knows.

// agentLease is how long an agent may take for one job before it is
// handed out again.
const agentLease = 10 * time.Minute

// agentQueue implements api.AgentQueue on the store.
type agentQueue struct {
	store *store.Store
	cfg   monitor.Config
}

func (q agentQueue) Next(ctx context.Context) (store.AgentJob, bool, error) {
	if err := q.store.TouchAgent(ctx); err != nil { // for the offline alert
		return store.AgentJob{}, false, err
	}
	return q.store.ClaimAgentJob(ctx, agentLease)
}

func (q agentQueue) Report(ctx context.Context, id int64, r api.AgentResult) error {
	s := q.store
	ctx = context.WithoutCancel(ctx) // finish recording even if the agent hangs up
	log := logging.From(ctx)
	job, err := s.LeasedAgentJob(ctx, id, r.Lease)
	if errors.Is(err, store.ErrNoAgentJob) && r.Status == "sent" {
		// The lease ran out but the application went out: record it, so
		// no other claim of this listing applies again. The job itself
		// belongs to its current claim.
		if late, lerr := s.AgentJobByID(ctx, id); lerr == nil {
			if _, rerr := recordApplication(ctx, s, late.Source, late.ListingID, nil); rerr != nil {
				return rerr
			}
			log.Warn("late agent report: application recorded, job left to its current lease", "job", id, "listing", late.Source+"/"+late.ListingID)
		}
	}
	if err != nil {
		return err
	}
	if len(r.Removed) > 0 {
		forgetRemoved(ctx, s, job.Source, r.Removed)
	}
	note := ""
	if len(r.Removed) > 0 {
		note = fmt.Sprintf("🗑 Removed %d request(s) on %s that could no longer get a viewing.\n", len(r.Removed), job.Source)
	}
	var event string
	switch r.Status {
	case "sent":
		if err := s.FinishAgentJob(ctx, job, "sent", ""); err != nil {
			return err
		}
		if _, err := recordApplication(ctx, s, job.Source, job.ListingID, nil); err != nil {
			return err
		}
		log.Info("agent applied automatically", "watch", job.Watch, "listing", job.Source+"/"+job.ListingID)
		event = "auto_applied"
	case "skipped":
		if err := s.FinishAgentJob(ctx, job, "skipped", r.Error); err != nil {
			return err
		}
		log.Info("agent skipped automatic application", "watch", job.Watch, "listing", job.Source+"/"+job.ListingID, "reason", r.Error)
		event, note = "auto_apply_skipped", note+"⏭ "+r.Error+"\n"
	default: // failed: retried with the jobs' backoff; alert only the last try
		log.Warn("agent automatic application failed", "watch", job.Watch, "listing", job.Source+"/"+job.ListingID, "err", r.Error)
		if err := s.FinishAgentJob(ctx, job, "failed", r.Error); err != nil {
			return err
		}
		attempts := job.Attempts + 1
		if attempts < store.MaxJobAttempts {
			return nil
		}
		event, note = "auto_apply_failed", note+gaveUpNote(attempts, r.Error)
	}
	for _, w := range q.cfg.Watches {
		if w.Name != job.Watch {
			continue
		}
		l, err := findListing(ctx, s, job.Source, job.ListingID)
		if err != nil {
			return err
		}
		return notifyWatch(ctx, s, q.cfg, w, l, job.Generation, event, strconv.Itoa(job.Generation), note)
	}
	return nil // watch no longer in the config: recorded, no alert
}

// runAgent is `funda agent`: take automatic applications from a funda
// serve and run them here.
func runAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:8787", "funda serve URL")
	tokenEnv := fs.String("token-env", "FUNDA_AGENT_TOKEN", "environment variable holding the agent token")
	path := fs.String("config", "", "config with the apply section to send (optional; MVGM needs none)")
	once := fs.Bool("once", false, "handle at most one job, then exit")
	grace := fs.Duration("draw-grace", defaultDrawGrace, "a request not invited this long after its draw closed may be removed to free a slot")
	if err := fs.Parse(args); err != nil {
		return err
	}
	token := os.Getenv(*tokenEnv)
	if token == "" {
		return fmt.Errorf("agent: set %s to the token funda serve expects", *tokenEnv)
	}
	base, err := url.Parse(strings.TrimRight(*server, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return fmt.Errorf("agent: --server must be an http(s) URL")
	}
	var who model.Applicant
	if *path != "" {
		c, err := monitor.Load(*path)
		if err != nil {
			return err
		}
		who = applicant(c.Apply)
	}
	c := agentClient{base: base.String(), token: token, http: &http.Client{Timeout: 70 * time.Second}}
	log := logging.From(ctx)
	log.Info("agent waiting for jobs", "server", c.base)
	for {
		job, ok, err := c.next(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			log.Warn("agent: could not get work from the server; retrying in 15s", "err", err)
			if !sleepCtx(ctx, 15*time.Second) {
				return nil
			}
			continue
		case !ok:
			continue
		}
		r := agentRun(ctx, who, job, *grace)
		fmt.Printf("%s %s/%s: %s %s\n", time.Now().Format("2006-01-02 15:04"), job.Source, job.ListingID, r.Status, r.Error)
		if err := c.reportRetry(context.WithoutCancel(ctx), job.ID, r, agentReportWaits); err != nil {
			log.Error("agent: could not report the result; the server hands the job out again after its lease", "job", job.ID, "err", err)
		}
		if *once {
			return nil
		}
	}
}

// agentRun applies for one job and turns the outcome into a report.
func agentRun(ctx context.Context, who model.Applicant, job store.AgentJob, grace time.Duration) api.AgentResult {
	if job.URL == "" {
		return api.AgentResult{Status: "skipped", Error: "the server has no URL for this listing", Lease: job.Lease}
	}
	sent, removed, err := runAutoApplier(ctx, who, model.Listing{Source: job.Source, ID: job.ListingID, URL: job.URL}, false, grace)
	r := api.AgentResult{Status: "sent", Removed: removed, Lease: job.Lease}
	switch {
	case err != nil && sources.Permanent(err):
		r.Status, r.Error = "skipped", err.Error()
	case err != nil:
		r.Status, r.Error = "failed", err.Error()
	case !sent:
		r.Status, r.Error = "failed", "not sent"
	}
	return r
}

type agentClient struct {
	base, token string
	http        *http.Client
}

func (c agentClient) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	return c.http.Do(req)
}

func (c agentClient) next(ctx context.Context) (store.AgentJob, bool, error) {
	res, err := c.do(ctx, http.MethodGet, "/api/v1/agent/jobs?wait=50", nil)
	if err != nil {
		return store.AgentJob{}, false, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return store.AgentJob{}, false, nil
	case http.StatusOK:
		var job store.AgentJob
		err := json.NewDecoder(res.Body).Decode(&job)
		return job, err == nil, err
	}
	return store.AgentJob{}, false, fmt.Errorf("server answered %s: %s", res.Status, readError(res.Body))
}

func (c agentClient) report(ctx context.Context, id int64, r api.AgentResult) error {
	res, err := c.do(ctx, http.MethodPost, "/api/v1/agent/jobs/"+strconv.FormatInt(id, 10), r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		err := fmt.Errorf("server answered %s: %s", res.Status, readError(res.Body))
		if res.StatusCode < 500 {
			return finalError{err}
		}
		return err
	}
	return nil
}

// agentReportWaits are the pauses between report tries: about 5 minutes
// in all, inside the 10-minute lease. Losing a report would hand the job
// out again and could apply twice.
var agentReportWaits = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute, time.Minute, time.Minute}

// reportRetry reports a result, retrying network errors and 5xx answers
// (such as a busy database). A 4xx answer is final.
func (c agentClient) reportRetry(ctx context.Context, id int64, r api.AgentResult, waits []time.Duration) error {
	for i := 0; ; i++ {
		err := c.report(ctx, id, r)
		var final finalError
		if err == nil || errors.As(err, &final) || i >= len(waits) {
			return err
		}
		logging.From(ctx).Warn("agent: report failed; retrying", "job", id, "in", waits[i], "err", err)
		if !sleepCtx(ctx, waits[i]) {
			return err
		}
	}
}

// finalError is a server answer that retrying cannot change.
type finalError struct{ error }

func readError(r io.Reader) string {
	var e struct {
		Error string `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(string(b))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// checkAgentOnline alerts once when automatic applications wait and no
// agent has asked for work for c.Agent.OfflineAfter. The alert goes to
// the providers of the watches with auto_apply; TouchAgent re-arms it.
func checkAgentOnline(ctx context.Context, s *store.Store, c monitor.Config, now time.Time) error {
	if c.Agent == nil {
		return nil
	}
	after, err := time.ParseDuration(c.Agent.OfflineAfter)
	if err != nil || after <= 0 {
		after = 30 * time.Minute
	}
	st, err := s.AgentStatus(ctx)
	// Alert when a job has waited that long and no agent asked for work in
	// that time; a fresh job is not an outage.
	if err != nil || st.Waiting == 0 || st.OfflineAlerted || now.Sub(st.OldestWaiting) < after ||
		(!st.LastPoll.IsZero() && now.Sub(st.LastPoll) < after) {
		return err
	}
	since := "never"
	if !st.LastPoll.IsZero() {
		since = "since " + st.LastPoll.Local().Format("Mon 2 Jan 15:04")
	}
	msg := fmt.Sprintf("⚠️ Your funda agent has not checked in (%s). %d automatic application(s) are waiting.\nStart it on your desktop: funda agent --server <this server>.", since, st.Waiting)
	log := logging.From(ctx)
	sent := map[string]bool{}
	for _, w := range c.Watches {
		if !w.AutoApply {
			continue
		}
		for _, name := range w.Notify {
			p, ok := c.Providers[name]
			if !ok || sent[name] {
				continue
			}
			sent[name] = true
			if err := sendNotification(ctx, p, msg); err != nil {
				log.Warn("agent offline alert failed", "provider", name, "err", monitor.RedactURLs(err.Error()))
			}
		}
	}
	log.Warn("funda agent offline", "last_poll", since, "waiting", st.Waiting)
	return s.MarkAgentOfflineAlerted(ctx)
}
