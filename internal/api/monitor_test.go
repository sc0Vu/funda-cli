package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
)

// newMonitorServer extends the newTestServer data with a watch over Utrecht
// rentals up to €2500:
//
//	funda/1 €1500 active, baseline, applied, alerted (sent) and a failed alert
//	funda/7 €1700 active, discovered after the baseline
//	funda/2 €2100 404 on last check: not active, so no match
func newMonitorServer(t *testing.T, run func() MonitorRun, heartbeat string) *httptest.Server {
	t.Helper()
	_, s := newTestServer(t)
	ctx := context.Background()
	if err := s.InitNotifications(); err != nil {
		t.Fatal(err)
	}
	if err := s.BaselineKnownRefs(ctx, "utrecht-rent", "funda", "utrecht", "rent"); err != nil {
		t.Fatal(err)
	}
	if err := s.InitializeWatch(ctx, "utrecht-rent"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	r := model.ListingRef{Source: "funda", ID: "7", URL: "https://example.org/7", City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
	if err := s.UpsertRefs(ctx, []model.ListingRef{r}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "7", URL: r.URL, City: "utrecht", TransactionType: "rent", Price: 1700, LivingArea: 55, FetchedAt: now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	interval := func(string) time.Duration { return time.Hour }
	if err := s.RecordFetchSuccess(ctx, "funda", "7", "available", interval); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "2", "available", interval); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchFailure(ctx, "funda", "2", 404, time.Minute); err != nil {
		t.Fatal(err)
	}
	send := func(provider string, sendErr error) {
		if err := s.QueueJob(ctx, "utrecht-rent", "funda", "1", provider, 0, "new_match", "0"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ClaimJob(ctx, "utrecht-rent", "funda", "1", provider, 0, "new_match", "0"); err != nil {
			t.Fatal(err)
		}
		if err := s.CompleteJob(ctx, "utrecht-rent", "funda", "1", provider, 0, "new_match", "0", sendErr); err != nil {
			t.Fatal(err)
		}
	}
	send("tg", nil)
	// An error stored before send errors dropped their URL.
	send("hook", errors.New(`Post "https://api.telegram.org/bot123:SECRET/sendMessage": timeout`))

	cfgPath := filepath.Join(t.TempDir(), "monitor.yaml")
	cfg := `providers:
  tg: {type: telegram, token_env: TG_TOKEN, chat_id_env: TG_CHAT}
  hook: {type: webhook, url_env: HOOK_URL}
watches:
  - {name: utrecht-rent, source: funda, cities: [utrecht], category: rent, max_price: 2500, notify: [tg, hook]}
  - {name: amsterdam-buy, source: funda, city: amsterdam, category: buy, notify: [tg]}
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := monitor.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(Server{Store: s, Config: &c, ConfigPath: cfgPath, Monitor: run, HeartbeatFile: heartbeat}.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestWatchesWithoutConfig(t *testing.T) {
	ts, _ := newTestServer(t)
	var list WatchList
	get(t, ts, "/api/v1/watches", http.StatusOK, &list)
	if list.Configured || list.Watches == nil || len(list.Watches) != 0 {
		t.Fatalf("watches: %+v", list)
	}
	var body map[string]string
	get(t, ts, "/api/v1/watches/any/matches", http.StatusNotFound, &body)
	var st MonitorStatus
	get(t, ts, "/api/v1/monitor", http.StatusOK, &st)
	if st.Configured || st.InProcess != nil || st.CheckLock.Held {
		t.Fatalf("monitor: %+v", st)
	}
}

func TestListWatches(t *testing.T) {
	ts := newMonitorServer(t, nil, "")
	var list WatchList
	get(t, ts, "/api/v1/watches", http.StatusOK, &list)
	if !list.Configured || len(list.Watches) != 2 {
		t.Fatalf("watches: %+v", list)
	}
	w := list.Watches[0]
	if w.Name != "utrecht-rent" || !w.Initialized || w.MaxPrice != 2500 || len(w.Cities) != 1 ||
		w.Notifications["sent"] != 1 || w.Notifications["failed"] != 1 {
		t.Fatalf("watch: %+v", w)
	}
	if len(w.Notify) != 2 || w.Notify[0] != (ProviderRef{Name: "tg", Type: "telegram"}) {
		t.Fatalf("notify: %+v", w.Notify)
	}
	if list.Watches[1].Initialized || len(list.Watches[1].Notifications) != 0 {
		t.Fatalf("second watch: %+v", list.Watches[1])
	}
}

func TestListWatchesHidesProviderSettings(t *testing.T) {
	ts := newMonitorServer(t, nil, "")
	res, err := http.Get(ts.URL + "/api/v1/watches")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"TG_TOKEN", "TG_CHAT", "HOOK_URL", "token_env"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("response contains %s: %s", leak, b)
		}
	}
}

func TestWatchMatches(t *testing.T) {
	ts := newMonitorServer(t, nil, "")
	var out struct {
		Watch     string     `json:"watch"`
		Items     []MatchRow `json:"items"`
		Truncated bool       `json:"truncated"`
	}
	get(t, ts, "/api/v1/watches/utrecht-rent/matches", http.StatusOK, &out)
	if out.Watch != "utrecht-rent" || out.Truncated || len(out.Items) != 2 {
		t.Fatalf("matches: %+v", out)
	}
	first, second := out.Items[0], out.Items[1]
	if first.ID != "1" || !first.Baseline || first.AppliedAt == "" || first.LastNotified == "" {
		t.Fatalf("funda/1: %+v", first)
	}
	if second.ID != "7" || second.Baseline || second.AppliedAt != "" || second.LastNotified != "" {
		t.Fatalf("funda/7: %+v", second)
	}
	get(t, ts, "/api/v1/watches/amsterdam-buy/matches", http.StatusOK, &out)
	if len(out.Items) != 0 || out.Items == nil {
		t.Fatalf("amsterdam: %+v", out.Items)
	}
	var body map[string]string
	get(t, ts, "/api/v1/watches/nope/matches", http.StatusNotFound, &body)
}

func TestListNotifications(t *testing.T) {
	ts := newMonitorServer(t, nil, "")
	var page NotificationPage
	get(t, ts, "/api/v1/notifications", http.StatusOK, &page)
	if len(page.Items) != 2 || page.NextOffset != nil {
		t.Fatalf("page: %+v", page)
	}
	get(t, ts, "/api/v1/notifications?status=failed", http.StatusOK, &page)
	if len(page.Items) != 1 {
		t.Fatalf("failed: %+v", page)
	}
	j := page.Items[0]
	if j.Provider != "hook" || j.Address != "Street 1" || strings.Contains(j.LastError, "SECRET") || !strings.Contains(j.LastError, "<url>") {
		t.Fatalf("failed job: %+v", j)
	}
	get(t, ts, "/api/v1/notifications?watch=utrecht-rent&limit=1", http.StatusOK, &page)
	if len(page.Items) != 1 || page.NextOffset == nil || *page.NextOffset != 1 {
		t.Fatalf("paged: %+v", page)
	}
	get(t, ts, "/api/v1/notifications?watch=amsterdam-buy", http.StatusOK, &page)
	if page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("empty: %+v", page)
	}
	var body map[string]string
	get(t, ts, "/api/v1/notifications?status=lost", http.StatusBadRequest, &body)
	get(t, ts, "/api/v1/notifications?limit=x", http.StatusBadRequest, &body)
}

func TestMonitorStatus(t *testing.T) {
	heartbeat := filepath.Join(t.TempDir(), "heartbeat")
	beat := time.Date(2026, 12, 11, 10, 0, 0, 123, time.UTC)
	if err := os.WriteFile(heartbeat, []byte(beat.Format(time.RFC3339Nano)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := MonitorRun{Interval: "10m", Notify: true, Cycles: 3, LastError: `sync: Get "https://x.example/secret": 503`}
	ts := newMonitorServer(t, func() MonitorRun { return run }, heartbeat)
	var st MonitorStatus
	get(t, ts, "/api/v1/monitor", http.StatusOK, &st)
	if !st.Configured || st.Watches != 2 || st.Interval != "10m" || st.HeartbeatAt != "2026-12-11T10:00:00Z" {
		t.Fatalf("status: %+v", st)
	}
	if st.InProcess == nil || st.InProcess.Cycles != 3 || strings.Contains(st.InProcess.LastError, "secret") {
		t.Fatalf("in process: %+v", st.InProcess)
	}
}

// TestWatchMatchesCapsAfterSort checks that the match cap keeps the cheapest
// matches across all cities, not the first city's.
func TestWatchMatchesCapsAfterSort(t *testing.T) {
	_, s := newTestServer(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	r := model.ListingRef{Source: "funda", ID: "8", URL: "https://example.org/8", City: "amsterdam", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
	if err := s.UpsertRefs(ctx, []model.ListingRef{r}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertListing(ctx, model.Listing{Source: "funda", ID: "8", URL: r.URL, City: "amsterdam", TransactionType: "rent", Price: 900, LivingArea: 40, FetchedAt: now.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "funda", "8", "available", func(string) time.Duration { return time.Hour }); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "monitor.yaml")
	cfg := "watches:\n  - {name: both, source: funda, cities: [utrecht, amsterdam], category: rent}\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := monitor.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(Server{Store: s, Config: &c, ConfigPath: cfgPath}.Handler())
	t.Cleanup(ts.Close)

	var out WatchMatches
	get(t, ts, "/api/v1/watches/both/matches", http.StatusOK, &out)
	if len(out.Items) != 2 || out.Total != 2 || out.Truncated || out.Items[0].ID != "8" || out.Items[1].ID != "1" {
		t.Fatalf("uncapped matches: %+v", out)
	}

	defer func(n int) { maxMatches = n }(maxMatches)
	maxMatches = 1
	get(t, ts, "/api/v1/watches/both/matches", http.StatusOK, &out)
	if len(out.Items) != 1 || out.Items[0].ID != "8" || out.Total != 2 || !out.Truncated {
		t.Fatalf("capped matches should keep the cheapest across cities: %+v", out)
	}
}
