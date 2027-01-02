package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// UserPreferences is the signed-in user's personal dashboard settings. The
// key set is closed on purpose: theme, density, time zone, locale, and
// validated ui_prefs only. A missing row means DefaultPreferences.
type UserPreferences struct {
	Theme    string
	Density  string
	Timezone string
	// Locale is "" (the browser's language), "en" or "cs".
	Locale  string
	UIPrefs map[string]any
}

func DefaultPreferences() UserPreferences {
	return UserPreferences{Theme: "system", Density: "comfortable", Timezone: "", Locale: "", UIPrefs: map[string]any{}}
}

// GetUserPreferences returns the user's preferences, or the defaults when
// the user has never set any.
func (s *Store) GetUserPreferences(ctx context.Context, userID string) (UserPreferences, error) {
	var p UserPreferences
	var raw []byte
	err := s.db.QueryRow(ctx,
		`SELECT theme, density, timezone, locale, ui_prefs FROM user_preferences WHERE user_id = $1`, userID).
		Scan(&p.Theme, &p.Density, &p.Timezone, &p.Locale, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPreferences(), nil
	}
	if err != nil {
		return UserPreferences{}, fmt.Errorf("get user preferences: %w", err)
	}
	p.UIPrefs = map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p.UIPrefs); err != nil {
			p.UIPrefs = map[string]any{}
		}
	}
	return p, nil
}

// SetUserPreferences upserts the full preference row. Callers merge partial
// updates against the current values first, so this never loses a field.
func (s *Store) SetUserPreferences(ctx context.Context, userID string, p UserPreferences) error {
	if p.UIPrefs == nil {
		p.UIPrefs = map[string]any{}
	}
	raw, err := json.Marshal(p.UIPrefs)
	if err != nil {
		return fmt.Errorf("marshal ui_prefs: %w", err)
	}
	_, err = s.db.Exec(ctx, `
		INSERT INTO user_preferences (user_id, theme, density, timezone, locale, ui_prefs, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, now())
		ON CONFLICT (user_id) DO UPDATE
			SET theme = EXCLUDED.theme, density = EXCLUDED.density,
				timezone = EXCLUDED.timezone, locale = EXCLUDED.locale,
				ui_prefs = EXCLUDED.ui_prefs, updated_at = now()`,
		userID, p.Theme, p.Density, p.Timezone, p.Locale, raw)
	if err != nil {
		return fmt.Errorf("set user preferences: %w", err)
	}
	return nil
}
