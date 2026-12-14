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
	due := `provider=? AND attempts<` + maxAttemptsSQL + ` AND ((status IN ('pending','failed') AND (next_attempt_at IS NULL OR next_attempt_at<=?)) OR (status='sending' AND claimed_until<?))`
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

// MaxJobAttempts is how often a notification job, an automatic
// application included, is tried before it is given up.
const MaxJobAttempts = 5

const maxAttemptsSQL = "5" // MaxJobAttempts in SQL; TestMaxAttemptsSQL keeps them equal

// JobAttempts returns how often a notification job has been tried.
func (s *Store) JobAttempts(ctx context.Context, watch, source, id, provider string, gen int, eventType, eventKey string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT attempts FROM notification_jobs WHERE watch_name=? AND source=? AND listing_id=? AND provider=? AND generation=? AND event_type=? AND event_key=?`, watch, source, id, provider, gen, eventType, eventKey).Scan(&n)
	return n, err
}

// TouchAgent records that an agent asked for work now and clears an
// earlier offline alert, so the next outage alerts again.
func (s *Store) TouchAgent(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_heartbeat(id,last_poll_at,offline_alerted_at) VALUES(1,?,NULL) ON CONFLICT(id) DO UPDATE SET last_poll_at=excluded.last_poll_at,offline_alerted_at=NULL`, ts(time.Now()))
	return err
}

// AgentStatus is what the server knows about its agents.
type AgentStatus struct {
	// LastPoll is when an agent last asked for work; zero if never.
	LastPoll time.Time `json:"last_poll,omitzero"`
	// Waiting counts automatic applications an agent can still take;
	// OldestWaiting is when the oldest of them was queued.
	Waiting       int       `json:"waiting"`
	OldestWaiting time.Time `json:"oldest_waiting,omitzero"`
	// OfflineAlerted reports an offline alert sent since the last poll.
	OfflineAlerted bool `json:"offline_alerted"`
}

// AgentStatus returns the last agent poll and the waiting applications.
func (s *Store) AgentStatus(ctx context.Context) (AgentStatus, error) {
	var st AgentStatus
	var last, alerted sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT last_poll_at,offline_alerted_at FROM agent_heartbeat WHERE id=1`).Scan(&last, &alerted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return st, err
	}
	if last.Valid {
		st.LastPoll, _ = time.Parse(tsLayout, last.String)
	}
	st.OfflineAlerted = alerted.Valid
	var oldest sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*),MIN(created_at) FROM notification_jobs WHERE provider=? AND attempts<`+maxAttemptsSQL+` AND status IN ('pending','failed','sending')`, AutoApplyProvider).Scan(&st.Waiting, &oldest)
	if oldest.Valid {
		st.OldestWaiting, _ = time.Parse(time.DateTime, oldest.String) // CURRENT_TIMESTAMP, UTC
	}
	return st, err
}

// MarkAgentOfflineAlerted records that the offline alert went out.
func (s *Store) MarkAgentOfflineAlerted(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_heartbeat(id,offline_alerted_at) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET offline_alerted_at=excluded.offline_alerted_at`, ts(time.Now()))
	return err
}
