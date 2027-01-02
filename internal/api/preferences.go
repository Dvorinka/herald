package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// preferencesRequest carries the partial update: a nil field keeps its
// current value, so PUT merges instead of replacing the whole object.
type preferencesRequest struct {
	Theme    *string        `json:"theme"`
	Density  *string        `json:"density"`
	Timezone *string        `json:"timezone"`
	Locale   *string        `json:"locale"`
	UIPrefs  map[string]any `json:"ui_prefs"`
}

const maxUIPrefsBytes = 32 << 10

var allowedUIPrefKeys = map[string]bool{
	"overview_sections":   true,
	"pinned_nav":          true,
	"hidden_nav":          true,
	"accent":              true,
	"default_range":       true,
	"saved_email_filters": true,
}

func preferencesJSON(p store.UserPreferences) gin.H {
	ui := p.UIPrefs
	if ui == nil {
		ui = map[string]any{}
	}
	return gin.H{"theme": p.Theme, "density": p.Density, "timezone": p.Timezone, "locale": p.Locale, "ui_prefs": ui}
}

func (h *handlers) getPreferences(c *gin.Context) {
	prefs, err := h.store.GetUserPreferences(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your preferences. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, preferencesJSON(prefs))
}

func (h *handlers) updatePreferences(c *gin.Context) {
	var req preferencesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	current, err := h.store.GetUserPreferences(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your preferences. Try again shortly.")
		return
	}
	if req.Theme != nil {
		switch *req.Theme {
		case "system", "light", "dark":
			current.Theme = *req.Theme
		default:
			fail(c, http.StatusBadRequest, "invalid_request", "theme must be system, light or dark.")
			return
		}
	}
	if req.Density != nil {
		switch *req.Density {
		case "comfortable", "compact":
			current.Density = *req.Density
		default:
			fail(c, http.StatusBadRequest, "invalid_request", "density must be comfortable or compact.")
			return
		}
	}
	if req.Timezone != nil {
		tz := *req.Timezone
		if tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				fail(c, http.StatusBadRequest, "invalid_request", "timezone must be an IANA name such as Europe/Prague, or empty.")
				return
			}
		}
		current.Timezone = tz
	}
	if req.Locale != nil {
		switch *req.Locale {
		case "", "en", "cs":
			current.Locale = *req.Locale
		default:
			fail(c, http.StatusBadRequest, "invalid_request", "locale must be en or cs, or empty.")
			return
		}
	}
	if req.UIPrefs != nil {
		if current.UIPrefs == nil {
			current.UIPrefs = map[string]any{}
		}
		for k, v := range req.UIPrefs {
			if !allowedUIPrefKeys[k] {
				fail(c, http.StatusBadRequest, "invalid_request", "unknown ui_prefs key: "+k)
				return
			}
			current.UIPrefs[k] = v
		}
		encoded, err := json.Marshal(current.UIPrefs)
		if err != nil || len(encoded) > maxUIPrefsBytes {
			fail(c, http.StatusBadRequest, "invalid_request", "ui_prefs exceeds the 32 KiB limit.")
			return
		}
	}
	if err := h.store.SetUserPreferences(c.Request.Context(), userOf(c).ID, current); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save your preferences. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, preferencesJSON(current))
}

func (h *handlers) tokenKey() []byte {
	var k secret.Key
	if h.secretKeyring != nil {
		k = h.secretKeyring.DeriveSubkey("optintoken")
	} else {
		k = secret.DeriveSubkey(h.secretKey, "optintoken")
	}
	return k[:]
}

func (h *handlers) parseToken(token string) (optintoken.Claims, error) {
	for _, key := range h.secretKeyring.VerificationKeys(h.secretKey) {
		sub := secret.DeriveSubkey(key, "optintoken")
		if claims, err := optintoken.Parse(sub[:], token); err == nil {
			return claims, nil
		}
		if claims, err := optintoken.Parse(key[:], token); err == nil {
			return claims, nil
		}
	}
	return optintoken.Claims{}, optintoken.ErrInvalid
}

