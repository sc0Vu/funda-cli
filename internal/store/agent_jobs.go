package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// AgentJob is an automatic application waiting for an agent: a
// notification job of provider AutoApplyProvider. ID is its rowid.
type AgentJob struct {
	ID         int64  `json:"id"`
	Watch      string `json:"watch"`
	Source     string `json:"source"`
	ListingID  string `json:"listing_id"`
	Generation int    `json:"generation"`
	EventKey   string `json:"-"`
	URL        string `json:"url"`
	Attempts   int    `json:"attempts"`
}

// ErrNoAgentJob: no leased automatic application has that id.
var ErrNoAgentJob = errors.New("no such agent job (expired lease or already reported)")

// AutoApplyProvider is the notification_jobs provider name of automatic
// applications.
const AutoApplyProvider = "auto_apply"

// EnqueueJob queues a notification job like QueueJob and reports whether
// it is new.
func (s *Store) EnqueueJob(ctx context.Context, watch, source, id, provider string, gen int, eventType, eventKey string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO notification_jobs(watch_name,source,listing_id,provider,generation,event_type,event_key) VALUES(?,?,?,?,?,?,?)`, watch, source, id, provider, gen, eventType, eventKey)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ClaimAgentJob leases the oldest due automatic application for lease.
// Due means what ClaimJob accepts: pending, or failed past its backoff,
// or a lease that ran out; fewer than 5 attempts. ok is false when none.
func (s *Store) ClaimAgentJob(ctx context.Context, lease time.Duration) (job AgentJob, ok bool, err error) {
	now := ts(time.Now())
	due := `provider=? AND attempts<5 AND ((status IN ('pending','failed') AND (next_attempt_at IS NULL OR next_attempt_at<=?)) OR (status='sending' AND claimed_until<?))`
	for range 3 { // another claimer may win the row: try the next one
		err = s.db.QueryRowContext(ctx, `SELECT rowid,watch_name,source,listing_id,generation,event_key,attempts FROM notification_jobs WHERE `+due+` ORDER BY created_at,rowid LIMIT 1`,
			AutoApplyProvider, now, now).Scan(&job.ID, &job.Watch, &job.Source, &job.ListingID, &job.Generation, &job.EventKey, &job.Attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return AgentJob{}, false, nil
		}
		if err != nil {
			return AgentJob{}, false, err
		}
		res, err := s.db.ExecContext(ctx, `UPDATE notification_jobs SET status='sending',claimed_until=? WHERE rowid=? AND `+due, ts(time.Now().Add(lease)), job.ID, AutoApplyProvider, now, now)
		if err != nil {
			return AgentJob{}, false, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			if ref, err := s.GetRef(ctx, job.Source, job.ListingID); err == nil {
				job.URL = ref.URL
			}
			return job, true, nil
		}
	}
	return AgentJob{}, false, nil
}

// AgentJobByID returns a leased (status sending) automatic application.
func (s *Store) AgentJobByID(ctx context.Context, id int64) (AgentJob, error) {
	job := AgentJob{ID: id}
	err := s.db.QueryRowContext(ctx, `SELECT watch_name,source,listing_id,generation,event_key,attempts FROM notification_jobs WHERE rowid=? AND provider=? AND status='sending'`, id, AutoApplyProvider).
		Scan(&job.Watch, &job.Source, &job.ListingID, &job.Generation, &job.EventKey, &job.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentJob{}, ErrNoAgentJob
	}
	return job, err
}
