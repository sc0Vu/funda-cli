package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// autoSource is a fakeSource that supports automatic applications.
type autoSource struct {
	*fakeSource
	removed []string
	err     error
	calls   []string
}

func (a *autoSource) AutoApply(_ context.Context, _ model.Applicant, listing string, dryRun bool, _ time.Duration, _ func(string) error,
	_ func(string) (string, error), _ func(string, ...any)) ([]string, bool, error) {
	a.calls = append(a.calls, listing)
	if a.err != nil {
		return a.removed, false, a.err
	}
	return a.removed, !dryRun, nil
}

// autoCheck runs check cycles for one auto_apply watch on src, capturing
// the alerts instead of sending them.
func autoCheck(t *testing.T, src *autoSource, noNotify bool, cycles int) (*store.Store, []string) {
	t.Helper()
	t.Cleanup(sources.Replace(src))
	var sent []string
	restoreSend := sendNotification
	sendNotification = func(_ context.Context, _ monitor.Provider, msg string) error { sent = append(sent, msg); return nil }
	restoreOpen := openAutoBrowser
	openAutoBrowser = func(context.Context) (func(string) error, func(string) (string, error), func(), error) {
		return func(string) error { return nil }, func(string) (string, error) { return "", nil }, func() {}, nil
	}
	t.Cleanup(func() { sendNotification, openAutoBrowser = restoreSend, restoreOpen })

	dir := t.TempDir()
	path := filepath.Join(dir, "monitor.yaml")
	cfg := "providers:\n  tg: {type: telegram}\nwatches:\n  - {name: w, source: " + src.key + ", city: utrecht, category: rent, notify: [tg], auto_apply: true}\n"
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
	for i := 0; i < cycles; i++ {
		if err := checkCycle(context.Background(), s, c, noNotify); err != nil {
			t.Fatal(err)
		}
	}
	return s, sent
}

func TestMonitorAutoApplySuccess(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeauto", cityScoped: true}, removed: []string{"old"}}
	s, sent := autoCheck(t, src, false, 2)
	if len(src.calls) != 1 || src.calls[0] != "https://example.org/utrecht" {
		t.Fatalf("auto-apply calls: %v", src.calls)
	}
	// One alert, replacing "New match"; the second cycle sends nothing
	// because the listing is now applied.
	if len(sent) != 1 {
		t.Fatalf("sent %d alerts, want 1: %q", len(sent), sent)
	}
	if !strings.Contains(sent[0], "Applied automatically") || strings.Contains(sent[0], "New match") ||
		!strings.Contains(sent[0], "Removed 1 request(s) on fakeauto") {
		t.Errorf("alert: %q", sent[0])
	}
	if at, err := s.AppliedAt(context.Background(), "fakeauto", "utrecht-1"); err != nil || at == "" {
		t.Errorf("application not recorded: %q %v", at, err)
	}
}

func TestMonitorAutoApplyFailure(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeautofail", cityScoped: true}, err: errors.New("mvgm: 5 viewing requests are open")}
	s, sent := autoCheck(t, src, false, 2)
	// The failed attempt waits for its backoff, so the second cycle
	// neither retries nor alerts again.
	if len(src.calls) != 1 {
		t.Fatalf("auto-apply calls: %v", src.calls)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "New match") ||
		!strings.Contains(sent[0], "⚠️ Automatic application failed: mvgm: 5 viewing requests are open") {
		t.Fatalf("alerts: %q", sent)
	}
	if at, _ := s.AppliedAt(context.Background(), "fakeautofail", "utrecht-1"); at != "" {
		t.Error("failed application recorded")
	}
}

func TestMonitorAutoApplyOffWithNoNotify(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeautoquiet", cityScoped: true}}
	if _, sent := autoCheck(t, src, true, 1); len(src.calls) != 0 || len(sent) != 0 {
		t.Errorf("--no-notify: calls %v, alerts %q", src.calls, sent)
	}
}

type permanentErr struct{}

func (permanentErr) Error() string   { return "mvgm: skipped, too many viewing requests" }
func (permanentErr) Permanent() bool { return true }

// A permanent outcome (popular, refused, ...) is skipped for good: one
// attempt, a "Not applied automatically" line, no retry even when due.
func TestMonitorAutoApplySkipsPermanent(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakeautoskip", cityScoped: true}, err: permanentErr{}}
	s, sent := autoCheck(t, src, false, 1)
	if len(sent) != 1 || !strings.Contains(sent[0], "⏭ Not applied automatically: mvgm: skipped, too many viewing requests") || strings.Contains(sent[0], "failed") {
		t.Fatalf("alerts: %q", sent)
	}
	ctx := context.Background()
	claimed, err := s.ClaimJob(ctx, "w", "fakeautoskip", "utrecht-1", autoApplyJob, 0, "auto_apply", "0")
	if err != nil || claimed {
		t.Errorf("skipped job claimable: %v %v", claimed, err)
	}
	page, err := s.NotificationJobs(ctx, store.NotificationQuery{Status: "skipped", Limit: 10})
	if err != nil || len(page) != 1 || page[0].Provider != autoApplyJob {
		t.Errorf("skipped jobs: %+v %v", page, err)
	}
}

func TestGaveUpNote(t *testing.T) {
	if got := gaveUpNote(5, "mvgm: form changed"); !strings.Contains(got, "after 5 tries: mvgm: form changed") || !strings.Contains(got, "Apply yourself") {
		t.Errorf("note: %q", got)
	}
}