// registerPublicRoutes mounts the no-account pages a contact reaches from
// email links. They are deliberately outside /v1 (no API key, no session):
// the signed token in the path is the credential.
func (h *handlers) registerPublicRoutes(r *gin.Engine) {
	r.GET("/optin/confirm/:token", h.confirmOptIn)
	r.GET("/preferences/:token", h.showPreferences)
	r.POST("/preferences/:token", h.savePreferences)
	r.GET("/unsubscribe/:token", func(c *gin.Context) {
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Cache-Control", "no-store, private")
		c.Redirect(http.StatusSeeOther, "/preferences/"+url.PathEscape(c.Param("token")))
	})
	r.POST("/unsubscribe/:token", h.oneClickUnsubscribe)
	r.GET("/t/o/:token", h.trackOpen)
	r.GET("/t/c/:token", h.trackClick)
}

func publicPage(title, body string) string {
	return publicPageBranded(title, body, nil)
}

// publicPageBranded renders a hosted page; a project with a brand color
// uses it as the accent for headings, links and the button. The color is
// re-validated here before it reaches the stylesheet — a stored value that
// is not a strict #rrggbb hex color falls back to the default unbranded
// styling, so no raw CSS value is ever injected. A nil project (no project
// context, e.g. an invalid link) renders the default page unchanged.
func publicPageBranded(title, body string, project *store.Project) string {
	return publicPageIn("en", title, body, project)
}

func publicPageIn(lang, title, body string, project *store.Project) string {
	accent := "#111"
	if project != nil && project.BrandColor != nil && brandColorShape.MatchString(*project.BrandColor) {
		accent = *project.BrandColor
	}
	return "<!doctype html><html lang=\"" + lang + "\"><head><meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">" +
		"<meta name=\"robots\" content=\"noindex\">" +
		"<title>" + html.EscapeString(title) + "</title>" +
		"<style>body{font-family:system-ui,sans-serif;max-width:34rem;margin:3rem auto;padding:0 1rem;color:#111}" +
		"h1{color:" + accent + "}a{color:" + accent + "}" +
		"button{background:" + accent + ";color:#fff;border:0;padding:.6rem 1.2rem;border-radius:.375rem;cursor:pointer}" +
		"label{display:flex;gap:.6rem;align-items:center;min-height:2.75rem} input[type=checkbox]{width:1.15rem;height:1.15rem;accent-color:" + accent + "}" +
		"button{font:inherit;min-height:2.75rem} button.plain{background:none;color:" + accent + ";border:1px solid currentColor}" +
		"button:focus-visible,a:focus-visible,input:focus-visible{outline:3px solid " + accent + ";outline-offset:2px}" +
		".note{color:#555} .saved{border-left:4px solid " + accent + ";padding:.25rem 0 .25rem .9rem}" +
		"hr{border:0;border-top:1px solid #ddd;margin:2rem 0} footer{margin-top:2.5rem;font-size:.85rem;color:#555;white-space:pre-line}</style></head><body>" +
		body + "</body></html>"
}

// senderLabel is the brand name when the project sets one, else the generic
// wording the hosted pages used before per-project theming.
func senderLabel(project *store.Project) string {
	if project != nil && project.BrandName != nil && strings.TrimSpace(*project.BrandName) != "" {
		return *project.BrandName
	}
	return "This sender"
}

// projectBranding loads the project behind a hosted-page token for theming.
// Branding is cosmetic: any read failure degrades to the unbranded page
// rather than failing the page itself.
func (h *handlers) projectBranding(ctx context.Context, projectID string) *store.Project {
	p, err := h.store.ProjectByID(ctx, projectID)
	if err != nil {
		return nil
	}
	return &p
}

func (h *handlers) publicClaims(c *gin.Context, purpose string) (optintoken.Claims, bool) {
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-store, private")
	claims, err := h.parseToken(c.Param("token"))
	if err != nil || claims.Purpose != purpose {
		c.Data(http.StatusBadRequest, "text/html; charset=utf-8",
			[]byte(publicPage("Link no longer valid",
				"<h1>This link is no longer valid</h1><p class=\"note\">It may have expired. Request a new one from the email that sent you here.</p>")))
		return claims, false
	}
	return claims, true
}

