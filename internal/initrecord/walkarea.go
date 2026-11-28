package initrecord

import (
	"context"
	"database/sql"
	"time"
)

// WalkArea is one area a walk finished whole, kept while the walk is not
// complete. AreasAt is the time of the areas it was walked from, At the time
// it was kept. Body is the area's footprints as JSON.
type WalkArea struct {
	Area                       string
	AreasAt, At                time.Time
	Model                      string
	Input, CachedInput, Output int64
	Body                       []byte
}

// PutWalkArea stores a, replacing the stored row of the same area and
// keeping every other area's.
func (s *Store) PutWalkArea(ctx context.Context, a WalkArea) error {
	_, err := s.DB().ExecContext(ctx, `INSERT OR REPLACE INTO init_walk_area (area, areas_at, at, model, input, cached_input, output, body) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, a.Area, ts(a.AreasAt), ts(a.At), a.Model, a.Input, a.CachedInput, a.Output, string(a.Body))
	return err
}

// WalkAreas returns every kept area, ordered by area.
func (s *Store) WalkAreas(ctx context.Context) ([]WalkArea, error) {
	rows, err := s.DB().QueryContext(ctx, `SELECT area, areas_at, at, model, input, cached_input, output, body FROM init_walk_area ORDER BY area`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WalkArea
	for rows.Next() {
		if out, err = scanWalkArea(rows, out); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

func scanWalkArea(rows *sql.Rows, out []WalkArea) ([]WalkArea, error) {
	var a WalkArea
	var areasAt, at string
	if err := rows.Scan(&a.Area, &areasAt, &at, &a.Model, &a.Input, &a.CachedInput, &a.Output, &a.Body); err != nil {
		return out, err
	}
	var err error
	if a.AreasAt, err = time.Parse(time.RFC3339, areasAt); err == nil {
		a.At, err = time.Parse(time.RFC3339, at)
	}
	return append(out, a), err
}
