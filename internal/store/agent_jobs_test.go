package store

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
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
	if got, err := s.LeasedAgentJob(ctx, job.ID, job.Lease); err != nil || got.Watch != "w" {
		t.Errorf("by id: %+v %v", got, err)
	}
	// An expired lease is handed out again.
	if _, err := s.db.Exec(`UPDATE notification_jobs SET claimed_until=? WHERE rowid=?`, ts(time.Now().Add(-time.Minute)), job.ID); err != nil {
		t.Fatal(err)
	}
	again, ok, _ := s.ClaimAgentJob(ctx, time.Hour)
	if !ok || again.ID != job.ID {
		t.Fatal("expired lease not reclaimed")
	}
	if err := s.FinishAgentJob(ctx, again, "sent", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LeasedAgentJob(ctx, job.ID, again.Lease); !errors.Is(err, ErrNoAgentJob) {
		t.Errorf("reported job still leased: %v", err)
	}
}

// A report under a lease that ran out and was claimed again is refused,
// and the current claim can still report.
func TestAgentJobFencing(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if _, err := s.EnqueueJob(ctx, "w", "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0"); err != nil {
		t.Fatal(err)
	}
	first, ok, err := s.ClaimAgentJob(ctx, time.Hour)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if _, err := s.db.Exec(`UPDATE notification_jobs SET claimed_until=? WHERE rowid=?`, ts(time.Now().Add(-time.Minute)), first.ID); err != nil {
		t.Fatal(err)
	}
	// The expired claim cannot report even before anyone reclaims it.
	if _, err := s.LeasedAgentJob(ctx, first.ID, first.Lease); !errors.Is(err, ErrNoAgentJob) {
		t.Errorf("expired lease accepted: %v", err)
	}
	second, ok, err := s.ClaimAgentJob(ctx, time.Hour)
	if err != nil || !ok || second.ID != first.ID || second.Lease <= first.Lease {
		t.Fatalf("reclaim: %+v %v %v", second, ok, err)
	}
	if _, err := s.LeasedAgentJob(ctx, first.ID, first.Lease); !errors.Is(err, ErrNoAgentJob) {
		t.Errorf("old lease accepted after reclaim: %v", err)
	}
	if err := s.FinishAgentJob(ctx, first, "failed", "late"); !errors.Is(err, ErrNoAgentJob) {
		t.Errorf("old lease finished the job: %v", err)
	}
	if _, err := s.LeasedAgentJob(ctx, second.ID, second.Lease); err != nil {
		t.Errorf("current lease refused: %v", err)
	}
	if err := s.FinishAgentJob(ctx, second, "sent", ""); err != nil {
		t.Errorf("current lease cannot finish: %v", err)
	}
}

// Two watches matching one listing queue two jobs; the listing is
// applied to once.
func TestAgentJobOnePerListing(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for _, w := range []string{"w1", "w2"} {
		if _, err := s.EnqueueJob(ctx, w, "mvgm", "1", AutoApplyProvider, 0, "auto_apply", "0"); err != nil {
			t.Fatal(err)
		}
	}
	job, ok, err := s.ClaimAgentJob(ctx, time.Hour)
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	// Not handed out while the other job for the listing is leased.
	if other, ok, _ := s.ClaimAgentJob(ctx, time.Hour); ok {
		t.Fatalf("second job leased alongside the first: %+v", other)
	}
	if err := s.FinishAgentJob(ctx, job, "sent", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordApplication(ctx, "mvgm", "1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if other, ok, _ := s.ClaimAgentJob(ctx, time.Hour); ok {
		t.Fatalf("applied listing leased again via %s", other.Watch)
	}
	if st, err := s.AgentStatus(ctx); err != nil || st.Waiting != 0 {
		t.Errorf("applied listing still waiting: %+v %v", st, err)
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

// A big sync must not hold the write lock so long that another
// connection's write fails with SQLITE_BUSY.
func TestUpsertRefsLetsOtherWritersIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	refs := make([]model.ListingRef, 3*upsertRefsBatch+7)
	for i := range refs {
		id := strconv.Itoa(i)
		refs[i] = model.ListingRef{Source: "funda", ID: id, URL: "https://example.org/" + id, City: "utrecht", TransactionType: "rent", FirstSeenAt: now, LastSeenAt: now}
	}
	done := make(chan error, 1)
	go func() { done <- s.UpsertRefs(ctx, refs) }()
	for i := 0; i < 20; i++ {
		if err := other.TouchAgent(ctx); err != nil {
			t.Fatalf("write during sync: %v", err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM listing_refs`).Scan(&n); err != nil || n != len(refs) {
		t.Fatalf("count %d err %v", n, err)
	}
	if err := s.UpsertRefs(ctx, []model.ListingRef{{ID: "x"}}); err == nil {
		t.Error("empty source accepted")
	}
}
