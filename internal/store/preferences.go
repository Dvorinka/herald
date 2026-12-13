package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// UserPreferences is the signed-in user's personal dashboard settings. The
// key set is closed on purpose: theme, density and time zone only. A missing
// row means DefaultPreferences.
type UserPreferences struct {
	Theme    string
	Density  string
	Timezone string
	Language string
}

func DefaultPreferences() UserPreferences {
	return UserPreferences{Theme: "system", Density: "comfortable", Timezone: "", Language: "en"}
}

// GetUserPreferences returns the user's preferences, or the defaults when
// the user has never set any.
func (s *Store) GetUserPreferences(ctx context.Context, userID string) (UserPreferences, error) {
	var p UserPreferences
	err := s.db.QueryRow(ctx,
		`SELECT theme, density, timezone, language FROM user_preferences WHERE user_id = $1`, userID).
		Scan(&p.Theme, &p.Density, &p.Timezone, &p.Language)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPreferences(), nil
	}
	if err != nil {
		return UserPreferences{}, fmt.Errorf("get user preferences: %w", err)
	}
	return p, nil
}

// SetUserPreferences upserts the full preference row. Callers merge partial
// updates against the current values first, so this never loses a field.
func (s *Store) SetUserPreferences(ctx context.Context, userID string, p UserPreferences) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO user_preferences (user_id, theme, density, timezone, language, updated_at)
		VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (user_id) DO UPDATE
			SET theme = EXCLUDED.theme, density = EXCLUDED.density,
				timezone = EXCLUDED.timezone, language = EXCLUDED.language, updated_at = now()`,
		userID, p.Theme, p.Density, p.Timezone, p.Language)
	if err != nil {
		return fmt.Errorf("set user preferences: %w", err)
	}
	return nil
}
