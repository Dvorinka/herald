package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

// preferencesRequest carries the partial update: a nil field keeps its
// current value, so PUT merges instead of replacing the whole object.
type preferencesRequest struct {
	Theme    *string `json:"theme"`
	Density  *string `json:"density"`
	Timezone *string `json:"timezone"`
	Locale   *string `json:"locale"`
}

func preferencesJSON(p store.UserPreferences) gin.H {
	return gin.H{"theme": p.Theme, "density": p.Density, "timezone": p.Timezone, "locale": p.Locale}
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
	if err := h.store.SetUserPreferences(c.Request.Context(), userOf(c).ID, current); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save your preferences. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, preferencesJSON(current))
}

func (h *handlers) tokenKey() []byte {
	k := h.secretKey
	return k[:]
}

func (h *handlers) parseToken(token string) (optintoken.Claims, error) {
	for _, key := range h.secretKeyring.VerificationKeys(h.secretKey) {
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
		c.Redirect(http.StatusSeeOther, "/preferences/"+c.Param("token"))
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
	accent := "#111"
	if project != nil && project.BrandColor != nil && brandColorShape.MatchString(*project.BrandColor) {
		accent = *project.BrandColor
	}
	return "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">" +
		"<title>" + html.EscapeString(title) + "</title>" +
		"<style>body{font-family:system-ui,sans-serif;max-width:34rem;margin:3rem auto;padding:0 1rem;color:#111}" +
		"h1{color:" + accent + "}a{color:" + accent + "}" +
		"button{background:" + accent + ";color:#fff;border:0;padding:.6rem 1.2rem;border-radius:.375rem;cursor:pointer}" +
		"label{display:block;padding:.5rem 0} .note{color:#555}</style></head><body>" +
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
	if _, err := h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, claims.TopicID, "subscribed", store.EventActor{}); err != nil {
		c.Data(http.StatusBadRequest, "text/html; charset=utf-8",
			[]byte(publicPage("Link no longer valid", "<h1>This link is no longer valid</h1>")))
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

func (h *handlers) showPreferences(c *gin.Context) {
	contact, topics, state, project, ok := h.preferenceState(c)
	if !ok {
		return
	}
	var b strings.Builder
	b.WriteString("<h1>Email preferences</h1>")
	if c.Query("saved") != "" {
		b.WriteString("<p>Your preferences were saved.</p>")
	}
	if project != nil && project.BrandName != nil && strings.TrimSpace(*project.BrandName) != "" {
		b.WriteString(fmt.Sprintf("<p class=\"note\">For %s — choose which topics to receive from %s.</p>", html.EscapeString(contact.EmailAddress), html.EscapeString(*project.BrandName)))
	} else {
		b.WriteString(fmt.Sprintf("<p class=\"note\">For %s — choose which topics to receive.</p>", html.EscapeString(contact.EmailAddress)))
	}
	b.WriteString(fmt.Sprintf("<form method=\"post\" action=\"/preferences/%s\">", html.EscapeString(c.Param("token"))))
	for _, t := range topics {
		checked := ""
		if state[t.ID] == "subscribed" {
			checked = " checked"
		}
		b.WriteString(fmt.Sprintf("<label><input type=\"checkbox\" name=\"topic_%s\" value=\"subscribed\"%s> %s</label>",
			html.EscapeString(t.ID), checked, html.EscapeString(t.Name)))
	}
	if len(topics) == 0 {
		b.WriteString(fmt.Sprintf("<p class=\"note\">%s has no topics.</p>", html.EscapeString(senderLabel(project))))
	}
	b.WriteString("<p><button type=\"submit\">Save preferences</button></p></form>")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(publicPageBranded("Email preferences", b.String(), project)))
}

func (h *handlers) savePreferences(c *gin.Context) {
	claims, ok := h.publicClaims(c, optintoken.PurposeContact)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	topics, err := h.store.ListTopics(ctx, claims.ProjectID)
	if err != nil {
		c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("Preferences are unavailable right now."))
		return
	}
	if err := c.Request.ParseForm(); err != nil {
		c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("Invalid preferences form."))
		return
	}
	for _, t := range topics {
		status := "unsubscribed"
		if c.PostForm("topic_"+t.ID) == "subscribed" {
			status = "subscribed"
		}
		if _, err := h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, t.ID, status, store.EventActor{}); err != nil {
			h.log.ErrorContext(ctx, "save preferences", "error", err)
			c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("Preferences are unavailable right now."))
			return
		}
	}
	c.Redirect(http.StatusSeeOther, "/preferences/"+c.Param("token")+"?saved=1")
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
	if claims.TopicID != "" {
		if _, err := h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, claims.TopicID, "unsubscribed", store.EventActor{}); err != nil {
			c.Data(http.StatusBadRequest, "text/plain; charset=utf-8", []byte("This link is no longer valid."))
			return
		}
	} else {
		topics, err := h.store.ListTopics(ctx, claims.ProjectID)
		if err != nil {
			c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("Unsubscribe is unavailable right now."))
			return
		}
		for _, t := range topics {
			if _, err := h.store.SetSubscription(ctx, claims.ProjectID, claims.ContactID, t.ID, "unsubscribed", store.EventActor{}); err != nil {
				c.Data(http.StatusServiceUnavailable, "text/plain; charset=utf-8", []byte("Unsubscribe is unavailable right now."))
				return
			}
		}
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
		ProjectID: projectID, Sender: from, Subject: out.Subject, HTML: out.HTML, Text: out.Text,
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
