package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/campaign"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/render"
)

// Ledger details for contacts a broadcast deliberately did not mail.
const (
	skipSuppressed   = "on the suppression list"
	skipUnsubscribed = "opted out of marketing email"
	skipFrequencyCap = "frequency cap reached"
)

const (
	// guardInterval bounds how often a running broadcast recounts its
	// outcomes, so the check stays cheap on large audiences.
	guardInterval = 15 * time.Second
	// A rate over a handful of sends says nothing yet.
	guardMinSends  = 100
	guardMinEvents = 3
)

// roleAccounts are shared mailboxes: nobody there gave personal consent, and
// blocklists use them as traps.
var roleAccounts = []string{"abuse", "admin", "billing", "contact", "help", "hostmaster", "info", "kontakt",
	"mail", "marketing", "no-reply", "noreply", "office", "postmaster", "root", "sales", "security", "spam", "support", "webmaster"}

// broadcastAudience builds the contact filter: segment conditions (if any)
// intersected with an explicit topic subscription (if a topic was given).
// ok is false when the segment no longer exists or cannot be read.
func broadcastAudience(ctx context.Context, q queryer, b Broadcast) (where string, args []any, ok bool, err error) {
	where, args = "c.project_id = $1", []any{b.ProjectID}
	if b.SegmentID != nil {
		var raw json.RawMessage
		err := q.QueryRow(ctx, `SELECT definition FROM segments WHERE project_id = $1 AND id = $2`, b.ProjectID, *b.SegmentID).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, false, nil
		}
		if err != nil {
			return "", nil, false, fmt.Errorf("read broadcast segment: %w", err)
		}
		var def SegmentDefinition
		if json.Unmarshal(raw, &def) != nil {
			return "", nil, false, nil
		}
		where, args = segmentWhere(b.ProjectID, def)
	}
	if b.TopicID != nil {
		args = append(args, *b.TopicID)
		where += fmt.Sprintf(" AND EXISTS (SELECT 1 FROM subscriptions sub WHERE sub.contact_id = c.id AND sub.topic_id = $%d AND sub.status = 'subscribed')", len(args))
	}
	return where, args, true, nil
}

// skipReasonSQL is an expression over contacts c: why this contact must not
// be mailed, or an empty string.
func skipReasonSQL(settings CampaignSettings, broadcastID string, args []any) (string, []any) {
	expr := `CASE
		WHEN EXISTS (SELECT 1 FROM suppressions sup WHERE sup.project_id = c.project_id
			AND (sup.address = c.email_address OR sup.domain = split_part(c.email_address, '@', 2))) THEN '` + skipSuppressed + `'
		WHEN ` + contactOptedOutSQL + ` THEN '` + skipUnsubscribed + `'`
	if settings.FrequencyCap > 0 {
		args = append(args, broadcastID, settings.FrequencyDays, settings.FrequencyCap)
		n := len(args)
		expr += fmt.Sprintf(`
		WHEN (SELECT count(*) FROM broadcast_sends r WHERE r.contact_id = c.id AND r.status = 'queued'
			AND r.broadcast_id <> $%d AND r.created_at > now() - make_interval(days => $%d)) >= $%d THEN '`, n-2, n-1, n) + skipFrequencyCap + `'`
	}
	return expr + " ELSE '' END", args
}

func (s *Store) broadcastTemplate(ctx context.Context, q queryer, b Broadcast) (TemplateVersion, int, error) {
	var version int
	err := q.QueryRow(ctx, `SELECT current_version FROM templates WHERE project_id = $1 AND id = $2`, b.ProjectID, b.TemplateID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return TemplateVersion{}, 0, ErrNotFound
	}
	if err != nil {
		return TemplateVersion{}, 0, fmt.Errorf("read broadcast template: %w", err)
	}
	tpl, err := s.GetTemplateVersion(ctx, b.ProjectID, b.TemplateID, version)
	if err != nil {
		return TemplateVersion{}, 0, fmt.Errorf("read broadcast template version: %w", err)
	}
	return tpl, version, nil
}

