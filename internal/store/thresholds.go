package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// AlertThresholds are a project's dashboard alert levels for the stats
// overview, as fractions (0.02 = 2%). Defaults preserve the constants the
// stats handler previously hardcoded.
type AlertThresholds struct {
	BounceRate    float64 `json:"bounce_rate"`
	ComplaintRate float64 `json:"complaint_rate"`
}

var ErrInvalidThresholds = errors.New("invalid alert thresholds")

func validRate(v float64) bool { return v > 0 && v <= 1 }

func (s *Store) GetAlertThresholds(ctx context.Context, projectID string) (AlertThresholds, error) {
	var r AlertThresholds
	err := s.db.QueryRow(ctx, `SELECT alert_bounce_rate, alert_complaint_rate FROM projects WHERE id = $1`, projectID).Scan(&r.BounceRate, &r.ComplaintRate)
	if errors.Is(err, pgx.ErrNoRows) {
		return AlertThresholds{}, ErrNotFound
	}
	if err != nil {
		return AlertThresholds{}, fmt.Errorf("read alert thresholds: %w", err)
	}
	return r, nil
}

func (s *Store) SetAlertThresholds(ctx context.Context, projectID string, r AlertThresholds) (AlertThresholds, error) {
	if !validRate(r.BounceRate) || !validRate(r.ComplaintRate) {
		return AlertThresholds{}, ErrInvalidThresholds
	}
	var out AlertThresholds
	err := s.db.QueryRow(ctx, `UPDATE projects SET alert_bounce_rate = $2, alert_complaint_rate = $3 WHERE id = $1 RETURNING alert_bounce_rate, alert_complaint_rate`, projectID, r.BounceRate, r.ComplaintRate).Scan(&out.BounceRate, &out.ComplaintRate)
	if errors.Is(err, pgx.ErrNoRows) {
		return AlertThresholds{}, ErrNotFound
	}
	if err != nil {
		return AlertThresholds{}, fmt.Errorf("set alert thresholds: %w", err)
	}
	return out, nil
}
