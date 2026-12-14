package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/apply"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/store"
)

// runDesktopApp is `funda app`: the web UI in its own Chrome app window.
// It reuses a funda server already listening on --addr, or starts one in
// this process (like funda serve), and keeps it until the window's Chrome
// quits. The window uses its own Chrome profile (app-profile), never
// apply's, so Apply in Chrome and agents can still start theirs.
func runDesktopApp(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	path := fs.String("config", monitor.DefaultPath(), "monitor config path (JSON or YAML)")
	addr := fs.String("addr", defaultServeAddr, "address of the local server")
	watch := fs.Bool("watch", false, "also run the monitor loop in the server this starts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := logging.From(ctx)
	url := "http://" + *addr
	chrome, err := findChrome()
	if err != nil {
		return err
	}
	profile, err := appProfileDir()
	if err != nil {
		return err
	}
	if isFundaServer(ctx, url) {
		log.Info("using the funda server already running", "url", url)
		return openAppWindow(chrome, profile, url).Start()
	}

	srvCtx, stop := context.WithCancel(ctx)
	defer stop()
	serveArgs := []string{"--addr", *addr}
	explicit := false
	fs.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "config" })
	if _, err := os.Stat(*path); explicit || err == nil {
		serveArgs = append(serveArgs, "--config", *path) // without one, the UI shows listings only
	}
	if *watch {
		serveArgs = append(serveArgs, "--watch")
	}
	errc := make(chan error, 1)
	go func() { errc <- runServe(srvCtx, s, serveArgs) }()
	deadline := time.Now().Add(15 * time.Second)
	for !isFundaServer(ctx, url) {
		select {
		case err := <-errc:
			return err
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return errors.New("app: the server did not start")
		}
	}
	cmd := openAppWindow(chrome, profile, url)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("app: start Chrome: %w", err)
	}
	go func() { _ = cmd.Wait() }() // reap; the profile lock tells when Chrome quits
	log.Info("funda app open; quit its Chrome window to stop the server", "url", url)
	waitProfileReleased(ctx, profile, 10*time.Second, 3*time.Second)
	stop()
	return <-errc
}

// openAppWindow builds the Chrome command for an app window on url.
func openAppWindow(chrome, profile, url string) *exec.Cmd {
	return exec.Command(chrome, "--app="+url, "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check")
}

// waitProfileReleased returns when Chrome no longer holds profile (its
// SingletonLock is gone) or ctx ends. It waits grace first, so Chrome has
// time to create the lock.
func waitProfileReleased(ctx context.Context, profile string, grace, every time.Duration) {
	lock := filepath.Join(profile, "SingletonLock")
	wait := grace
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if !profileLocked(lock) {
			return
		}
		wait = every
	}
}

// profileLocked reports whether Chrome holds the profile: its
// SingletonLock exists and, on macOS and Linux where it is a symlink to
// "<host>-<pid>", that process is alive (a crash leaves the link behind).
func profileLocked(lock string) bool {
	target, err := os.Readlink(lock)
	if err != nil {
		_, statErr := os.Lstat(lock)
		return statErr == nil // not a symlink (Windows): trust the file
	}
	i := strings.LastIndex(target, "-")
	pid, err := strconv.Atoi(target[i+1:])
	if i < 0 || err != nil || pid <= 0 {
		return true
	}
	return processAlive(pid)
}

// isFundaServer reports whether a funda server answers at url.
func isFundaServer(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/v1/sources", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var sources []struct {
		Key string `json:"key"`
	}
	return res.StatusCode == http.StatusOK && json.NewDecoder(res.Body).Decode(&sources) == nil && len(sources) > 0
}

// appProfileDir is the app window's Chrome profile, next to apply's.
func appProfileDir() (string, error) {
	p, err := apply.ProfileDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(filepath.Dir(p), "app-profile")
	return dir, os.MkdirAll(dir, 0o700)
}

// findChrome returns a Chrome, Chromium or Edge executable: $FUNDA_CHROME,
// then the usual install places for this OS.
func findChrome() (string, error) {
	if p := os.Getenv("FUNDA_CHROME"); p != "" {
		return p, nil
	}
	var paths, names []string
	switch runtime.GOOS {
	case "darwin":
		for _, app := range []string{"Google Chrome", "Chromium", "Microsoft Edge", "Brave Browser"} {
			paths = append(paths, "/Applications/"+app+".app/Contents/MacOS/"+app)
			if home, err := os.UserHomeDir(); err == nil {
				paths = append(paths, home+"/Applications/"+app+".app/Contents/MacOS/"+app)
			}
		}
	case "windows":
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if base != "" {
				paths = append(paths, base+`\Google\Chrome\Application\chrome.exe`, base+`\Microsoft\Edge\Application\msedge.exe`)
			}
		}
	default:
		names = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", errors.New("app: Chrome, Chromium or Edge not found; set FUNDA_CHROME to its executable")
}