func (h *handlers) confirmOptIn(c *gin.Context) {
	claims, ok := h.publicClaims(c, optintoken.PurposeConfirm)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	topic, err := h.store.GetTopic(ctx, claims.ProjectID, claims.TopicID)
	if err != nil {
		c.Data(http.StatusBadRequest, "text/html; charset=utf-8",
			[]byte(publicPage("Link no longer valid", "<h1>This link is no longer valid</h1>")))
		return
	}
	if _, err := h.store.ConfirmPendingSubscription(ctx, claims.ProjectID, claims.ContactID, claims.TopicID, store.EventActor{}, consentDetail(claims, "double_opt_in")); err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrSubscriptionNotPending) {
			c.Data(http.StatusBadRequest, "text/html; charset=utf-8",
				[]byte(publicPage("Link no longer valid", "<h1>This link is no longer valid</h1>")))
			return
		}
		h.log.ErrorContext(ctx, "confirm opt-in", "error", err)
		c.Data(http.StatusServiceUnavailable, "text/html; charset=utf-8",
			[]byte(publicPage("Unavailable", "<h1>Confirmation is unavailable right now</h1><p class=\"note\">Open the link again in a moment.</p>")))
		return
	}
	// Confirming is a fresh, explicit yes, so it outranks an older opt-out.
	if err := h.store.SetContactOptOut(ctx, claims.ProjectID, claims.ContactID, false, store.EventActor{}, consentDetail(claims, "double_opt_in")); err != nil {
		h.log.ErrorContext(ctx, "clear opt-out after confirmation", "error", err)
		c.Data(http.StatusServiceUnavailable, "text/html; charset=utf-8",
			[]byte(publicPage("Unavailable", "<h1>Confirmation is unavailable right now</h1><p class=\"note\">Open the link again in a moment.</p>")))
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8",
		[]byte(publicPageBranded("Subscribed",
			"<h1>You're subscribed</h1><p>You are now subscribed to "+html.EscapeString(topic.Name)+".</p>",
			h.projectBranding(ctx, claims.ProjectID))))
}

func (h *handlers) preferenceState(c *gin.Context) (store.Contact, []store.Topic, map[string]string, *store.Project, bool) {
	claims, ok := h.publicClaims(c, optintoken.PurposeContact)
	if !ok {
		return store.Contact{}, nil, nil, nil, false
	}
	ctx := c.Request.Context()
	contact, err := h.store.GetContact(ctx, claims.ProjectID, claims.ContactID)
	if err != nil {
		c.Data(http.StatusBadRequest, "text/html; charset=utf-8",
			[]byte(publicPage("Link no longer valid", "<h1>This link is no longer valid</h1>")))
		return contact, nil, nil, nil, false
	}
	topics, err := h.store.ListTopics(ctx, claims.ProjectID)
	if err != nil {
		c.Data(http.StatusServiceUnavailable, "text/html; charset=utf-8",
			[]byte(publicPage("Unavailable", "<h1>Preferences are unavailable right now</h1>")))
		return contact, nil, nil, nil, false
	}
	subs, err := h.store.ListSubscriptions(ctx, claims.ProjectID, claims.ContactID)
	if err != nil {
		c.Data(http.StatusServiceUnavailable, "text/html; charset=utf-8",
			[]byte(publicPage("Unavailable", "<h1>Preferences are unavailable right now</h1>")))
		return contact, nil, nil, nil, false
	}
	state := map[string]string{}
	for _, s := range subs {
		state[s.TopicID] = s.Status
	}
	return contact, topics, state, h.projectBranding(ctx, claims.ProjectID), true
}

// consentWords are the preference center's texts. The project's campaign
// locale picks one, matching the footer the recipient came from.
type consentWords struct {
	title, forAddress, forBrand, saved, save, leaveAll, leaveNote, isOut, rejoin, noTopics, privacy string
}

