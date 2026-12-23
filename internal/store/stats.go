package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/sc0vu/funda-cli/internal/model"
)

// StatRow is one discovered listing as the market statistics need it:
// when it was first and last seen in its source's listings, when the
// monitor confirmed it removed, and its details when fetched.
type StatRow struct {
	Source     string
	ID         string
	Category   string
	City       string
	FirstSeen  string
	LastSeen   string
	RemovedAt  string
	PostalCode string
	Price      float64
	LivingArea float64
	Bedrooms   int
	// EnergyLabel as stored ("A++", "B", "A2"; "" when unknown).
	EnergyLabel string
	// Rental costs from rental_details; zero when unknown.
	ServiceCost    float64
	Deposit        float64
	RequiredIncome float64
	// Parsed is false for fetched details with neither an address nor a
	// living area: a page that was not the listing (an overview page an
	// MVGM redirect led to), whose price is not the listing's.
	Parsed bool
	// Events is the listing's recorded status history, oldest first.
	Events []StatusEvent
	// Drops are the listing's recorded price drops, oldest first.
	Drops []PriceDrop
}

// StatRows returns every listing reference of source ("" or "all" for all)
// and category ("" or "all" for all) in cities (lower case; empty for
// all), with lifecycle and details joined.
func (s *Store) StatRows(ctx context.Context, source, category string, cities []string) ([]StatRow, error) {
	query := `SELECT r.source,r.id,COALESCE(r.transaction_type,''),LOWER(COALESCE(r.city,'')),r.first_seen_at,r.last_seen_at,
 COALESCE(lc.removed_at,''),COALESCE(l.postal_code,''),COALESCE(l.price,0),COALESCE(l.living_area,0),
 (COALESCE(l.address,'')!='' OR COALESCE(l.living_area,0)>0),COALESCE(l.bedrooms,0),COALESCE(l.energy_label,''),
 COALESCE(rd.service_cost,0),COALESCE(rd.deposit,0),COALESCE(rd.required_income,0)
 FROM listing_refs r
 LEFT JOIN listings l ON l.source=r.source AND l.id=r.id
 LEFT JOIN listing_lifecycle lc ON lc.source=r.source AND lc.listing_id=r.id
 LEFT JOIN rental_details rd ON rd.source=r.source AND rd.listing_id=r.id
 WHERE `
	where := "1=1"
	var args []any
	if source != "" && source != "all" {
		where += ` AND r.source=?`
		args = append(args, source)
	}
	if category != "" && category != "all" {
		where += ` AND r.transaction_type=?`
		args = append(args, category)
	}
	if len(cities) > 0 {
		where += ` AND LOWER(r.city) IN (?` + strings.Repeat(",?", len(cities)-1) + `)`
		for _, c := range cities {
			args = append(args, strings.ToLower(c))
		}
	}
	events, err := s.statusEvents(ctx, where, args)
	if err != nil {
		return nil, err
	}
	drops, err := s.priceDrops(ctx, where, args)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, query+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StatRow
	for rows.Next() {
		var r StatRow
		if err := rows.Scan(&r.Source, &r.ID, &r.Category, &r.City, &r.FirstSeen, &r.LastSeen, &r.RemovedAt, &r.PostalCode, &r.Price, &r.LivingArea, &r.Parsed,
			&r.Bedrooms, &r.EnergyLabel, &r.ServiceCost, &r.Deposit, &r.RequiredIncome); err != nil {
			return nil, err
		}
		r.Events = events[[2]string{r.Source, r.ID}]
		r.Drops = drops[[2]string{r.Source, r.ID}]
		out = append(out, r)
	}
	return out, rows.Err()
}

// StatusEvent is one observed availability change of a listing.
type StatusEvent struct {
	Status     string
	ObservedAt string
}

// statusHistoryStatuses are the lifecycle states worth keeping in the
// history; "unknown" (fetch failed) and "suspected_removed" (one 404)
// say nothing new about the listing.
var statusHistoryStatuses = map[string]bool{"active": true, "under_option": true, "unavailable": true, "removed": true}

