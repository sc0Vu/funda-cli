package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sc0vu/funda-cli/internal/store"
)

type fakeActions struct {
	calls     []string
	confirmed *bool
}

func (f *fakeActions) Apply(_ context.Context, source, id string) (ApplyStarted, error) {
	f.calls = append(f.calls, "apply "+source+"/"+id)
	if id == "chrome" {
		return ApplyStarted{}, ErrBrowserBusy
	}
	if id == "busy" {
		return ApplyStarted{}, errors.New("apply's Chrome window is in use")
	}
	return ApplyStarted{Source: source, ID: id, Target: "https://example.org/form", Message: "hi"}, nil
}

func (f *fakeActions) FinishApply(_ context.Context, source, id string, sent bool) (map[string]int, error) {
	f.calls = append(f.calls, "finish "+source+"/"+id)
	if sent {
		return map[string]int{"example.org": 2}, nil
	}
	return nil, nil
}

func (f *fakeActions) Applications(context.Context) ([]store.Application, []ApplyLimit, error) {
	return []store.Application{{Source: "mvgm", ListingID: "3"}}, []ApplyLimit{{Source: "mvgm", Max: 5}}, nil
}

func (f *fakeActions) Forget(_ context.Context, source, id string) error {
	f.calls = append(f.calls, "forget "+source+"/"+id)
	return nil
}

func (f *fakeActions) PrepareWithdraw(_ context.Context, source, id string, force bool) (string, string, error) {
	f.calls = append(f.calls, "prepare "+source+"/"+id)
	if id == "draw" && !force {
		return "", "", errors.New("mvgm: \"x\" is still in a viewing draw; keep it, or use --force")
	}
	return "tok", "Remove your interest in X", nil
}

func (f *fakeActions) ConfirmWithdraw(_ context.Context, token string, ok bool) error {
	if token != "tok" {
		return ErrUnknownToken
	}
	f.confirmed = &ok
	return nil
}

func (f *fakeActions) AutoApply(_ context.Context, source, id string, dryRun bool) (AutoApplied, error) {
	f.calls = append(f.calls, "auto "+source+"/"+id)
	return AutoApplied{Sent: !dryRun, DryRun: dryRun}, nil
}

func actionServer(t *testing.T) (*httptest.Server, *fakeActions) {
	t.Helper()
	ts, s := newTestServer(t)
	ts.Close()
	f := &fakeActions{}
	srv := httptest.NewServer(Server{Store: s, Actions: f}.Handler())
	t.Cleanup(srv.Close)
	return srv, f
}

func send(t *testing.T, ts *httptest.Server, method, path, body string, headers map[string]string, wantStatus int, out any) {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != wantStatus {
		t.Fatalf("%s %s: status %d, want %d", method, path, res.StatusCode, wantStatus)
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
}

var ok = map[string]string{actionHeader: "1"}

func TestActionsRefuseCrossSite(t *testing.T) {
	ts, f := actionServer(t)
	send(t, ts, "POST", "/api/v1/apply/mvgm/3", "", nil, http.StatusForbidden, nil)
	send(t, ts, "POST", "/api/v1/apply/mvgm/3", "", map[string]string{actionHeader: "1", "Origin": "https://evil.example"}, http.StatusForbidden, nil)
	send(t, ts, "DELETE", "/api/v1/applications/mvgm/3", "", nil, http.StatusForbidden, nil)
	if len(f.calls) != 0 {
		t.Fatalf("cross-site requests reached actions: %v", f.calls)
	}
	host := strings.TrimPrefix(ts.URL, "http://")
	send(t, ts, "POST", "/api/v1/apply/mvgm/3", "", map[string]string{actionHeader: "1", "Origin": "http://" + host}, http.StatusOK, nil)
}

func TestApplyFlow(t *testing.T) {
	ts, f := actionServer(t)
	var started ApplyStarted
	send(t, ts, "POST", "/api/v1/apply/mvgm/3", "", ok, http.StatusOK, &started)
	if started.Target != "https://example.org/form" {
		t.Errorf("started: %+v", started)
	}
	send(t, ts, "POST", "/api/v1/apply/mvgm/busy", "", ok, http.StatusConflict, nil)
	var busyErr struct{ Error string }
	send(t, ts, "POST", "/api/v1/apply/mvgm/chrome", "", ok, http.StatusConflict, &busyErr)
	if !strings.Contains(busyErr.Error, "already open") {
		t.Errorf("busy error: %q", busyErr.Error)
	}
	var fin struct {
		Recorded bool           `json:"recorded"`
		Saved    map[string]int `json:"saved_fields"`
	}
	send(t, ts, "POST", "/api/v1/apply/mvgm/3/finish", `{"sent":true}`, ok, http.StatusOK, &fin)
	if !fin.Recorded || fin.Saved["example.org"] != 2 {
		t.Errorf("finish: %+v", fin)
	}
	send(t, ts, "POST", "/api/v1/apply/mvgm/3/finish", `nope`, ok, http.StatusBadRequest, nil)
	var apps struct {
		Items     []store.Application `json:"items"`
		Limits    []ApplyLimit        `json:"limits"`
		Available bool                `json:"available"`
	}
	get(t, ts, "/api/v1/applications", http.StatusOK, &apps)
	if !apps.Available || len(apps.Items) != 1 || apps.Limits[0].Max != 5 {
		t.Errorf("applications: %+v", apps)
	}
	send(t, ts, "DELETE", "/api/v1/applications/mvgm/3", "", ok, http.StatusOK, nil)
	var auto AutoApplied
	send(t, ts, "POST", "/api/v1/apply/mvgm/3/auto", `{"dry_run":true}`, ok, http.StatusOK, &auto)
	if auto.Sent || !auto.DryRun || auto.Removed == nil {
		t.Errorf("auto: %+v", auto)
	}
	send(t, ts, "POST", "/api/v1/apply/mvgm/3/auto", "", nil, http.StatusForbidden, nil)
	if strings.Join(f.calls, ";") != "apply mvgm/3;apply mvgm/busy;apply mvgm/chrome;finish mvgm/3;forget mvgm/3;auto mvgm/3" {
		t.Errorf("calls: %v", f.calls)
	}
}

func TestWithdrawFlow(t *testing.T) {
	ts, f := actionServer(t)
	var prep struct{ Token, Description string }
	send(t, ts, "POST", "/api/v1/applications/mvgm/3/withdraw", "", ok, http.StatusOK, &prep)
	if prep.Token != "tok" || prep.Description != "Remove your interest in X" {
		t.Fatalf("prepare: %+v", prep)
	}
	send(t, ts, "POST", "/api/v1/applications/mvgm/draw/withdraw", "", ok, http.StatusConflict, nil)
	send(t, ts, "POST", "/api/v1/applications/mvgm/draw/withdraw", `{"force":true}`, ok, http.StatusOK, nil)
	send(t, ts, "POST", "/api/v1/withdrawals/nope", `{"confirm":true}`, ok, http.StatusNotFound, nil)
	send(t, ts, "POST", "/api/v1/withdrawals/tok", `{"confirm":true}`, ok, http.StatusOK, nil)
	if f.confirmed == nil || !*f.confirmed {
		t.Error("confirm not passed on")
	}
}

func TestApplicationsWithoutActions(t *testing.T) {
	ts, _ := newTestServer(t)
	var apps struct {
		Available bool `json:"available"`
	}
	get(t, ts, "/api/v1/applications", http.StatusOK, &apps)
	if apps.Available {
		t.Error("available without actions")
	}
	send(t, ts, "POST", "/api/v1/apply/mvgm/3", "", ok, http.StatusServiceUnavailable, nil)
}
