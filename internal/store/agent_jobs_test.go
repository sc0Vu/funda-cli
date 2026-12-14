package store

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestAgentJobQueue(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if isNew, err := s.EnqueueJob(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0"); err != nil || !isNew {
		t.Fatalf("enqueue: %v %v", isNew, err)
	}
	if isNew, _ := s.EnqueueJob(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0"); isNew {
		t.Error("second enqueue reported new")
	}
	// Other providers' jobs are not agent jobs.
	_, _ = s.EnqueueJob(ctx, "w", "mvgm", "1", "tg", 0, "new_match", "0")

	job, ok, err := s.ClaimAgentJob(ctx, time.Hour)
	if err != nil || !ok || job.Source != "mvgm" || job.ListingID != "1" {
		t.Fatalf("claim: %+v %v %v", job, ok, err)
	}
	if _, ok, _ := s.ClaimAgentJob(ctx, time.Hour); ok {
		t.Error("leased job claimed twice")
	}
	if got, err := s.AgentJobByID(ctx, job.ID); err != nil || got.Watch != "w" {
		t.Errorf("by id: %+v %v", got, err)
	}
	// An expired lease is handed out again.
	if _, err := s.db.Exec(`UPDATE notification_jobs SET claimed_until=? WHERE rowid=?`, ts(time.Now().Add(-time.Minute)), job.ID); err != nil {
		t.Fatal(err)
	}
	if again, ok, _ := s.ClaimAgentJob(ctx, time.Hour); !ok || again.ID != job.ID {
		t.Error("expired lease not reclaimed")
	}
	if err := s.CompleteJob(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AgentJobByID(ctx, job.ID); !errors.Is(err, ErrNoAgentJob) {
		t.Errorf("reported job still leased: %v", err)
	}
}

func TestMaxAttemptsSQL(t *testing.T) {
	if maxAttemptsSQL != strconv.Itoa(MaxJobAttempts) {
		t.Fatalf("maxAttemptsSQL %s, MaxJobAttempts %d", maxAttemptsSQL, MaxJobAttempts)
	}
}

func TestAgentHeartbeat(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	st, err := s.AgentStatus(ctx)
	if err != nil || !st.LastPoll.IsZero() || st.Waiting != 0 || st.OfflineAlerted {
		t.Fatalf("empty: %+v %v", st, err)
	}
	if _, err := s.EnqueueJob(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkAgentOfflineAlerted(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = s.AgentStatus(ctx)
	if st.Waiting != 1 || st.OldestWaiting.IsZero() || time.Since(st.OldestWaiting) > time.Minute || !st.OfflineAlerted || !st.LastPoll.IsZero() {
		t.Fatalf("waiting: %+v", st)
	}
	if err := s.TouchAgent(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = s.AgentStatus(ctx)
	if st.OfflineAlerted || time.Since(st.LastPoll) > time.Minute {
		t.Fatalf("after poll: %+v", st)
	}
	for range MaxJobAttempts {
		if err := s.CompleteJob(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0", errors.New("x")); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := s.JobAttempts(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0"); n != MaxJobAttempts {
		t.Errorf("attempts %d", n)
	}
	if st, _ = s.AgentStatus(ctx); st.Waiting != 0 {
		t.Errorf("given-up job still waiting: %+v", st)
	}
}