// initStatusHistory creates listing_status_events and, once per listing,
// copies in the status the lifecycle already knows, dated at its last
// check (removal: its removal date). stats_meta keeps the day the history
// started: periods before it have no status counts.
func (s *Store) initStatusHistory() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS stats_meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
 INSERT OR IGNORE INTO stats_meta(key,value) VALUES('status_history_since', strftime('%Y-%m-%dT%H:%M:%SZ','now'));
 CREATE TABLE IF NOT EXISTS listing_status_events(
 source TEXT NOT NULL, listing_id TEXT NOT NULL, status TEXT NOT NULL, observed_at TEXT NOT NULL,
 PRIMARY KEY(source,listing_id,observed_at,status));
 INSERT OR IGNORE INTO listing_status_events(source,listing_id,status,observed_at)
 SELECT lc.source,lc.listing_id,lc.availability_status,
  CASE WHEN lc.availability_status='removed' THEN COALESCE(lc.removed_at,lc.last_checked_at) ELSE lc.last_checked_at END
 FROM listing_lifecycle lc
 WHERE lc.availability_status IN ('active','under_option','unavailable','removed') AND lc.last_checked_at IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM listing_status_events e WHERE e.source=lc.source AND e.listing_id=lc.listing_id)`)
	return err
}

// StatusHistorySince returns when the status history started (RFC 3339).
func (s *Store) StatusHistorySince(ctx context.Context) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM stats_meta WHERE key='status_history_since'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// recordStatusEvent adds status to the listing's history when it differs
// from the last recorded one.
func recordStatusEvent(ctx context.Context, tx *sql.Tx, source, id, status string, at time.Time) error {
	if !statusHistoryStatuses[status] {
		return nil
	}
	var last string
	err := tx.QueryRowContext(ctx, `SELECT status FROM listing_status_events WHERE source=? AND listing_id=? ORDER BY observed_at DESC, rowid DESC LIMIT 1`, source, id).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if last == status {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO listing_status_events(source,listing_id,status,observed_at) VALUES(?,?,?,?)`, source, id, status, at.UTC().Format(time.RFC3339))
	return err
}

// statusEvents returns the status history of the listings matching the
// StatRows filters, keyed by source and ID, oldest first.
func (s *Store) statusEvents(ctx context.Context, where string, args []any) (map[[2]string][]StatusEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.source,e.listing_id,e.status,e.observed_at FROM listing_status_events e
 JOIN listing_refs r ON r.source=e.source AND r.id=e.listing_id WHERE `+where+` ORDER BY e.observed_at, e.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string][]StatusEvent{}
	for rows.Next() {
		var src, id string
		var e StatusEvent
		if err := rows.Scan(&src, &id, &e.Status, &e.ObservedAt); err != nil {
			return nil, err
		}
		out[[2]string{src, id}] = append(out[[2]string{src, id}], e)
	}
	return out, rows.Err()
}

// priceDrops returns the recorded price drops of the listings matching the
// StatRows filters, keyed by source and ID, oldest first.
func (s *Store) priceDrops(ctx context.Context, where string, args []any) (map[[2]string][]PriceDrop, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.source,d.listing_id,d.event_key,d.created_at FROM price_drop_events d
 JOIN listing_refs r ON r.source=d.source AND r.id=d.listing_id
 LEFT JOIN listings l ON l.source=d.source AND l.id=d.listing_id
 WHERE `+parsedListing+` AND `+where+` ORDER BY d.created_at, d.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string][]PriceDrop{}
	for rows.Next() {
		var src, id, key, at string
		if err := rows.Scan(&src, &id, &key, &at); err != nil {
			return nil, err
		}
		from, to, ok := ParsePriceDrop(key)
		if !ok || !PlausiblePriceDrop(from, to) {
			continue
		}
		out[[2]string{src, id}] = append(out[[2]string{src, id}], PriceDrop{From: from, To: to, RecordedAt: at})
	}
	return out, rows.Err()
}

// StatusCandidates lists listings to check for "funda stats build": still
// on the source's listings (seen by the latest sync of their source,
// category and city, a day of slack), not confirmed removed, and never checked or
// checked before checkedBefore; never-checked first, then the oldest
// check. Empty source, city or category means all.
func (s *Store) StatusCandidates(ctx context.Context, source, city, category string, checkedBefore time.Time, limit int) ([]model.ListingRef, error) {
	where := []string{"date(r.last_seen_at) >= date(latest.m,'-1 day')", "COALESCE(lc.availability_status,'') != 'removed'",
		"(lc.last_checked_at IS NULL OR lc.last_checked_at < ?)"}
	args := []any{checkedBefore.UTC().Format(time.RFC3339)}
	if source != "" && source != "all" {
		where = append(where, "r.source=?")
		args = append(args, source)
	}
	if city != "" {
		where = append(where, "LOWER(r.city)=LOWER(?)")
		args = append(args, city)
	}
	if category != "" && category != "all" {
		where = append(where, "r.transaction_type=?")
		args = append(args, category)
	}
	if limit <= 0 {
		limit = 200
	}
	args = append(args, limit)
	return s.refs(ctx, `WITH latest AS (SELECT source,transaction_type,LOWER(city) city,MAX(last_seen_at) m FROM listing_refs GROUP BY 1,2,3)
 SELECT r.source,r.id,r.url,r.city,r.transaction_type,r.lastmod,r.first_seen_at,r.last_seen_at
 FROM listing_refs r JOIN latest ON latest.source=r.source AND latest.transaction_type=r.transaction_type AND latest.city=LOWER(r.city)
 LEFT JOIN listing_lifecycle lc ON lc.source=r.source AND lc.listing_id=r.id
 WHERE `+strings.Join(where, " AND ")+`
 ORDER BY lc.last_checked_at IS NOT NULL, lc.last_checked_at, r.first_seen_at DESC, r.id LIMIT ?`, args...)
}
