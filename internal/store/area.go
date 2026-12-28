package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/sc0vu/funda-cli/internal/model"
)

// initArea creates the area cache: one row per location key (see
// model.LocationKey). The data is kept as JSON so new fields need no
// migration.
func (s *Store) initArea() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS area_lookups (
 key TEXT PRIMARY KEY,
 data TEXT NOT NULL,
 checked_at TEXT NOT NULL
 )`)
	return err
}

// Area returns the cached area data for key; ok is false when the
// location has not been looked up.
func (s *Store) Area(ctx context.Context, key string) (model.AreaInfo, bool, error) {
	var data string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM area_lookups WHERE key=?`, key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return model.AreaInfo{Key: key}, false, nil
	}
	if err != nil {
		return model.AreaInfo{Key: key}, false, err
	}
	var a model.AreaInfo
	if err := json.Unmarshal([]byte(data), &a); err != nil {
		return model.AreaInfo{Key: key}, false, err
	}
	a.Key = key
	return a, true, nil
}

// SaveArea stores or replaces the area data for a.Key.
func (s *Store) SaveArea(ctx context.Context, a model.AreaInfo) error {
	if a.Key == "" {
		return errors.New("area lookup without key")
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO area_lookups(key,data,checked_at) VALUES(?,?,?)
 ON CONFLICT(key) DO UPDATE SET data=excluded.data,checked_at=excluded.checked_at`, a.Key, string(b), a.CheckedAt)
	return err
}
