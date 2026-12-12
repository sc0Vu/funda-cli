package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

// levelRecorder is a logging.Logger that records the level of each call.
type levelRecorder struct{ levels []string }

func (r *levelRecorder) Debug(string, ...any) { r.levels = append(r.levels, "debug") }
func (r *levelRecorder) Info(string, ...any)  { r.levels = append(r.levels, "info") }
func (r *levelRecorder) Warn(string, ...any)  { r.levels = append(r.levels, "warn") }
func (r *levelRecorder) Error(string, ...any) { r.levels = append(r.levels, "error") }

func TestLogFetchFailureLevel(t *testing.T) {
	cases := map[int]string{
		http.StatusNotFound:            "info",
		http.StatusGone:                "info",
		http.StatusTooManyRequests:     "warn",
		http.StatusInternalServerError: "warn",
		0:                              "warn", // timeout or network error
	}
	for code, want := range cases {
		r := &levelRecorder{}
		logFetchFailure(r, code)("listing fetch failed")
		if len(r.levels) != 1 || r.levels[0] != want {
			t.Errorf("code %d: levels %v, want [%s]", code, r.levels, want)
		}
	}
}

func TestLogCheckErrLevel(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"success", nil, nil},
		{"lock held", errCheckRunning, []string{"warn"}},
		{"lock held wrapped", fmt.Errorf("check: %w", errCheckRunning), []string{"warn"}},
		{"interrupted", fmt.Errorf("check: %w", context.Canceled), nil},
		{"other failure", errors.New("sync funda|rent: boom"), []string{"error"}},
	}
	for _, c := range cases {
		r := &levelRecorder{}
		logCheckErr(r, c.err)
		if fmt.Sprint(r.levels) != fmt.Sprint(c.want) {
			t.Errorf("%s: levels %v, want %v", c.name, r.levels, c.want)
		}
	}
}
