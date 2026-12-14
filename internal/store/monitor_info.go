package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// NotificationJob is one alert in the notification queue, with the
// listing's address, city and price when its details are known.
type NotificationJob struct {
	Watch     string  `json:"watch"`
	Source    string  `json:"source"`
	ListingID string  `json:"listing_id"`
	Provider  string  `json:"provider"`
	EventType string  `json:"event_type"`
	EventKey  string  `json:"event_key"`
	Status    string  `json:"status"`
	Attempts  int     `json:"attempts"`
	LastError string  `json:"last_error,omitempty"`
	CreatedAt string  `json:"created_at"`
	SentAt    string  `json:"sent_at,omitempty"`
	NextTryAt string  `json:"next_attempt_at,omitempty"`
	Address   string  `json:"address"`
	City      string  `json:"city"`
	Price     float64 `json:"price"`
	// EnergyLabel is the listing's label (A+++..G), empty when unknown.
	EnergyLabel string `json:"energy_label,omitempty"`
	ListingURL  string `json:"url"`
}

// NotificationQuery filters NotificationJobs. Empty fields match all.
type NotificationQuery struct {
	Watch  string
	Status string
	Limit  int
	Offset int
}

// NotificationJobs lists queued alerts, newest first.
func (s *Store) NotificationJobs(ctx context.Context, q NotificationQuery) ([]NotificationJob, error) {
	var where []string
	var args []any
	if q.Watch != "" {
		where = append(where, "j.watch_name=?")
		args = append(args, q.Watch)
	}
	if q.Status != "" {
		where = append(where, "j.status=?")
		args = append(args, q.Status)
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	args = append(args, q.Limit, q.Offset)
	rows, err := s.db.QueryContext(ctx, `SELECT j.watch_name,j.source,j.listing_id,j.provider,j.event_type,j.event_key,j.status,j.attempts,
 COALESCE(j.last_error,''),j.created_at,COALESCE(j.sent_at,''),COALESCE(j.next_attempt_at,''),
 COALESCE(l.address,''),COALESCE(l.city,r.city,''),COALESCE(l.price,0),COALESCE(l.energy_label,''),COALESCE(l.url,r.url,'')
 FROM notification_jobs j
 LEFT JOIN listings l ON l.source=j.source AND l.id=j.listing_id
 LEFT JOIN listing_refs r ON r.source=j.source AND r.id=j.listing_id
 `+clause+` ORDER BY j.created_at DESC,j.watch_name,j.source,j.listing_id,j.provider,j.event_type,j.event_key LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotificationJob
	for rows.Next() {
		var j NotificationJob
		if err := rows.Scan(&j.Watch, &j.Source, &j.ListingID, &j.Provider, &j.EventType, &j.EventKey, &j.Status, &j.Attempts,
			&j.LastError, &j.CreatedAt, &j.SentAt, &j.NextTryAt, &j.Address, &j.City, &j.Price, &j.EnergyLabel, &j.ListingURL); err != nil {
			return nil, err
		}
		j.CreatedAt, j.SentAt, j.NextTryAt = rfc3339(j.CreatedAt), rfc3339(j.SentAt), rfc3339(j.NextTryAt)
		out = append(out, j)
	}
	return out, rows.Err()
}

// rfc3339 rewrites a SQLite CURRENT_TIMESTAMP value ("2006-01-02 15:04:05",
// UTC) as RFC 3339. Other values are returned unchanged.
func rfc3339(v string) string {
	if t, err := time.Parse(time.DateTime, v); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return v
}

// NotificationCounts returns, per watch, the number of alerts in each
// status (pending, sending, sent, failed).
func (s *Store) NotificationCounts(ctx context.Context) (map[string]map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT watch_name,status,COUNT(*) FROM notification_jobs GROUP BY watch_name,status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]int{}
	for rows.Next() {
		var watch, status string
		var n int
		if err := rows.Scan(&watch, &status, &n); err != nil {
			return nil, err
		}
		if out[watch] == nil {
			out[watch] = map[string]int{}
		}
		out[watch][status] = n
	}
	return out, rows.Err()
}

// LastNotified returns when a watch last sent an alert about a listing, or
// "" if it never did.
func (s *Store) LastNotified(ctx context.Context, watch, source, id string) (string, error) {
	var at sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT MAX(sent_at) FROM notification_jobs WHERE watch_name=? AND source=? AND listing_id=? AND status='sent'`, watch, source, id).Scan(&at)
	if err != nil {
		return "", err
	}
	return rfc3339(at.String), nil
}

// CheckLock describes the lease that keeps checks from overlapping.
type CheckLock struct {
	Held      bool   `json:"held"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// CurrentCheckLock reports whether a check holds the lock now.
func (s *Store) CurrentCheckLock(ctx context.Context) (CheckLock, error) {
	var expires string
	err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM monitor_check_lock WHERE id=1`).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return CheckLock{}, nil
	}
	if err != nil {
		return CheckLock{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, expires)
	if err != nil || !t.After(time.Now()) {
		return CheckLock{}, nil
	}
	return CheckLock{Held: true, ExpiresAt: expires}, nil
}
