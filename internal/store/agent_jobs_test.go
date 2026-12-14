package store

import (
	"context"
	"errors"
	"path/filepath"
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
