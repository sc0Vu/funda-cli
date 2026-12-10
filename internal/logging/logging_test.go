package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestParseLevel(t *testing.T) {
	cases := map[string]slog.Level{"debug": slog.LevelDebug, "INFO": slog.LevelInfo, "": slog.LevelInfo, "warn": slog.LevelWarn, "Warning": slog.LevelWarn, "error": slog.LevelError}
	for in, want := range cases {
		got, err := ParseLevel(in)
		if err != nil || got != want {
			t.Errorf("ParseLevel(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseLevel("verbose"); err == nil {
		t.Error("expected error")
	}
}

func TestLevelsFilter(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(&buf, "warn", "text")
	if err != nil {
		t.Fatal(err)
	}
	l.Debug("d")
	l.Info("i")
	l.Warn("w")
	l.Error("e")
	out := buf.String()
	if strings.Contains(out, "msg=d") || strings.Contains(out, "msg=i") || !strings.Contains(out, "msg=w") || !strings.Contains(out, "msg=e") {
		t.Fatalf("unexpected output %q", out)
	}
}

func TestJSONAndContext(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(&buf, "debug", "json")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithLogger(context.Background(), l)
	From(ctx).Debug("hello", "watch", "areas-rent")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("not JSON: %q", buf.String())
	}
	if rec["level"] != "DEBUG" || rec["msg"] != "hello" || rec["watch"] != "areas-rent" {
		t.Fatalf("record %v", rec)
	}
	if From(context.Background()) == nil {
		t.Fatal("default logger must not be nil")
	}
	if _, err := New(&buf, "info", "xml"); err == nil {
		t.Fatal("expected format error")
	}
}

func TestParseLevels(t *testing.T) {
	l, err := ParseLevels("warn, Client=debug,monitor=info")
	if err != nil {
		t.Fatal(err)
	}
	if l.Default != slog.LevelWarn || l.For(ComponentClient) != slog.LevelDebug || l.For(ComponentMonitor) != slog.LevelInfo || l.For(ComponentSync) != slog.LevelWarn {
		t.Fatalf("levels %+v", l)
	}
	l, err = ParseLevels("client=debug")
	if err != nil || l.Default != slog.LevelInfo || l.For(ComponentClient) != slog.LevelDebug {
		t.Fatalf("component-only spec: %+v, %v", l, err)
	}
	if l, err := ParseLevels(""); err != nil || l.Default != slog.LevelInfo {
		t.Fatalf("empty spec: %+v, %v", l, err)
	}
	for _, bad := range []string{"info,warn", "http=debug", "client=", "client=loud", "info,,client=debug", "verbose"} {
		if _, err := ParseLevels(bad); err == nil {
			t.Errorf("ParseLevels(%q): expected error", bad)
		}
	}
}

func TestComponentLevels(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(&buf, "warn,client=debug", "text")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithLogger(context.Background(), l)
	For(ctx, ComponentClient).Debug("c-debug")
	For(ctx, ComponentMonitor).Info("m-info")
	For(ctx, ComponentMonitor).Warn("m-warn")
	From(ctx).Info("plain-info")
	From(ctx).Error("plain-error")
	out := buf.String()
	for _, want := range []string{"msg=c-debug component=client", "msg=m-warn component=monitor", "msg=plain-error"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	for _, unwanted := range []string{"m-info", "plain-info"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("unexpected %q in %q", unwanted, out)
		}
	}
}
