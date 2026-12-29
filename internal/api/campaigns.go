package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/campaign"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) registerCampaignRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/campaigns", need(apikey.SettingsAdmin), h.getCampaignSettings)
	v1.PATCH("/settings/campaigns", need(apikey.SettingsAdmin), h.patchCampaignSettings)
}

func (h *handlers) getCampaignSettings(c *gin.Context) {
	out, err := h.store.GetCampaignSettings(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get campaign settings", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read campaign settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *handlers) patchCampaignSettings(c *gin.Context) {
	var req store.CampaignSettingsPatch
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid campaign settings JSON.")
		return
	}
	if req == (store.CampaignSettingsPatch{}) {
		fail(c, http.StatusBadRequest, "invalid_request", "Give at least one campaign setting to change.")
		return
	}
	out, err := h.store.PatchCampaignSettings(c.Request.Context(), keyOf(c).ProjectID, req, actorOf(c))
	if errors.Is(err, store.ErrInvalidCampaignSettings) {
		fail(c, http.StatusBadRequest, "invalid_request", "legal_name is one line of at most 200 characters, postal_address at most 500, privacy_url an http or https URL, locale en or cs, frequency_cap 0 to 1000 and frequency_days 1 to 365.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "set campaign settings", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update campaign settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *handlers) fanOutOptions() store.FanOutOptions {
	return store.FanOutOptions{PublicURL: h.publicURL, TokenKey: h.tokenKey()}
}

// campaignGate refuses to start or resume a broadcast with failing checks
// when the project requires them. A broadcast that does not exist, or whose
// status cannot take the action, passes: the transition itself answers 404 or
// 409, which must not be masked as a 422 check failure.
func (h *handlers) campaignGate(ctx context.Context, projectID, broadcastID, action string) *requestError {
	unavailable := &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the broadcast. Try again shortly."}
	cur, _, err := h.store.GetBroadcast(ctx, projectID, broadcastID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read broadcast before campaign checks", "error", err)
		return unavailable
	}
	canRun := (action == "start" && (cur.Status == "draft" || cur.Status == "scheduled")) ||
		(action == "resume" && cur.Status == "paused")
	if !canRun {
		return nil
	}
	settings, err := h.store.GetCampaignSettings(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "read campaign settings", "error", err)
		return unavailable
	}
	if !settings.RequireChecks {
		return nil
	}
	pre, err := h.store.PreflightBroadcast(ctx, projectID, broadcastID, h.fanOutOptions())
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		h.log.ErrorContext(ctx, "broadcast preflight", "error", err)
		return unavailable
	}
	var msgs []string
	for _, check := range pre.Checks {
		if check.Level == campaign.Fail {
			msgs = append(msgs, check.Message)
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return &requestError{status: http.StatusUnprocessableEntity, code: "campaign_checks_failed", msg: "This project requires campaign checks to pass: " + strings.Join(msgs, " ")}
}

const maxThrottlePerHour = 1_000_000

func validCampaignExtras(utm *campaign.UTM, throttle *int) string {
	if utm != nil {
		for _, v := range []string{utm.Source, utm.Medium, utm.Campaign} {
			if utf8.RuneCountInString(v) > 100 {
				return "utm values may each be at most 100 characters."
			}
		}
	}
	if throttle != nil && (*throttle < 1 || *throttle > maxThrottlePerHour) {
		return fmt.Sprintf("throttle_per_hour must be between 1 and %d.", maxThrottlePerHour)
	}
	return ""
}

func (h *handlers) broadcastFail(c *gin.Context, err error, verb string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id in this project.")
	case errors.Is(err, store.ErrBroadcastState):
		fail(c, http.StatusConflict, "broadcast_state_conflict", "Only a draft or scheduled broadcast can be changed.")
	default:
		h.log.ErrorContext(c.Request.Context(), verb+" broadcast", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not "+verb+" the broadcast. Try again shortly.")
	}
}

// updateBroadcast edits a broadcast that has not started. Omitted fields keep
// their value; null clears the nullable ones.
func (h *handlers) updateBroadcast(c *gin.Context) {
	var probe map[string]json.RawMessage
	if err := c.ShouldBindJSON(&probe); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid broadcast JSON.")
		return
	}
	if len(probe) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "Give at least one broadcast field to change.")
		return
	}
	raw, _ := json.Marshal(probe)
	var req createBroadcastRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid broadcast JSON.")
		return
	}
	set := func(name string) bool { _, ok := probe[name]; return ok }
	ctx, projectID := c.Request.Context(), keyOf(c).ProjectID
	cur, _, err := h.store.GetBroadcast(ctx, projectID, c.Param("id"))
	if err != nil {
		h.broadcastFail(c, err, "read")
		return
	}
	patch := store.BroadcastPatch{DraftOnly: true}
	if set("name") {
		name, msg := validTopicName(req.Name)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		patch.Name = &name
	}
	if set("from") {
		from, ok := h.broadcastFrom(c, req.From)
		if !ok {
			return
		}
		patch.From = &from
	}
	segmentID, topicID := cur.SegmentID, cur.TopicID
	if set("segment_id") {
		patch.SetSegment, patch.SegmentID, segmentID = true, req.SegmentID, req.SegmentID
	}
	if set("topic_id") {
		patch.SetTopic, patch.TopicID, topicID = true, req.TopicID, req.TopicID
	}
	if segmentID == nil && topicID == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "A broadcast needs a segment_id and/or topic_id audience.")
		return
	}
	for _, ref := range []struct {
		name  string
		check func() error
		on    bool
	}{
		{"template_id", func() error { _, err := h.store.GetTemplate(ctx, projectID, req.TemplateID); return err }, set("template_id")},
		{"segment_id", func() error { _, err := h.store.GetSegment(ctx, projectID, *req.SegmentID); return err }, req.SegmentID != nil},
		{"topic_id", func() error { _, err := h.store.GetTopic(ctx, projectID, *req.TopicID); return err }, req.TopicID != nil},
	} {
		if !ref.on {
			continue
		}
		if err := ref.check(); errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", ref.name+" does not exist in this project.")
			return
		} else if err != nil {
			h.broadcastFail(c, err, "update")
			return
		}
	}
	if set("template_id") {
		patch.TemplateID = &req.TemplateID
	}
	if msg := validCampaignExtras(req.UTM, req.ThrottlePerHour); msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	patch.SetUTM, patch.UTM = set("utm"), req.UTM
	patch.SetThrottle, patch.ThrottlePerHour = set("throttle_per_hour"), req.ThrottlePerHour
	if set("scheduled_at") {
		if req.ScheduledAt != nil && !req.ScheduledAt.After(time.Now()) {
			fail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be in the future.")
			return
		}
		patch.SetSchedule, patch.ScheduledAt = true, req.ScheduledAt
	}
	b, st, err := h.store.UpdateBroadcast(ctx, projectID, cur.ID, patch)
	if err != nil {
		h.broadcastFail(c, err, "update")
		return
	}
	c.JSON(http.StatusOK, broadcastJSON(b, st))
}