var consentText = map[string]consentWords{
	"en": {
		title: "Email preferences", forAddress: "For %s - choose which topics to receive.", forBrand: "For %s - choose which topics to receive from %s.",
		saved: "Your preferences were saved.", save: "Save preferences", leaveAll: "Unsubscribe from all marketing email",
		leaveNote: "You will still get messages about your account or orders.",
		isOut:     "You are unsubscribed from all marketing email.", rejoin: "Receive marketing email again",
		noTopics: "%s has no topics.", privacy: "Privacy policy",
	},
	"cs": {
		title: "Nastavení e-mailů", forAddress: "Pro %s - vyberte témata, která chcete dostávat.", forBrand: "Pro %s - vyberte témata, která chcete dostávat od %s.",
		saved: "Nastavení bylo uloženo.", save: "Uložit nastavení", leaveAll: "Odhlásit se ze všech marketingových e-mailů",
		leaveNote: "Zprávy o vašem účtu nebo objednávkách budete dostávat dál.",
		isOut:     "Jste odhlášeni ze všech marketingových e-mailů.", rejoin: "Znovu dostávat marketingové e-maily",
		noTopics: "%s nemá žádná témata.", privacy: "Ochrana osobních údajů",
	},
}

func (h *handlers) showPreferences(c *gin.Context) {
	contact, topics, state, project, ok := h.preferenceState(c)
	if !ok {
		return
	}
	// The legal details are an addition to the page, never a reason to
	// withhold the opt-out: a failed read shows the page without them.
	settings, err := h.store.GetCampaignSettings(c.Request.Context(), contact.ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read campaign settings", "error", err)
	}
	lang := settings.Locale
	w, known := consentText[lang]
	if !known {
		lang, w = "en", consentText["en"]
	}
	esc := html.EscapeString
	out := contact.Unsubscribed()

	var b strings.Builder
	b.WriteString("<h1>" + w.title + "</h1>")
	if c.Query("saved") != "" {
		b.WriteString("<p class=\"saved\" role=\"status\">" + w.saved + "</p>")
	}
	if project != nil && project.BrandName != nil && strings.TrimSpace(*project.BrandName) != "" {
		b.WriteString("<p class=\"note\">" + fmt.Sprintf(w.forBrand, esc(contact.EmailAddress), esc(*project.BrandName)) + "</p>")
	} else {
		b.WriteString("<p class=\"note\">" + fmt.Sprintf(w.forAddress, esc(contact.EmailAddress)) + "</p>")
	}
	if out {
		b.WriteString("<p><strong>" + w.isOut + "</strong></p>")
	}
	form := "<form method=\"post\" action=\"/preferences/" + esc(c.Param("token")) + "\">"
	b.WriteString(form)
	for _, t := range topics {
		checked := ""
		if !out && state[t.ID] == "subscribed" {
			checked = " checked"
		}
		b.WriteString(fmt.Sprintf("<label><input type=\"checkbox\" name=\"topic_%s\" value=\"subscribed\"%s> %s</label>",
			esc(t.ID), checked, esc(t.Name)))
	}
	if len(topics) > 0 {
		b.WriteString("<p><button type=\"submit\">" + w.save + "</button></p>")
	} else {
		b.WriteString("<p class=\"note\">" + fmt.Sprintf(w.noTopics, esc(senderLabel(project))) + "</p>")
	}
	b.WriteString("</form>")
	switch {
	case !out:
		b.WriteString("<hr>" + form + "<button class=\"plain\" type=\"submit\" name=\"all\" value=\"unsubscribe\">" + w.leaveAll + "</button><p class=\"note\">" + w.leaveNote + "</p></form>")
	case len(topics) == 0:
		b.WriteString(form + "<button type=\"submit\" name=\"all\" value=\"subscribe\">" + w.rejoin + "</button></form>")
	}
	if settings.LegalName != "" || settings.PostalAddress != "" || settings.PrivacyURL != "" {
		b.WriteString("<footer>" + esc(strings.TrimSpace(settings.LegalName+"\n"+settings.PostalAddress)))
		if safeRedirectURL(settings.PrivacyURL) {
			b.WriteString("\n<a href=\"" + esc(settings.PrivacyURL) + "\" rel=\"noopener noreferrer\">" + w.privacy + "</a>")
		}
		b.WriteString("</footer>")
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(publicPageIn(lang, w.title, b.String(), project)))
}

