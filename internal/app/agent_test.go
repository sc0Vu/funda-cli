package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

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
	s, err := store.Open(filepath.Join(dir, "test.db"))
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
