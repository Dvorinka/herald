package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/campaign"
)

var ErrInvalidCampaignSettings = errors.New("invalid campaign settings")

// CampaignSettings are a project's rules for marketing broadcasts: who they
// legally come from and how the audience and sender reputation are protected.
type CampaignSettings struct {
	LegalName     string `json:"legal_name"`
	PostalAddress string `json:"postal_address"`
	PrivacyURL    string `json:"privacy_url"`
	Locale        string `json:"locale"`
	// FrequencyCap is the most broadcasts one contact may receive within
	// FrequencyDays; 0 means no cap.
	FrequencyCap  int  `json:"frequency_cap"`
	FrequencyDays int  `json:"frequency_days"`
	AutoFooter    bool `json:"auto_footer"`
	Guard         bool `json:"reputation_guard"`
	RequireChecks bool `json:"require_checks"`
}

// CampaignSettingsPatch leaves nil fields unchanged.
type CampaignSettingsPatch struct {
	LegalName     *string `json:"legal_name"`
	PostalAddress *string `json:"postal_address"`
	PrivacyURL    *string `json:"privacy_url"`
	Locale        *string `json:"locale"`
	FrequencyCap  *int    `json:"frequency_cap"`
	FrequencyDays *int    `json:"frequency_days"`
	AutoFooter    *bool   `json:"auto_footer"`
	Guard         *bool   `json:"reputation_guard"`
	RequireChecks *bool   `json:"require_checks"`
}

func (c CampaignSettings) identity() campaign.Identity {
	return campaign.Identity{Name: c.LegalName, PostalAddress: c.PostalAddress, PrivacyURL: c.PrivacyURL, Locale: c.Locale}
}

func (c CampaignSettings) valid() bool {
	if utf8.RuneCountInString(c.LegalName) > 200 || strings.ContainsAny(c.LegalName, "\r\n") ||
		utf8.RuneCountInString(c.PostalAddress) > 500 || utf8.RuneCountInString(c.PrivacyURL) > 2048 {
		return false
	}
	if c.PrivacyURL != "" {
		u, err := url.Parse(c.PrivacyURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
			return false
		}
	}
	return (c.Locale == "en" || c.Locale == "cs") && c.FrequencyCap >= 0 && c.FrequencyCap <= 1000 &&
		c.FrequencyDays >= 1 && c.FrequencyDays <= 365
}

const campaignSettingsColumns = `campaign_legal_name, campaign_postal_address, campaign_privacy_url, campaign_locale,
	campaign_frequency_cap, campaign_frequency_days, campaign_auto_footer, campaign_guard, campaign_require_checks`

func readCampaignSettings(ctx context.Context, q queryer, projectID, lock string) (CampaignSettings, error) {
	var c CampaignSettings
	err := q.QueryRow(ctx, `SELECT `+campaignSettingsColumns+` FROM projects WHERE id = $1 `+lock, projectID).Scan(
		&c.LegalName, &c.PostalAddress, &c.PrivacyURL, &c.Locale, &c.FrequencyCap, &c.FrequencyDays, &c.AutoFooter, &c.Guard, &c.RequireChecks)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, fmt.Errorf("read campaign settings: %w", err)
	}
	return c, nil
}

func (s *Store) GetCampaignSettings(ctx context.Context, projectID string) (CampaignSettings, error) {
	return readCampaignSettings(ctx, s.db, projectID, "")
}

func (s *Store) PatchCampaignSettings(ctx context.Context, projectID string, p CampaignSettingsPatch, actor EventActor) (CampaignSettings, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return CampaignSettings{}, fmt.Errorf("begin campaign settings: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	c, err := readCampaignSettings(ctx, tx, projectID, "FOR UPDATE")
	if err != nil {
		return c, err
	}
	for _, f := range []struct{ dst, src *string }{
		{&c.LegalName, p.LegalName}, {&c.PostalAddress, p.PostalAddress}, {&c.PrivacyURL, p.PrivacyURL}, {&c.Locale, p.Locale},
	} {
		if f.src != nil {
			*f.dst = strings.TrimSpace(*f.src)
		}
	}
	for _, f := range []struct{ dst, src *int }{{&c.FrequencyCap, p.FrequencyCap}, {&c.FrequencyDays, p.FrequencyDays}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	for _, f := range []struct{ dst, src *bool }{{&c.AutoFooter, p.AutoFooter}, {&c.Guard, p.Guard}, {&c.RequireChecks, p.RequireChecks}} {
		if f.src != nil {
			*f.dst = *f.src
		}
	}
	if !c.valid() {
		return CampaignSettings{}, ErrInvalidCampaignSettings
	}
	if _, err := tx.Exec(ctx, `
		UPDATE projects SET campaign_legal_name = $2, campaign_postal_address = $3, campaign_privacy_url = $4, campaign_locale = $5,
			campaign_frequency_cap = $6, campaign_frequency_days = $7, campaign_auto_footer = $8, campaign_guard = $9, campaign_require_checks = $10
		WHERE id = $1`, projectID, c.LegalName, c.PostalAddress, c.PrivacyURL, c.Locale, c.FrequencyCap, c.FrequencyDays,
		c.AutoFooter, c.Guard, c.RequireChecks); err != nil {
		return CampaignSettings{}, fmt.Errorf("set campaign settings: %w", err)
	}
	if _, err := insertEventActorTx(ctx, tx, projectID, "settings.campaigns_changed", "project", projectID, map[string]any{
		"legal_name": c.LegalName, "postal_address": c.PostalAddress, "privacy_url": c.PrivacyURL, "locale": c.Locale,
		"frequency_cap": c.FrequencyCap, "frequency_days": c.FrequencyDays, "auto_footer": c.AutoFooter,
		"reputation_guard": c.Guard, "require_checks": c.RequireChecks,
	}, actor); err != nil {
		return CampaignSettings{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CampaignSettings{}, fmt.Errorf("commit campaign settings: %w", err)
	}
	return c, nil
}
