package store

import (
	"context"
	"database/sql"
	"errors"
)

// Lifecycle is a listing's availability as tracked by the monitor. See
// LISTING_LIFECYCLE.md.
type Lifecycle struct {
	Status        string `json:"status"`
	LastCheckedAt string `json:"last_checked_at,omitempty"`
	NextCheckAt   string `json:"next_check_at,omitempty"`
	RemovedAt     string `json:"removed_at,omitempty"`
	Generation    int    `json:"generation"`
}

// Lifecycle returns the lifecycle row of a listing. ok is false when the
// monitor has never checked it.
func (s *Store) Lifecycle(ctx context.Context, source, id string) (Lifecycle, bool, error) {
	var l Lifecycle
	err := s.db.QueryRowContext(ctx, `SELECT availability_status,COALESCE(last_checked_at,''),COALESCE(next_check_at,''),COALESCE(removed_at,''),generation
 FROM listing_lifecycle WHERE source=? AND listing_id=?`, source, id).
		Scan(&l.Status, &l.LastCheckedAt, &l.NextCheckAt, &l.RemovedAt, &l.Generation)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false, nil
	}
	return l, err == nil, err
}

// PriceDrop is one recorded price drop.
type PriceDrop struct {
	From       float64 `json:"from"`
	To         float64 `json:"to"`
	RecordedAt string  `json:"recorded_at"`
}

// PriceDrops lists the recorded price drops of a listing, oldest first,
// leaving out parse errors (see PlausiblePriceDrop and parsedListing).
func (s *Store) PriceDrops(ctx context.Context, source, id string) ([]PriceDrop, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.event_key,d.created_at FROM price_drop_events d
 LEFT JOIN listings l ON l.source=d.source AND l.id=d.listing_id
 WHERE d.source=? AND d.listing_id=? AND `+parsedListing+` ORDER BY d.created_at,d.event_key`, source, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PriceDrop
	for rows.Next() {
		var key, at string
		if err := rows.Scan(&key, &at); err != nil {
			return nil, err
		}
		f, t, ok := ParsePriceDrop(key)
		if !ok || !PlausiblePriceDrop(f, t) {
			continue
		}
		out = append(out, PriceDrop{From: f, To: t, RecordedAt: at})
	}
	return out, rows.Err()
}

// CityCount is a city with its number of known listings.
type CityCount struct {
	City     string `json:"city"`
	Listings int    `json:"listings"`
}

// Cities lists the cities of known listings, most listings first. Listings
// confirmed removed are not counted, matching what Search shows. Cities
// are grouped case-insensitively and reported in lower case.
func (s *Store) Cities(ctx context.Context) ([]CityCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT LOWER(r.city),COUNT(*) FROM listing_refs r
 LEFT JOIN listing_lifecycle lc ON lc.source=r.source AND lc.listing_id=r.id
 WHERE r.city<>'' AND COALESCE(lc.availability_status,'') != 'removed'
 GROUP BY LOWER(r.city) ORDER BY COUNT(*) DESC,LOWER(r.city)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CityCount
	for rows.Next() {
		var c CityCount
		if err := rows.Scan(&c.City, &c.Listings); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
