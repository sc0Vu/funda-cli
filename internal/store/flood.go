package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/sc0vu/funda-cli/internal/model"
)

// initFlood creates the flood cache: one row per location key (see
// model.FloodKey), so each postcode is looked up once.
func (s *Store) initFlood() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS flood_lookups (
 key TEXT PRIMARY KEY,
 source TEXT NOT NULL DEFAULT '',
 found INTEGER NOT NULL DEFAULT 0,
 latitude REAL, longitude REAL,
 max_depth REAL NOT NULL DEFAULT 0,
 depths TEXT,
 checked_at TEXT NOT NULL
 )`)
	return err
}

// Flood returns the cached flood outlook for key; ok is false when the
// location has not been looked up.
func (s *Store) Flood(ctx context.Context, key string) (model.FloodRisk, bool, error) {
	r := model.FloodRisk{Key: key}
	var lat, lon sql.NullFloat64
	var depths sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT source,found,latitude,longitude,max_depth,depths,checked_at FROM flood_lookups WHERE key=?`, key).
		Scan(&r.Source, &r.Found, &lat, &lon, &r.MaxDepth, &depths, &r.CheckedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.Latitude, r.Longitude = lat.Float64, lon.Float64
	if depths.Valid && depths.String != "" {
		if err := json.Unmarshal([]byte(depths.String), &r.Depths); err != nil {
			return r, false, err
		}
	}
	return r, true, nil
}

// SaveFlood stores or replaces the flood outlook for r.Key.
func (s *Store) SaveFlood(ctx context.Context, r model.FloodRisk) error {
	if r.Key == "" {
		return errors.New("flood lookup without key")
	}
	var depths any
	if len(r.Depths) > 0 {
		b, err := json.Marshal(r.Depths)
		if err != nil {
			return err
		}
		depths = string(b)
	}
	var lat, lon any
	if r.Latitude != 0 || r.Longitude != 0 {
		lat, lon = r.Latitude, r.Longitude
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO flood_lookups(key,source,found,latitude,longitude,max_depth,depths,checked_at)
 VALUES(?,?,?,?,?,?,?,?)
 ON CONFLICT(key) DO UPDATE SET source=excluded.source,found=excluded.found,latitude=excluded.latitude,
 longitude=excluded.longitude,max_depth=excluded.max_depth,depths=excluded.depths,checked_at=excluded.checked_at`,
		r.Key, r.Source, r.Found, lat, lon, r.MaxDepth, depths, r.CheckedAt)
	return err
}
