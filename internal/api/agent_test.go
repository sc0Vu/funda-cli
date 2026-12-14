package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sc0vu/funda-cli/internal/store"
)

type fakeQueue struct {
	jobs     []store.AgentJob
	reported map[int64]AgentResult
}

func (q *fakeQueue) Next(context.Context) (store.AgentJob, bool, error) {
	if len(q.jobs) == 0 {
		return store.AgentJob{}, false, nil
	}
	j := q.jobs[0]
	q.jobs = q.jobs[1:]
	return j, true, nil
}

func (q *fakeQueue) Report(_ context.Context, id int64, r AgentResult) error {
	if id != 7 {
		return store.ErrNoAgentJob
	}
	q.reported[id] = r
	return nil
}

func TestAgentEndpoints(t *testing.T) {
	ts, s := newTestServer(t)
	ts.Close()
	q := &fakeQueue{jobs: []store.AgentJob{{ID: 7, Source: "mvgm", ListingID: "3", URL: "https://example.org/3"}}, reported: map[int64]AgentResult{}}
	srv := httptest.NewServer(Server{Store: s, Agents: q, AgentToken: "s3cret"}.Handler())
	defer srv.Close()
	auth := map[string]string{"Authorization": "Bearer s3cret"}

	send(t, srv, "GET", "/api/v1/agent/jobs?wait=0", "", nil, http.StatusUnauthorized, nil)
	send(t, srv, "GET", "/api/v1/agent/jobs?wait=0", "", map[string]string{"Authorization": "Bearer nope"}, http.StatusUnauthorized, nil)
	send(t, srv, "GET", "/api/v1/agent/jobs?wait=99", "", auth, http.StatusBadRequest, nil)
	var job store.AgentJob
	send(t, srv, "GET", "/api/v1/agent/jobs?wait=0", "", auth, http.StatusOK, &job)
	if job.ID != 7 || job.URL != "https://example.org/3" {
		t.Fatalf("job: %+v", job)
	}
	send(t, srv, "GET", "/api/v1/agent/jobs?wait=0", "", auth, http.StatusNoContent, nil)
	send(t, srv, "POST", "/api/v1/agent/jobs/7", `{"status":"maybe"}`, auth, http.StatusBadRequest, nil)
	send(t, srv, "POST", "/api/v1/agent/jobs/8", `{"status":"sent"}`, auth, http.StatusNotFound, nil)
	send(t, srv, "POST", "/api/v1/agent/jobs/7", `{"status":"skipped","error":"popular"}`, auth, http.StatusOK, nil)
	if r := q.reported[7]; r.Status != "skipped" || r.Error != "popular" {
		t.Errorf("reported: %+v", r)
	}

	// Without a token the endpoints are off.
	off := httptest.NewServer(Server{Store: s, Agents: q}.Handler())
	defer off.Close()
	send(t, off, "GET", "/api/v1/agent/jobs?wait=0", "", auth, http.StatusNotFound, nil)
}