func (h *handlers) preflightBroadcast(c *gin.Context) {
	out, err := h.store.PreflightBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), h.fanOutOptions())
	if err != nil {
		h.broadcastFail(c, err, "check")
		return
	}
	c.JSON(http.StatusOK, out)
}

func (h *handlers) getBroadcastInsights(c *gin.Context) {
	b, _, err := h.store.GetBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if err != nil {
		h.broadcastFail(c, err, "read")
		return
	}
	out, err := h.store.BroadcastInsights(c.Request.Context(), b)
	if err != nil {
		h.broadcastFail(c, err, "read")
		return
	}
	c.JSON(http.StatusOK, out)
}

const maxTestRecipients = 5

// testBroadcast mails the rendered campaign to a few colleagues through the
// ordinary send path, so suppressions, quota and test-mode keys all apply.
func (h *handlers) testBroadcast(c *gin.Context) {
	var req struct {
		To []string `json:"to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid test-send JSON.")
		return
	}
	to := []string{}
	for _, raw := range req.To {
		addr, msg := normalizeContactEmail(raw)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", "to must contain valid email addresses.")
			return
		}
		to = append(to, addr)
	}
	if len(to) == 0 || len(to) > maxTestRecipients {
		fail(c, http.StatusBadRequest, "invalid_request", fmt.Sprintf("to must contain between 1 and %d addresses.", maxTestRecipients))
		return
	}
	ctx, key := c.Request.Context(), keyOf(c)
	data := []gin.H{}
	for _, addr := range to {
		b, out, err := h.store.RenderBroadcastTest(ctx, key.ProjectID, c.Param("id"), addr, h.fanOutOptions())
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no broadcast with that id, or its template no longer exists.")
			return
		}
		if err != nil {
			fail(c, http.StatusUnprocessableEntity, "invalid_template", "The template cannot be rendered: "+err.Error()+".")
			return
		}
		e, _, rerr := h.queueEmail(ctx, key.ProjectID, key.Mode, sendEmailRequest{
			From: b.From, To: []string{addr}, Subject: "[Test] " + out.Subject, HTML: out.HTML, Text: out.Text,
			Tags: map[string]string{"broadcast_test": b.ID},
		}, "", actorOf(c))
		if rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		data = append(data, gin.H{"to": addr, "email_id": e.ID, "status": e.Status})
	}
	c.JSON(http.StatusAccepted, gin.H{"data": data})
}