// broadcastLinks mints one contact's signed consent links; empty without a
// public URL. The token names the broadcast so an opt-out is attributed.
func broadcastLinks(b Broadcast, contactID string, opts FanOutOptions) campaign.Links {
	if opts.PublicURL == "" || len(opts.TokenKey) == 0 {
		return campaign.Links{}
	}
	topicID := ""
	if b.TopicID != nil {
		topicID = *b.TopicID
	}
	tok := optintoken.Mint(opts.TokenKey, 90*24*time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeContact, ProjectID: b.ProjectID,
		ContactID: contactID, TopicID: topicID, BroadcastID: b.ID,
	})
	base := strings.TrimRight(opts.PublicURL, "/")
	return campaign.Links{Unsubscribe: base + "/unsubscribe/" + tok, Preferences: base + "/preferences/" + tok}
}

// renderBroadcast produces exactly what one recipient gets. It adds the
// campaign variables to vars.
func renderBroadcast(b Broadcast, tpl TemplateVersion, settings CampaignSettings, vars map[string]string, links campaign.Links, opts FanOutOptions) (render.Output, map[string]string, error) {
	headers := map[string]string{"X-Herald-Broadcast-ID": b.ID}
	if links.Unsubscribe != "" {
		headers["List-Unsubscribe"] = "<" + links.Unsubscribe + ">"
		headers["List-Unsubscribe-Post"] = "List-Unsubscribe=One-Click"
		vars["unsubscribe_url"] = links.Unsubscribe
		vars["preferences_url"] = links.Preferences
	}
	// A contact property of the same name keeps winning: it did before
	// these variables existed.
	for k, v := range map[string]string{"sender_name": settings.LegalName, "postal_address": settings.PostalAddress, "privacy_url": settings.PrivacyURL} {
		if _, taken := vars[k]; !taken && v != "" {
			vars[k] = v
		}
	}
	out, err := render.Render(render.Input{Subject: tpl.Subject, HTML: tpl.HTML, Text: tpl.Text, Format: tpl.Format}, vars)
	if err != nil {
		return out, nil, err
	}
	if b.UTM != nil && out.HTML != nil {
		tagged := b.UTM.Apply(*out.HTML, strings.TrimRight(opts.PublicURL, "/"))
		out.HTML = &tagged
	}
	if settings.AutoFooter {
		out.HTML, out.Text = campaign.AddFooter(out.HTML, out.Text, settings.identity(), links)
	}
	return out, headers, nil
}

