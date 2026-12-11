package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/sc0vu/funda-cli/internal/api"
	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/store"
)

// defaultServeAddr is localhost only: the server has no authentication.
const defaultServeAddr = "127.0.0.1:8787"

func runServe(ctx context.Context, s *store.Store, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", defaultServeAddr, "address to listen on; the server has no authentication, so keep it on localhost")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: funda serve [--addr 127.0.0.1:8787]")
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	log := logging.From(ctx)
	if !isLoopback(ln.Addr()) {
		log.Warn("serving on a non-loopback address without authentication: anyone who can reach it can read your listings", "addr", ln.Addr().String())
	}
	return serve(ctx, s, ln, func(url string) { fmt.Printf("serving funda on %s (Ctrl-C to stop)\n", url) })
}

// serve runs the API and UI on ln until ctx is done. started is called with
// the base URL once the listener is ready.
func serve(ctx context.Context, s *store.Store, ln net.Listener, started func(url string)) error {
	server := &http.Server{
		Handler:           api.Server{Store: s}.Handler(),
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