// optOutEverywhere leaves every topic and records the project-wide opt-out,
// which also covers segment-only broadcasts and topics created later.
func (h *handlers) optOutEverywhere(ctx context.Context, claims optintoken.Claims, consent map[string]any) error {
	// The opt-out itself comes first: a failure below must not lose it.
	if err := h.store.SetContactOptOut(ctx, claims.ProjectID, claims.ContactID, true, store.EventActor{}, consent); err != nil {
		return err
	}
	topics, err := h.store.ListTopics(ctx, claims.ProjectID)
	if err != nil {
		return err
	}
	for _, t := range topics {
		if _, err := h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, t.ID, "unsubscribed", store.EventActor{}, consent); err != nil {
			return err
		}
	}
	return nil
}

// consentDetail is the evidence stored on a consent event: how the person
// chose, and which broadcast carried the link.
func consentDetail(claims optintoken.Claims, method string) map[string]any {
	detail := map[string]any{"method": method}
	if claims.BroadcastID != "" {
		detail["broadcast_id"] = claims.BroadcastID
	}
	return detail
}

func (h *handlers) savePreferences(c *gin.Context) {
	claims, ok := h.publicClaims(c, optintoken.PurposeContact)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	unavailable := func(err error) {
		h.log.ErrorContext(ctx, "save preferences", "error", err)
		c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("Preferences are unavailable right now."))
	}
	topics, err := h.store.ListTopics(ctx, claims.ProjectID)
	if err != nil {
		unavailable(err)
		return
	}
	if err := c.Request.ParseForm(); err != nil {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("Invalid preferences form."))
		return
	}
	chosen := map[string]bool{}
	for _, t := range topics {
		if c.PostForm("topic_"+t.ID) == "subscribed" {
			chosen[t.ID] = true
		}
	}
	detail := consentDetail(claims, "preference_center")
	all := c.PostForm("all")
	// Clearing every topic means the same as the button that says so.
	if all == "unsubscribe" || (all == "" && len(chosen) == 0) {
		if err := h.optOutEverywhere(ctx, claims, detail); err != nil {
			unavailable(err)
			return
		}
	} else {
		if err := h.store.SetContactOptOut(ctx, claims.ProjectID, claims.ContactID, false, store.EventActor{}, detail); err != nil {
			unavailable(err)
			return
		}
		for _, t := range topics {
			status := "unsubscribed"
			if chosen[t.ID] {
				status = "subscribed"
			}
			if _, err := h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, t.ID, status, store.EventActor{}, detail); err != nil {
				unavailable(err)
				return
			}
		}
	}
	c.Redirect(http.StatusSeeOther, "/preferences/"+url.PathEscape(c.Param("token"))+"?saved=1")
}

// oneClickUnsubscribe is the RFC 8058 endpoint: a POST with
// List-Unsubscribe-Post set unsubscribes without further confirmation.
func (h *handlers) oneClickUnsubscribe(c *gin.Context) {
	claims, err := h.parseToken(c.Param("token"))
	if err != nil || claims.Purpose != optintoken.PurposeContact {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
		return
	}
	ctx := c.Request.Context()
	detail := consentDetail(claims, "one_click")
	if claims.TopicID != "" {
		_, err = h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, claims.TopicID, "unsubscribed", store.EventActor{}, detail)
		if errors.Is(err, store.ErrTopicNotFound) {
			// The topic was deleted after the send: honor the opt-out anyway.
			err = h.optOutEverywhere(ctx, claims, detail)
		}
	} else {
		err = h.optOutEverywhere(ctx, claims, detail)
	}
	if errors.Is(err, store.ErrNotFound) {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "one-click unsubscribe", "error", err)
		c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("Unsubscribe is unavailable right now."))
		return
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte("You have been unsubscribed."))
}

// --- Double opt-in request (API) ------------------------------------------

type optInRequest struct {
	TemplateID string `json:"template_id"`
	From       string `json:"from"`
}

