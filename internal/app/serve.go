package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/monitor"
	"github.com/sc0vu/funda-cli/internal/store"
)

// defaultServeAddr is localhost only: the server has no authentication.
const defaultServeAddr = "127.0.0.1:8787"

func runServe(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", defaultServeAddr, "address to listen on; the server has no authentication, so keep it on localhost")
	path := fs.String("config", monitor.DefaultPath(), "monitor config for watches (JSON or YAML; default $FUNDA_CONFIG or ./monitor.{json,yaml,yml}); optional unless --watch")
	watch := fs.Bool("watch", false, "also run the monitor loop, like funda watch")
	noNotify := fs.Bool("no-notify", false, "with --watch: fetch and enrich without sending alerts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: funda serve [--addr 127.0.0.1:8787] [--config monitor.yaml] [--watch [--no-notify]]")
	}
	if *noNotify && !*watch {
		return fmt.Errorf("--no-notify needs --watch")
	}
	explicitConfig := false
	fs.Visit(func(f *flag.Flag) { explicitConfig = explicitConfig || f.Name == "config" })
	if os.Getenv("FUNDA_CONFIG") != "" {
		explicitConfig = true
	}
	log := logging.From(ctx)
	srv := api.Server{Store: s, HeartbeatFile: os.Getenv("FUNDA_HEALTH_FILE")}
	// The config is optional: without one, serve shows listings only.
	c, err := monitor.Load(*path)
	switch {
	case err == nil:
		srv.Config, srv.ConfigPath = &c, *path
	case errors.Is(err, os.ErrNotExist) && !explicitConfig && !*watch:
		log.Info("no monitor config found; watches are not shown", "config", *path)
	default:
		return fmt.Errorf("monitor config %s: %w", *path, err)
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	if !isLoopback(ln.Addr()) {
		log.Warn("serving on a non-loopback address without authentication: anyone who can reach it can read your listings", "addr", ln.Addr().String())
	}

	var wg sync.WaitGroup
	if *watch {
		if err := s.InitNotifications(); err != nil {
			ln.Close()
			return err
		}
		rec := &monitorRecorder{run: api.MonitorRun{Interval: c.Interval, Notify: !*noNotify}}
		srv.Monitor = rec.snapshot
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = watchLoop(ctx, s, c, *path, *noNotify, rec)
		}()
	}
	err = serve(ctx, srv, ln, func(url string) { fmt.Printf("serving funda on %s (Ctrl-C to stop)\n", url) })
	// Let a running check finish cancelling so it releases the check lock.
	wg.Wait()
	return err
}

// serve runs srv on ln until ctx is done. started is called with the base
// URL once the listener is ready.
func serve(ctx context.Context, srv api.Server, ln net.Listener, started func(url string)) error {
	server := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		// Requests inherit ctx so handlers log through logging.From.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	errc := make(chan error, 1)
	go func() { errc <- server.Serve(ln) }()
	if started != nil {
		started("http://" + ln.Addr().String())
	}
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}

func isLoopback(a net.Addr) bool {
	tcp, ok := a.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// monitorRecorder tracks the watch loop for GET /api/v1/monitor. A nil
// recorder ignores calls, so funda watch passes nil.
type monitorRecorder struct {
	mu        sync.Mutex
	run       api.MonitorRun
	startedAt time.Time
}

func (r *monitorRecorder) started() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.startedAt = time.Now()
	r.run.CheckRunning = true
	r.run.LastStartedAt = r.startedAt.UTC().Format(time.RFC3339)
	r.run.NextRunAt = ""
}

func (r *monitorRecorder) finished(err error, next time.Time) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	r.run.CheckRunning = false
	r.run.Cycles++
	r.run.LastFinishedAt = now.UTC().Format(time.RFC3339)
	r.run.LastDuration = now.Sub(r.startedAt).Round(time.Millisecond).String()
	r.run.LastError = ""
	if err != nil {
		r.run.LastError = err.Error()
	}
	r.run.NextRunAt = next.UTC().Format(time.RFC3339)
}

func (r *monitorRecorder) snapshot() api.MonitorRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.run
}
