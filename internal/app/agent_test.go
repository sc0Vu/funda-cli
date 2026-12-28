package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// agentDB is the database file of the last agentSetup.
var agentDB string

// skipBackoff makes failed automatic applications due again at once, as
// if their retry delay had passed.
func skipBackoff(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", agentDB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE notification_jobs SET next_attempt_at=NULL WHERE provider='auto_apply'`); err != nil {
		t.Fatal(err)
	}
}

// agentSetup: a watch with auto_apply in agent mode, its store, a serve
// handler with the agent queue, and captured alerts.
func agentSetup(t *testing.T, src *autoSource) (*store.Store, monitor.Config, *httptest.Server, *[]string) {
	t.Helper()
	t.Cleanup(sources.Replace(src))
	sent := &[]string{}
	restoreSend, restoreOpen := sendNotification, openAutoBrowser
	sendNotification = func(_ context.Context, _ monitor.Provider, msg string) error { *sent = append(*sent, msg); return nil }
	openAutoBrowser = func(context.Context) (func(string) error, func(string) (string, error), func(), error) {
		return func(string) error { return nil }, func(string) (string, error) { return "", nil }, func() {}, nil
	}
	t.Cleanup(func() { sendNotification, openAutoBrowser = restoreSend, restoreOpen })
	t.Setenv("FUNDA_TEST_AGENT_TOKEN", "tok")

	dir := t.TempDir()
	path := filepath.Join(dir, "monitor.yaml")
	cfg := "agent: {token_env: FUNDA_TEST_AGENT_TOKEN}\nproviders:\n  tg: {type: telegram}\nwatches:\n  - {name: w, source: " + src.key + ", city: utrecht, category: rent, notify: [tg], auto_apply: true}\n"
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := monitor.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	agentDB = filepath.Join(dir, "test.db")
	s, err := store.Open(agentDB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ts := httptest.NewServer(api.Server{Store: s, Agents: agentQueue{store: s, cfg: c}, AgentToken: c.AgentToken()}.Handler())
	t.Cleanup(ts.Close)
	return s, c, ts, sent
}

func TestAgentAppliesQueuedJob(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeagent", cityScoped: true}, removed: []string{"old"}}
	s, c, ts, sent := agentSetup(t, src)
	ctx := context.Background()

	// The monitor queues the job and does not apply itself.
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	if len(src.calls) != 0 {
		t.Fatalf("server applied itself: %v", src.calls)
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "Queued for automatic application") || !strings.Contains((*sent)[0], "New match") {
		t.Fatalf("alerts: %q", *sent)
	}

	// The agent takes it, applies, reports; the server records and alerts.
	if err := captureStdoutErr(t, func() error {
		return runAgent(ctx, []string{"--server", ts.URL, "--token-env", "FUNDA_TEST_AGENT_TOKEN", "--once"})
	}); err != nil {
		t.Fatal(err)
	}
	if len(src.calls) != 1 || src.calls[0] != "https://example.org/utrecht" {
		t.Fatalf("agent calls: %v", src.calls)
	}
	if at, _ := s.AppliedAt(ctx, "fakeagent", "utrecht-1"); at == "" {
		t.Error("application not recorded")
	}
	if len(*sent) != 2 || !strings.Contains((*sent)[1], "Applied automatically") || !strings.Contains((*sent)[1], "Removed 1 request(s)") {
		t.Fatalf("alerts: %q", *sent)
	}
	// Nothing left: the next cycle neither queues nor alerts.
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.ClaimAgentJob(ctx, agentLease); ok || len(*sent) != 2 {
		t.Errorf("after applying: job left %v, alerts %d", ok, len(*sent))
	}
}

func TestAgentReportsSkip(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeagentskip", cityScoped: true}, err: permanentErr{}}
	s, c, ts, sent := agentSetup(t, src)
	ctx := context.Background()
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	if err := captureStdoutErr(t, func() error {
		return runAgent(ctx, []string{"--server", ts.URL, "--token-env", "FUNDA_TEST_AGENT_TOKEN", "--once"})
	}); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 2 || !strings.Contains((*sent)[1], "Not applied automatically") || !strings.Contains((*sent)[1], "too many viewing requests") {
		t.Fatalf("alerts: %q", *sent)
	}
	if _, ok, _ := s.ClaimAgentJob(ctx, agentLease); ok {
		t.Error("skipped job handed out again")
	}
}

func TestAgentRetryableFailure(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeagentfail", cityScoped: true}, err: errors.New("chrome crashed")}
	s, c, ts, sent := agentSetup(t, src)
	ctx := context.Background()
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	if err := captureStdoutErr(t, func() error {
		return runAgent(ctx, []string{"--server", ts.URL, "--token-env", "FUNDA_TEST_AGENT_TOKEN", "--once"})
	}); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 {
		t.Errorf("a retryable failure alerted: %q", *sent)
	}
	if at, _ := s.AppliedAt(ctx, "fakeagentfail", "utrecht-1"); at != "" {
		t.Error("failure recorded as applied")
	}
	// Backoff: not handed out again right away.
	if _, ok, _ := s.ClaimAgentJob(ctx, agentLease); ok {
		t.Error("failed job handed out during backoff")
	}
}

func TestAgentNeedsToken(t *testing.T) {
	t.Setenv("FUNDA_TEST_EMPTY", "")
	if err := runAgent(context.Background(), []string{"--token-env", "FUNDA_TEST_EMPTY"}); err == nil || !strings.Contains(err.Error(), "FUNDA_TEST_EMPTY") {
		t.Errorf("got %v", err)
	}
}

// captureStdoutErr runs f with stdout discarded.
func captureStdoutErr(t *testing.T, f func() error) error {
	t.Helper()
	var err error
	captureStdout(t, func() error { err = f(); return err })
	return err
}

// After the last try fails the server alerts once that it gave up.
func TestAgentGivesUpAfterMaxAttempts(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeagentgiveup", cityScoped: true}, err: errors.New("chrome crashed")}
	s, c, ts, sent := agentSetup(t, src)
	ctx := context.Background()
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < store.MaxJobAttempts; i++ {
		if err := captureStdoutErr(t, func() error {
			return runAgent(ctx, []string{"--server", ts.URL, "--token-env", "FUNDA_TEST_AGENT_TOKEN", "--once"})
		}); err != nil {
			t.Fatal(err)
		}
		if i < store.MaxJobAttempts-1 && len(*sent) != 1 {
			t.Fatalf("try %d alerted: %q", i+1, *sent)
		}
		skipBackoff(t)
	}
	if len(src.calls) != store.MaxJobAttempts {
		t.Fatalf("tries: %d", len(src.calls))
	}
	if len(*sent) != 2 || !strings.Contains((*sent)[1], "Automatic application failed") || !strings.Contains((*sent)[1], "Gave up applying automatically after 5 tries: chrome crashed") {
		t.Fatalf("alerts: %q", *sent)
	}
	if _, ok, _ := s.ClaimAgentJob(ctx, agentLease); ok {
		t.Error("job handed out after giving up")
	}
}

// No agent asking for work while a job waits: one alert per outage.
func TestAgentOfflineAlert(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeagentoffline", cityScoped: true}}
	s, c, _, sent := agentSetup(t, src)
	ctx := context.Background()
	if err := checkCycle(ctx, s, c, false); err != nil { // queues the job
		t.Fatal(err)
	}
	if len(*sent) != 1 {
		t.Fatalf("a fresh job alerted the agent offline: %q", *sent)
	}
	later := time.Now().Add(2 * time.Hour)
	for range 2 {
		if err := checkAgentOnline(ctx, s, c, later); err != nil {
			t.Fatal(err)
		}
	}
	if len(*sent) != 2 || !strings.Contains((*sent)[1], "has not checked in (never)") || !strings.Contains((*sent)[1], "1 automatic application(s) are waiting") {
		t.Fatalf("alerts: %q", *sent)
	}
	// An agent polls: no alert while it is recent, and the next outage
	// alerts again.
	if err := s.TouchAgent(ctx); err != nil {
		t.Fatal(err)
	}
	if err := checkAgentOnline(ctx, s, c, time.Now().Add(time.Minute)); err != nil || len(*sent) != 2 {
		t.Fatalf("alerted with a recent poll: %v %q", err, *sent)
	}
	if err := checkAgentOnline(ctx, s, c, later); err != nil || len(*sent) != 3 || !strings.Contains((*sent)[2], "has not checked in (since ") {
		t.Fatalf("second outage: %v %q", err, *sent)
	}
}

func TestAgentReportRetries(t *testing.T) {
	var calls int
	codes := []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusOK}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := codes[min(calls, len(codes)-1)]
		calls++
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"error":"database is locked"}`))
	}))
	defer srv.Close()
	c := agentClient{base: srv.URL, token: "t", http: srv.Client()}
	waits := []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	if err := c.reportRetry(context.Background(), 1, api.AgentResult{Status: "sent"}, waits); err != nil || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	// A 4xx answer is final: no retry.
	calls, codes = 0, []int{http.StatusConflict}
	if err := c.reportRetry(context.Background(), 1, api.AgentResult{Status: "sent"}, waits); err == nil || calls != 1 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	// Retries stop when the waits run out.
	calls, codes = 0, []int{http.StatusInternalServerError}
	if err := c.reportRetry(context.Background(), 1, api.AgentResult{Status: "sent"}, waits[:1]); err == nil || calls != 2 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
}

// A report under a lease that ran out is refused, but a late "sent" is
// still recorded as applied so no other claim applies again.
func TestAgentLateReport(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeagentlate", cityScoped: true}}
	s, c, _, _ := agentSetup(t, src)
	ctx := context.Background()
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	q := agentQueue{store: s, cfg: c}
	first, ok, err := q.Next(ctx)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	expireAgentLeases(t)
	second, ok, err := q.Next(ctx)
	if err != nil || !ok || second.ID != first.ID {
		t.Fatalf("reclaim: %+v %v %v", second, ok, err)
	}
	if err := q.Report(ctx, first.ID, api.AgentResult{Status: "failed", Error: "late", Lease: first.Lease}); !errors.Is(err, store.ErrNoAgentJob) {
		t.Fatalf("late failure accepted: %v", err)
	}
	if err := q.Report(ctx, first.ID, api.AgentResult{Status: "sent", Lease: first.Lease}); !errors.Is(err, store.ErrNoAgentJob) {
		t.Fatalf("late success accepted: %v", err)
	}
	if at, _ := s.AppliedAt(ctx, "fakeagentlate", "utrecht-1"); at == "" {
		t.Error("late success not recorded as applied")
	}
	if err := q.Report(ctx, second.ID, api.AgentResult{Status: "sent", Lease: second.Lease}); err != nil {
		t.Errorf("current lease refused: %v", err)
	}
}

// expireAgentLeases makes every leased agent job's lease run out.
func expireAgentLeases(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", agentDB)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE notification_jobs SET claimed_until='2000-01-01T00:00:00Z' WHERE status='sending'`); err != nil {
		t.Fatal(err)
	}
}
