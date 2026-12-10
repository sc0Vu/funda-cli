// Package logging configures the structured logger used across funda-cli.
//
// Logs go to stderr so command output on stdout (tables, JSON) stays clean.
// The logger travels in the context: commands call From(ctx) instead of
// using a global, and libraries such as internal/client log HTTP requests at
// debug level the same way.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Logger is the logging interface used by funda-cli. *slog.Logger satisfies
// it; tests or embedders can supply their own implementation via Wrap.
type Logger interface {
	Debug(msg string, args ...any)
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

// ParseLevel accepts debug, info, warn (or warning) and error, any case.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("invalid log level %q (use debug, info, warn or error)", s)
}

// Components that can get their own level, e.g. "info,client=debug".
const (
	ComponentClient  = "client"  // HTTP requests
	ComponentSync    = "sync"    // sync and enrich
	ComponentMonitor = "monitor" // check and watch cycles, notifications, health server
)

var components = []string{ComponentClient, ComponentSync, ComponentMonitor}

// componentKey is the log attribute naming a record's component.
const componentKey = "component"

// Levels is a default level plus optional per-component overrides.
type Levels struct {
	Default    slog.Level
	Components map[string]slog.Level
}

// For returns the level for component, or the default.
func (l Levels) For(component string) slog.Level {
	if v, ok := l.Components[component]; ok {
		return v
	}
	return l.Default
}

func (l Levels) min() slog.Level {
	m := l.Default
	for _, v := range l.Components {
		m = min(m, v)
	}
	return m
}

// ParseLevels parses a comma-separated level spec: an optional default level
// and component=level overrides, e.g. "warn,monitor=info,client=debug".
// A plain level such as "info" sets the default only.
func ParseLevels(s string) (Levels, error) {
	out := Levels{Default: slog.LevelInfo}
	if strings.TrimSpace(s) == "" {
		return out, nil
	}
	seenDefault := false
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return Levels{}, fmt.Errorf("invalid log level %q: empty entry", s)
		}
		name, value, isComponent := strings.Cut(part, "=")
		if !isComponent {
			if seenDefault {
				return Levels{}, fmt.Errorf("invalid log level %q: more than one default level", s)
			}
			l, err := ParseLevel(part)
			if err != nil {
				return Levels{}, err
			}
			out.Default, seenDefault = l, true
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if !validComponent(name) {
			return Levels{}, fmt.Errorf("unknown log component %q (use %s)", name, strings.Join(components, ", "))
		}
		if strings.TrimSpace(value) == "" {
			return Levels{}, fmt.Errorf("missing level for log component %q", name)
		}
		l, err := ParseLevel(value)
		if err != nil {
			return Levels{}, err
		}
		if out.Components == nil {
			out.Components = map[string]slog.Level{}
		}
		out.Components[name] = l
	}
	return out, nil
}

func validComponent(name string) bool {
	for _, c := range components {
		if c == name {
			return true
		}
	}
	return false
}

// New returns a logger writing to w at the given level spec (see
// ParseLevels). format is "text" (default) or "json".
func New(w io.Writer, level, format string) (*slog.Logger, error) {
	levels, err := ParseLevels(level)
	if err != nil {
		return nil, err
	}
	opts := &slog.HandlerOptions{Level: levels.min()}
	var h slog.Handler
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		h = slog.NewTextHandler(w, opts)
	case "json":
		h = slog.NewJSONHandler(w, opts)
	default:
		return nil, fmt.Errorf("invalid log format %q (use text or json)", format)
	}
	return slog.New(&componentHandler{inner: h, levels: levels, level: levels.Default}), nil
}

// componentHandler filters records by the level of the component named in
// the logger's attributes (set with For), falling back to the default level.
type componentHandler struct {
	inner  slog.Handler
	levels Levels
	level  slog.Level
}

func (h *componentHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *componentHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.inner.Handle(ctx, r)
}

func (h *componentHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	level := h.level
	for _, a := range attrs {
		if a.Key == componentKey {
			level = h.levels.For(a.Value.String())
		}
	}
	return &componentHandler{inner: h.inner.WithAttrs(attrs), levels: h.levels, level: level}
}

func (h *componentHandler) WithGroup(name string) slog.Handler {
	return &componentHandler{inner: h.inner.WithGroup(name), levels: h.levels, level: h.level}
}

// Discard returns a logger that drops everything.
func Discard() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError + 1}))
}

type ctxKey struct{}

// WithLogger returns a context carrying l.
func WithLogger(ctx context.Context, l Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// From returns the logger stored in ctx, or slog.Default().
func From(ctx context.Context) Logger {
	if l, ok := ctx.Value(ctxKey{}).(Logger); ok && l != nil {
		return l
	}
	return slog.Default()
}

// For returns the logger stored in ctx tagged with component, so its records
// follow that component's level. Loggers other than *slog.Logger are
// returned unchanged.
func For(ctx context.Context, component string) Logger {
	l := From(ctx)
	if sl, ok := l.(*slog.Logger); ok {
		return sl.With(componentKey, component)
	}
	return l
}