func (h *handlers) requestOptIn(c *gin.Context) {
	if h.publicURL == "" {
		fail(c, http.StatusUnprocessableEntity, "public_url_not_configured",
			"Set HERALD_PUBLIC_URL so confirmation links can be built.")
		return
	}
	var req optInRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid opt-in JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	contact, err := h.store.GetContact(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start opt-in. Try again shortly.")
		return
	}
	topic, err := h.store.GetTopic(ctx, projectID, c.Param("topic_id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no topic with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start opt-in. Try again shortly.")
		return
	}
	subs, err := h.store.ListSubscriptions(ctx, projectID, contact.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start opt-in. Try again shortly.")
		return
	}
	for _, s := range subs {
		if s.TopicID == topic.ID && s.Status == "subscribed" {
			fail(c, http.StatusConflict, "already_subscribed", "The contact is already subscribed to this topic.")
			return
		}
	}
	tpl, err := h.store.GetTemplate(ctx, projectID, req.TemplateID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusBadRequest, "invalid_request", "template_id does not exist in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start opt-in. Try again shortly.")
		return
	}
	from, msg := normalizeContactEmail(req.From)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", "from must be a valid email address.")
		return
	}
	token := optintoken.Mint(h.tokenKey(), 7*24*time.Hour, optintoken.Claims{
		Purpose: optintoken.PurposeConfirm, ProjectID: projectID,
		ContactID: contact.ID, TopicID: topic.ID,
	})
	confirmURL := h.publicURL + "/optin/confirm/" + token
	out, err := render.Render(render.Input{Subject: tpl.Subject, HTML: tpl.HTML, Text: tpl.Text, Format: tpl.Format},
		map[string]string{"email": contact.EmailAddress, "topic": topic.Name, "confirm_url": confirmURL})
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "The confirmation template cannot be rendered with the opt-in variables: "+err.Error())
		return
	}
	if strings.ContainsAny(out.Subject, "\r\n") || len(out.Subject) > 998 {
		fail(c, http.StatusBadRequest, "invalid_subject", "The rendered confirmation subject must not contain newlines or exceed 998 bytes.")
		return
	}
	mode := keyOf(c).Mode
	if mode == "" {
		mode = string(apikey.Live)
	}
	if mode != string(apikey.Test) {
		if rerr := h.senderDomainGate(ctx, projectID, mode, from, nil); rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		if over, err := h.store.OrgQuotaExceeded(ctx, projectID); err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the confirmation email. Try again shortly.")
			return
		} else if over {
			fail(c, http.StatusTooManyRequests, "org_quota_exceeded", "This organization has reached its monthly message limit.")
			return
		}
		if over, err := h.store.ProjectQuotaExceeded(ctx, projectID); err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the confirmation email. Try again shortly.")
			return
		} else if over {
			fail(c, http.StatusTooManyRequests, "project_quota_exceeded", "This project has reached its monthly message limit.")
			return
		}
	}
	if _, err := h.store.SetSubscription(ctx, projectID, contact.ID, topic.ID, "pending", actorOf(c)); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start opt-in. Try again shortly.")
		return
	}
	hits, err := h.store.SuppressedAddresses(ctx, projectID, []string{contact.EmailAddress})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the confirmation email. Try again shortly.")
		return
	}
	in := store.CreateEmailInput{
		ProjectID: projectID, Mode: mode, Sender: from, Subject: out.Subject, HTML: out.HTML, Text: out.Text,
		To: []string{contact.EmailAddress}, APIKeyID: sendingKeyID(c), ActorUserID: actorUserID(c),
		Tags: map[string]string{"optin": topic.ID},
	}
	if sup, blocked := hits[contact.EmailAddress]; blocked {
		in.To = nil
		in.Dropped = map[string]store.Suppression{contact.EmailAddress: sup}
	}
	if _, _, err := h.store.CreateEmail(ctx, in); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the confirmation email. Try again shortly.")
		return
	}
	c.Status(http.StatusAccepted)
}

func (h *handlers) registerOptInRoute(v1 *gin.RouterGroup) {
	v1.POST("/contacts/:id/subscriptions/:topic_id/optin-request", need(apikey.ContactsWrite), h.requestOptIn)
}
