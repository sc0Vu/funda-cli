package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsFundaServer(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/sources" {
			_, _ = w.Write([]byte(`[{"key":"funda"}]`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ok.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("hello")) }))
	defer other.Close()
	ctx := context.Background()
	if !isFundaServer(ctx, ok.URL) {
		t.Error("funda server not recognized")
	}
	if isFundaServer(ctx, other.URL) || isFundaServer(ctx, "http://127.0.0.1:1") {
		t.Error("something else taken for a funda server")
	}
}

func TestWaitProfileReleased(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "SingletonLock")
	if err := os.Symlink(fmt.Sprintf("host-%d", os.Getpid()), lock); err != nil { // Chrome's lock: symlink to host-pid
		t.Fatal(err)
	}
	go func() { time.Sleep(150 * time.Millisecond); os.Remove(lock) }()
	done := make(chan struct{})
	go func() {
		waitProfileReleased(context.Background(), dir, 10*time.Millisecond, 20*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("did not notice the released profile")
	}
	// No lock at all (Chrome never started): returns after the grace.
	start := time.Now()
	waitProfileReleased(context.Background(), t.TempDir(), 30*time.Millisecond, time.Hour)
	if time.Since(start) > time.Second {
		t.Error("waited for a lock that never existed")
	}
}

// A lock left by a dead Chrome does not count.
func TestProfileLockedStale(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "SingletonLock")
	if err := os.Symlink("host-999999999", lock); err != nil {
		t.Fatal(err)
	}
	if profileLocked(lock) {
		t.Error("stale lock counted")
	}
	if profileLocked(filepath.Join(dir, "missing")) {
		t.Error("missing lock counted")
	}
}

func TestOpenAppWindowArgs(t *testing.T) {
	cmd := openAppWindow("/chrome", "/p/app-profile", "http://127.0.0.1:8787")
	want := []string{"/chrome", "--app=http://127.0.0.1:8787", "--user-data-dir=/p/app-profile", "--no-first-run", "--no-default-browser-check"}
	if len(cmd.Args) != len(want) {
		t.Fatalf("args %q", cmd.Args)
	}
	for i := range want {
		if cmd.Args[i] != want[i] {
			t.Errorf("arg %d: %q, want %q", i, cmd.Args[i], want[i])
		}
	}
}

func TestFindChromeOverride(t *testing.T) {
	t.Setenv("FUNDA_CHROME", "/opt/chrome")
	if p, err := findChrome(); err != nil || p != "/opt/chrome" {
		t.Errorf("got %q %v", p, err)
	}
}