// checkBroadcastGuard compares this broadcast's own complaint and bounce
// rates with the project's alert thresholds and returns a pause reason when
// one is exceeded.
func (s *Store) checkBroadcastGuard(ctx context.Context, tx pgx.Tx, b Broadcast) (string, map[string]any, error) {
	var sent, bounced, complained int
	var maxBounce, maxComplaint float64
	if err := tx.QueryRow(ctx, `
		SELECT count(e.id) FILTER (WHERE e.status IN ('sent', 'delivered', 'bounced', 'complained')),
			count(e.id) FILTER (WHERE e.status = 'bounced'), count(e.id) FILTER (WHERE e.status = 'complained'),
			(SELECT alert_bounce_rate FROM projects WHERE id = $2), (SELECT alert_complaint_rate FROM projects WHERE id = $2)
		FROM broadcast_sends bs JOIN emails e ON e.id = bs.email_id
		WHERE bs.broadcast_id = $1`, b.ID, b.ProjectID).Scan(&sent, &bounced, &complained, &maxBounce, &maxComplaint); err != nil {
		return "", nil, fmt.Errorf("check broadcast reputation: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE broadcasts SET guard_checked_at = now() WHERE id = $1`, b.ID); err != nil {
		return "", nil, fmt.Errorf("mark reputation check: %w", err)
	}
	if sent < guardMinSends {
		return "", nil, nil
	}
	over := func(n int, limit float64) bool { return n >= guardMinEvents && float64(n)/float64(sent) > limit }
	switch {
	case over(complained, maxComplaint):
		return PauseComplaint, map[string]any{"rate": float64(complained) / float64(sent), "threshold": maxComplaint, "sent": sent}, nil
	case over(bounced, maxBounce):
		return PauseBounce, map[string]any{"rate": float64(bounced) / float64(sent), "threshold": maxBounce, "sent": sent}, nil
	}
	return "", nil, nil
}

// PreflightAudience counts who the broadcast would reach right now.
type PreflightAudience struct {
	Matched         int `json:"matched"`
	Deliverable     int `json:"deliverable"`
	Suppressed      int `json:"suppressed"`
	Unsubscribed    int `json:"unsubscribed"`
	FrequencyCapped int `json:"frequency_capped"`
	RoleAddresses   int `json:"role_addresses"`
}

type PreflightSample struct {
	Subject string  `json:"subject"`
	HTML    *string `json:"html"`
	Text    *string `json:"text"`
}

// BroadcastPreflight is the readiness report for one broadcast.
type BroadcastPreflight struct {
	Ready    bool              `json:"ready"`
	Audience PreflightAudience `json:"audience"`
	Checks   []campaign.Check  `json:"checks"`
	Sample   *PreflightSample  `json:"sample"`
}

// Failed lists the ids of failing checks.
func (p BroadcastPreflight) Failed() []string {
	var out []string
	for _, c := range p.Checks {
		if c.Level == campaign.Fail {
			out = append(out, c.ID)
		}
	}
	return out
}

func (s *Store) PreflightBroadcast(ctx context.Context, projectID, broadcastID string, opts FanOutOptions) (BroadcastPreflight, error) {
	b, err := scanBroadcast(s.db.QueryRow(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 AND id = $2`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return BroadcastPreflight{}, ErrNotFound
	}
	if err != nil {
		return BroadcastPreflight{}, fmt.Errorf("read broadcast: %w", err)
	}
	settings, err := s.GetCampaignSettings(ctx, projectID)
	if err != nil {
		return BroadcastPreflight{}, err
	}
	return s.broadcastPreflight(ctx, s.db, b, settings, opts)
}

func (s *Store) broadcastPreflight(ctx context.Context, q queryer, b Broadcast, settings CampaignSettings, opts FanOutOptions) (BroadcastPreflight, error) {
	p := BroadcastPreflight{Checks: []campaign.Check{}}
	add := func(id, group, level, msg string) {
		p.Checks = append(p.Checks, campaign.Check{ID: id, Group: group, Level: level, Message: msg})
	}

	// --- audience
	where, args, ok, err := broadcastAudience(ctx, q, b)
	if err != nil {
		return p, err
	}
	var sampleID, sampleEmail string
	var sampleProps json.RawMessage
	if ok {
		skip, args := skipReasonSQL(settings, b.ID, args)
		args = append(args, roleAccounts)
		if err := q.QueryRow(ctx, `
			WITH a AS (SELECT c.id, `+skip+` AS skip, split_part(c.email_address, '@', 1) = ANY($`+fmt.Sprint(len(args))+`) AS role
				FROM contacts c WHERE `+where+`)
			SELECT count(*), count(*) FILTER (WHERE skip = ''), count(*) FILTER (WHERE skip = '`+skipSuppressed+`'),
				count(*) FILTER (WHERE skip = '`+skipUnsubscribed+`'), count(*) FILTER (WHERE skip = '`+skipFrequencyCap+`'),
				count(*) FILTER (WHERE skip = '' AND role), coalesce(min(id) FILTER (WHERE skip = ''), '') FROM a`, args...).Scan(
			&p.Audience.Matched, &p.Audience.Deliverable, &p.Audience.Suppressed, &p.Audience.Unsubscribed,
			&p.Audience.FrequencyCapped, &p.Audience.RoleAddresses, &sampleID); err != nil {
			return p, fmt.Errorf("count broadcast audience: %w", err)
		}
	}
	if sampleID != "" {
		if err := q.QueryRow(ctx, `SELECT email_address, properties FROM contacts WHERE id = $1`, sampleID).Scan(&sampleEmail, &sampleProps); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return p, fmt.Errorf("read sample contact: %w", err)
		}
	}
	switch {
	case !ok:
		add("audience", "audience", campaign.Fail, "The segment no longer exists.")
	case p.Audience.Deliverable == 0:
		add("audience", "audience", campaign.Fail, "Nobody would receive this right now.")
	default:
		add("audience", "audience", campaign.Pass, fmt.Sprintf("%d of %d matching contacts would receive it.", p.Audience.Deliverable, p.Audience.Matched))
	}
	if p.Audience.RoleAddresses > 0 {
		add("role_addresses", "audience", campaign.Warn, fmt.Sprintf("%d shared mailboxes such as info@ or admin@ are included. They rarely consented and draw complaints.", p.Audience.RoleAddresses))
	}
	usage, err := organizationUsage(ctx, q, b.ProjectID)
	if err != nil {
		return p, err
	}
	if usage.Limit != nil {
		if left := max(0, *usage.Limit-usage.Used); left < p.Audience.Deliverable {
			add("quota", "audience", campaign.Fail, fmt.Sprintf("The monthly limit leaves %d sends, so the broadcast would pause partway.", left))
		} else {
			add("quota", "audience", campaign.Pass, fmt.Sprintf("The monthly limit leaves %d sends.", left))
		}
	}
	projectUsage, err := projectMonthlyUsage(ctx, q, b.ProjectID)
	if err != nil {
		return p, err
	}
	if projectUsage.Limit != nil {
		if left := max(0, *projectUsage.Limit-projectUsage.Used); left < p.Audience.Deliverable {
			add("project_quota", "audience", campaign.Fail, fmt.Sprintf("The project's monthly limit leaves %d sends, so the broadcast would pause partway.", left))
		} else {
			add("project_quota", "audience", campaign.Pass, fmt.Sprintf("The project's monthly limit leaves %d sends.", left))
		}
	}
	if b.ThrottlePerHour == nil && p.Audience.Deliverable > 5000 {
		add("pacing", "audience", campaign.Warn, "A large send at full speed is hard to stop. Set an hourly pace so the reputation guard can act in time.")
	}

	// --- legal
	links := broadcastLinks(b, sampleID, opts)
	if b.TopicID != nil {
		add("consent", "legal", campaign.Pass, "Only contacts subscribed to the topic are included.")
	} else {
		add("consent", "legal", campaign.Warn, "No topic is set, so herald cannot show that these contacts agreed to marketing. Opted-out contacts are still excluded.")
	}
	if settings.LegalName == "" || settings.PostalAddress == "" {
		add("sender_identity", "legal", campaign.Fail, "Marketing email must name the sender and a postal address. Add both under Settings, Campaigns.")
	} else {
		add("sender_identity", "legal", campaign.Pass, "The sender's name and postal address are set.")
	}
	if settings.PrivacyURL == "" {
		add("privacy", "legal", campaign.Warn, "No privacy policy link is set.")
	} else {
		add("privacy", "legal", campaign.Pass, "The privacy policy link is set.")
	}

	// --- sender
	if err := s.preflightSender(ctx, b, add); err != nil {
		return p, err
	}

	// --- content
	tpl, _, err := s.broadcastTemplate(ctx, q, b)
	if errors.Is(err, ErrNotFound) {
		add("template", "content", campaign.Fail, "The template no longer exists.")
		p.Ready = false
		return p, nil
	}
	if err != nil {
		return p, err
	}
	vars := FlattenProperties(sampleProps)
	vars["email"] = sampleEmail
	if sampleID == "" {
		vars = placeholderVars(tpl)
	}
	out, _, rerr := renderBroadcast(b, tpl, settings, vars, links, opts)
	if rerr != nil {
		add("template", "content", campaign.Fail, "The template cannot be rendered for "+sampleEmail+": "+rerr.Error()+".")
	} else {
		add("template", "content", campaign.Pass, "The template renders with a real contact's data.")
		p.Sample = &PreflightSample{Subject: out.Subject, HTML: out.HTML, Text: out.Text}
		p.Checks = append(p.Checks, campaign.Lint(out.Subject, out.HTML, out.Text)...)
		if settings.PostalAddress != "" && settings.LegalName != "" && !settings.AutoFooter && !showsAddress(out, settings.PostalAddress) {
			add("address_shown", "legal", campaign.Fail, "The template does not show the postal address and the automatic footer is off.")
		}
	}
	switch {
	case links.Unsubscribe == "":
		add("unsubscribe", "legal", campaign.Fail, "Recipients cannot unsubscribe: HERALD_PUBLIC_URL is not set.")
	case rerr == nil && !allPartsUnsubscribe(out, links):
		add("unsubscribe", "legal", campaign.Fail, "The message has no visible unsubscribe link. Add {{unsubscribe_url}} or turn on the automatic footer.")
	case rerr == nil:
		add("unsubscribe", "legal", campaign.Pass, "A visible unsubscribe link and one-click headers are included.")
	}
	p.Ready = len(p.Failed()) == 0
	return p, nil
}

func allPartsUnsubscribe(out render.Output, l campaign.Links) bool {
	return (out.HTML == nil || campaign.HasUnsubscribe(*out.HTML, l)) && (out.Text == nil || campaign.HasUnsubscribe(*out.Text, l))
}

// showsAddress looks for the address's first line, which survives any
// reasonable formatting in a template.
func showsAddress(out render.Output, address string) bool {
	first, _, _ := strings.Cut(address, "\n")
	first, _, _ = strings.Cut(strings.TrimSpace(first), ",")
	for _, part := range []*string{out.HTML, out.Text} {
		if part != nil && strings.Contains(*part, first) {
			return true
		}
	}
	return false
}

// placeholderVars fills every template variable with its own name in
// brackets, for tests and previews without a real contact.
func placeholderVars(tpl TemplateVersion) map[string]string {
	vars := map[string]string{"email": "[email]"}
	for _, name := range tpl.Variables {
		vars[name] = "[" + name + "]"
	}
	return vars
}

func (s *Store) preflightSender(ctx context.Context, b Broadcast, add func(id, group, level, msg string)) error {
	name := b.From[strings.LastIndex(b.From, "@")+1:]
	dom, err := s.DomainByName(ctx, b.ProjectID, name)
	switch {
	case errors.Is(err, ErrNotFound):
		add("domain", "sender", campaign.Fail, name+" is not a domain in this project.")
		return nil
	case err != nil:
		return err
	case dom.Status != "verified" || !dom.Sending:
		add("domain", "sender", campaign.Fail, name+" is not verified for sending.")
	case dom.DNSDrift:
		add("domain", "sender", campaign.Fail, name+" lost required SPF, DKIM or DMARC records since it was verified.")
	default:
		add("domain", "sender", campaign.Pass, name+" is verified with SPF, DKIM and DMARC.")
	}
	if len(dom.Blocklisted) > 0 {
		add("blocklist", "sender", campaign.Fail, name+" is listed on "+strings.Join(dom.Blocklisted, ", ")+".")
	} else if dom.BlocklistCheckedAt != nil {
		add("blocklist", "sender", campaign.Pass, name+" is not on the checked blocklists.")
	}
	stats, err := s.EmailStats(ctx, b.ProjectID, "30d", StatsFilter{Domain: strings.ToLower(name)}, time.Now())
	if err != nil {
		return err
	}
	limits, err := s.GetAlertThresholds(ctx, b.ProjectID)
	if err != nil {
		return err
	}
	if t := stats.Totals; t.Sent >= guardMinSends {
		bounce, complaint := float64(t.Bounced)/float64(t.Sent), float64(t.Complained)/float64(t.Sent)
		msg := fmt.Sprintf("Last 30 days: %.2f%% bounced (limit %.2f%%), %.3f%% complained (limit %.3f%%).", bounce*100, limits.BounceRate*100, complaint*100, limits.ComplaintRate*100)
		if bounce > limits.BounceRate || complaint > limits.ComplaintRate {
			add("reputation", "sender", campaign.Warn, msg)
		} else {
			add("reputation", "sender", campaign.Pass, msg)
		}
	}
	return nil
}

// RenderBroadcastTest renders the broadcast for a colleague's inbox. It uses
// the recipient's own contact record when there is one and otherwise bracketed
// placeholders, so a test never discloses another contact's data. The consent
// links are inert: a test must not opt anyone out.
func (s *Store) RenderBroadcastTest(ctx context.Context, projectID, broadcastID, to string, opts FanOutOptions) (Broadcast, render.Output, error) {
	b, err := scanBroadcast(s.db.QueryRow(ctx, `SELECT `+broadcastColumns+` FROM broadcasts WHERE project_id = $1 AND id = $2`, projectID, broadcastID))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, render.Output{}, ErrNotFound
	}
	if err != nil {
		return b, render.Output{}, fmt.Errorf("read broadcast: %w", err)
	}
	settings, err := s.GetCampaignSettings(ctx, projectID)
	if err != nil {
		return b, render.Output{}, err
	}
	tpl, _, err := s.broadcastTemplate(ctx, s.db, b)
	if err != nil {
		return b, render.Output{}, err
	}
	vars := placeholderVars(tpl)
	vars["email"] = to
	if ct, err := s.GetContactByEmail(ctx, projectID, to); err == nil {
		for k, v := range FlattenProperties(ct.Properties) {
			vars[k] = v
		}
	} else if !errors.Is(err, ErrNotFound) {
		return b, render.Output{}, err
	}
	var links campaign.Links
	if base := strings.TrimRight(opts.PublicURL, "/"); base != "" {
		links = campaign.Links{Unsubscribe: base + "/unsubscribe/test", Preferences: base + "/preferences/test"}
	}
	out, _, err := renderBroadcast(b, tpl, settings, vars, links, opts)
	return b, out, err
}
