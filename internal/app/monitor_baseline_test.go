package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/sources"
	"github.com/sc0vu/funda-cli/internal/store"
)

// monitorEnv stubs alerts and the automatic-apply browser for checks on
// src, and returns a store and a loader for config YAML.
func monitorEnv(t *testing.T, src sources.Source) (*store.Store, func(string) monitor.Config, *[]string) {
	t.Helper()
	t.Cleanup(sources.Replace(src))
	sent := &[]string{}
	restoreSend := sendNotification
	sendNotification = func(_ context.Context, _ monitor.Provider, msg string) error { *sent = append(*sent, msg); return nil }
	restoreOpen := openAutoBrowser
	openAutoBrowser = func(context.Context) (func(string) error, func(string) (string, error), func(), error) {
		return func(string) error { return nil }, func(string) (string, error) { return "", nil }, func() {}, nil
	}
	t.Cleanup(func() { sendNotification, openAutoBrowser = restoreSend, restoreOpen })
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	load := func(yaml string) monitor.Config {
		t.Helper()
		path := filepath.Join(dir, "monitor.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
			t.Fatal(err)
		}
		c, err := monitor.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return s, load, sent
}

// A listing known before a watch's first scan stays quiet in every later
// cycle (notify_existing false), and alerts once it comes back on the
// market.
func TestBaselineSuppressedAfterFirstCycle(t *testing.T) {
	src := &autoSource{fakeSource: &fakeSource{key: "fakebaseline", cityScoped: true}}
	s, load, sent := monitorEnv(t, src)
	ctx := context.Background()
	// Another watch has already discovered and fetched the listing.
	seed := load("providers:\n  tg: {type: telegram}\nwatches:\n  - {name: seed, source: fakebaseline, city: utrecht, category: rent, notify: [tg]}\n")
	if err := checkCycle(ctx, s, seed, true); err != nil {
		t.Fatal(err)
	}
	c := load("providers:\n  tg: {type: telegram}\nwatches:\n  - {name: w, source: fakebaseline, city: utrecht, category: rent, notify: [tg], auto_apply: true}\n")
	for i := 0; i < 3; i++ {
		if err := checkCycle(ctx, s, c, false); err != nil {
			t.Fatal(err)
		}
	}
	if len(*sent) != 0 || len(src.calls) != 0 {
		t.Fatalf("baseline listing alerted %q, applied %v", *sent, src.calls)
	}
	// Rented, then back: a new generation alerts.
	interval := func(string) time.Duration { return time.Nanosecond }
	if err := s.RecordFetchSuccess(ctx, "fakebaseline", "utrecht-1", "verhuurd", interval); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFetchSuccess(ctx, "fakebaseline", "utrecht-1", "available", interval); err != nil {
		t.Fatal(err)
	}
	if err := checkCycle(ctx, s, c, false); err != nil {
		t.Fatal(err)
	}
	if len(src.calls) != 1 {
		t.Fatalf("reopened baseline listing: applied %v, alerts %q", src.calls, *sent)
	}
}
