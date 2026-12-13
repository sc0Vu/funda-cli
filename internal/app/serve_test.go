package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/store"
)

// TestServeMatchesSearchJSON checks that the API's listing rows have the
// same fields and values as `funda search --json`, and that serve stops
// when its context ends.
func TestServeMatchesSearchJSON(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	refs := []model.ListingRef{
		{Source: "funda", ID: "1", URL: "https://example.org/1", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
		{Source: "mvgm", ID: "2", URL: "https://example.org/2", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now},
	}
	if err := s.UpsertRefs(ctx, refs); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "1", URL: "https://example.org/1", City: "utrecht", TransactionType: "rent",
		PostalCode: "3511AB", Price: 1500, LivingArea: 60, Bedrooms: 2, EnergyLabel: "A", ContactURL: "https://example.org/1/contact", FetchedAt: now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}

	var cli []map[string]any
	out := captureStdout(t, func() error {
		return App{DBPath: db}.Run(ctx, []string{"search", "--city", "utrecht", "--json"})
	})
	if err := json.Unmarshal(out, &cli); err != nil {
		t.Fatal(err)
	}

	srvCtx, cancel := context.WithCancel(ctx)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	urlc := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serve(srvCtx, api.Server{Store: s}, ln, func(u string) { urlc <- u }) }()
	base := <-urlc

	res, err := http.Get(base + "/api/v1/listings?city=utrecht")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	err = json.NewDecoder(res.Body).Decode(&page)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(cli) != 2 || !reflect.DeepEqual(cli, page.Items) {
		t.Fatalf("API rows differ from search --json:\ncli: %v\napi: %v", cli, page.Items)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop after cancel")
	}
}

func TestServeDefaults(t *testing.T) {
	host, _, err := net.SplitHostPort(defaultServeAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatalf("default address %q must be loopback", defaultServeAddr)
	}
	if isLoopback(&net.TCPAddr{IP: net.IPv4zero}) || !isLoopback(&net.TCPAddr{IP: net.IPv6loopback}) {
		t.Fatal("isLoopback misclassifies addresses")
	}
}

// TestWatchLoopRecordsCycles runs the watch loop with no watches (so no
// network) and checks what serve --watch reports.
func TestWatchLoopRecordsCycles(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	heartbeat := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv("FUNDA_HEALTH_FILE", heartbeat)
	if err := s.InitNotifications(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	rec := &monitorRecorder{run: api.MonitorRun{Interval: "10m", Notify: true}}
	done := make(chan error, 1)
	before := time.Now()
	go func() { done <- watchLoop(ctx, s, monitor.Config{Interval: "10m"}, "test.yaml", false, rec) }()
	deadline := time.After(5 * time.Second)
	for rec.snapshot().Cycles == 0 {
		select {
		case <-deadline:
			t.Fatal("no cycle recorded")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	run := rec.snapshot()
	if run.CheckRunning || run.LastError != "" || run.LastStartedAt == "" || run.LastFinishedAt == "" || run.LastDuration == "" {
		t.Fatalf("run: %+v", run)
	}
	next, err := time.Parse(time.RFC3339, run.NextRunAt)
	if err != nil || next.Before(before.Add(9*time.Minute)) {
		t.Fatalf("next run %q: %v", run.NextRunAt, err)
	}
	if _, err := os.Stat(heartbeat); err != nil {
		t.Fatalf("heartbeat not written: %v", err)
	}

	// A cycle that cannot take the lock is recorded as an error.
	if ok, err := s.AcquireCheckLock(context.Background(), "other", time.Hour); err != nil || !ok {
		t.Fatal("lock", ok, err)
	}
	rec.started()
	rec.finished(runCheck(context.Background(), s, monitor.Config{}, false), time.Now())
	if got := rec.snapshot(); got.Cycles != 2 || got.LastError != errCheckRunning.Error() {
		t.Fatalf("locked run: %+v", got)
	}
	var nilRec *monitorRecorder
	nilRec.started()
	nilRec.finished(nil, time.Now()) // must not panic
}

func TestServeFlags(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	for _, args := range [][]string{
		{"extra"},
		{"--no-notify"},
		{"--config", missing},
		{"--watch", "--config", missing},
	} {
		if err := runServe(ctx, s, args); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("watches: [{name: x}]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runServe(ctx, s, []string{"--config", bad}); err == nil || !strings.Contains(err.Error(), "bad.yaml") {
		t.Errorf("invalid config: %v", err)
	}
}

// failingListener fails Accept at once, so http.Server.Serve returns an
// error other than http.ErrServerClosed.
type failingListener struct{ net.Listener }

func (failingListener) Accept() (net.Conn, error) { return nil, errors.New("accept failed") }

// TestServeWithWatchStopsLoopOnServeError checks that a server error stops
// the watch loop instead of waiting on it forever.
func TestServeWithWatchStopsLoopOnServeError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	loopDone := make(chan struct{})
	loop := func(ctx context.Context) {
		<-ctx.Done()
		close(loopDone)
	}
	done := make(chan error, 1)
	go func() { done <- serveWithWatch(context.Background(), api.Server{}, failingListener{ln}, loop, nil) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "accept failed") {
			t.Fatalf("serveWithWatch returned %v, want the accept error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveWithWatch hung after the server failed")
	}
	select {
	case <-loopDone:
	default:
		t.Fatal("watch loop still running after serveWithWatch returned")
	}
}

func TestAllowedHosts(t *testing.T) {
	if got := allowedHosts("192.168.1.5:8787"); !reflect.DeepEqual(got, []string{"192.168.1.5"}) {
		t.Fatalf("allowedHosts(specific) = %v", got)
	}
	if got := allowedHosts("myhost.lan:8787"); !reflect.DeepEqual(got, []string{"myhost.lan"}) {
		t.Fatalf("allowedHosts(name) = %v", got)
	}
	for _, addr := range []string{":8787", "0.0.0.0:8787"} {
		for _, h := range allowedHosts(addr) {
			if h == "" || h == "0.0.0.0" {
				t.Fatalf("allowedHosts(%q) contains %q", addr, h)
			}
		}
	}
}
