package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/sc0vu/funda-cli/internal/app"
	"github.com/sc0vu/funda-cli/internal/logging"
)

// version is set at release build time with -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

func main() {
	args, level, format, err := parseGlobalFlags(os.Args[1:], os.Getenv("FUNDA_LOG_LEVEL"), os.Getenv("FUNDA_LOG_FORMAT"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	logger, err := logging.New(os.Stderr, level, format)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	slog.SetDefault(logger)

	if len(args) > 0 && (args[0] == "version" || args[0] == "--version") {
		fmt.Println("funda", version)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = logging.WithLogger(ctx, logger)
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigs
		logger.Warn("interrupt received, stopping; press Ctrl+C again to force quit")
		cancel()
		// A second signal force-quits if shutdown hangs. The check lock is
		// then left to expire.
		<-sigs
		logger.Warn("forced quit")
		os.Exit(130)
	}()

	dbPath := os.Getenv("FUNDA_DB")
	if dbPath == "" {
		dbPath = "funda.db"
	}

	if len(args) > 0 && args[0] == "health" {
		if err := runHealth(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "unhealthy:", err)
			os.Exit(1)
		}
		return
	}

	if os.Getenv("FUNDA_ENABLE_HTTP_HEALTH") == "1" && len(args) > 0 && args[0] == "watch" && (len(args) == 1 || args[1] != "list") {
		if err := startHealthServer(ctx, dbPath); err != nil {
			logging.For(ctx, logging.ComponentMonitor).Error("health server failed to start", "err", err)
			os.Exit(1)
		}
	}

	if err := (app.App{DBPath: dbPath}).Run(ctx, args); err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			logger.Warn("interrupted")
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// parseGlobalFlags strips leading --log-level and --log-format options
// (either "--flag value" or "--flag=value") placed before the command.
// Flag values override the environment defaults passed in.
func parseGlobalFlags(args []string, level, format string) ([]string, string, string, error) {
	for len(args) > 0 && strings.HasPrefix(args[0], "--log-") {
		name, value, hasValue := strings.Cut(args[0], "=")
		if !hasValue {
			if len(args) < 2 {
				return nil, "", "", fmt.Errorf("missing value for %s", name)
			}
			value = args[1]
			args = args[1:]
		}
		args = args[1:]
		switch name {
		case "--log-level":
			level = value
		case "--log-format":
			format = value
		default:
			return nil, "", "", fmt.Errorf("unknown global flag %s (use --log-level or --log-format)", name)
		}
	}
	return args, level, format, nil
}
