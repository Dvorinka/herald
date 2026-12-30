package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/nyaruka/phonenumbers"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/smsprovider"
	"github.com/Dvorinka/herald/internal/store"
)

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func parseScheduledSMSAt(raw *string) (*time.Time, bool) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(*raw))
	if err != nil || !t.After(time.Now()) {
		return nil, false
	}
	t = t.UTC()
	return &t, true
}

func smsTemplateJSON(t store.SMSTemplate) gin.H {
	vars := t.Variables
	if vars == nil {
		vars = []string{}
	}
	return gin.H{
		"id": t.ID, "name": t.Name, "version": t.Version, "body": t.Body,
		"variables": vars, "created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
	}
}

func smsTemplateVersionJSON(v store.SMSTemplateVersion) gin.H {
	vars := v.Variables
	if vars == nil {
		vars = []string{}
	}
	return gin.H{"version": v.Version, "body": v.Body, "variables": vars, "created_at": v.CreatedAt}
}

func (h *handlers) renderSMSTemplate(ctx context.Context, projectID, templateID string, version int, vars map[string]string) (string, int, json.RawMessage, *requestError) {
	if msg := validateVariables(vars); msg != "" {
		return "", 0, nil, badRequest("invalid_variables", msg)
	}
	var body string
	var resolvedVersion int
	if version > 0 {
		v, err := h.store.GetSMSTemplateVersion(ctx, projectID, templateID, version)
		if errors.Is(err, store.ErrNotFound) {
			return "", 0, nil, &requestError{status: http.StatusNotFound, code: "sms_template_not_found", msg: "There is no such SMS template or version in this project."}
		}
		if err != nil {
			return "", 0, nil, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the SMS template. Try again shortly."}
		}
		body, resolvedVersion = v.Body, v.Version
	} else {
		t, err := h.store.GetSMSTemplate(ctx, projectID, templateID)
		if errors.Is(err, store.ErrNotFound) {
			return "", 0, nil, &requestError{status: http.StatusNotFound, code: "sms_template_not_found", msg: "There is no SMS template with that id in this project."}
		}
		if err != nil {
			return "", 0, nil, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the SMS template. Try again shortly."}
		}
		body, resolvedVersion = t.Body, t.Version
	}
	out, err := render.Render(render.Input{Text: &body}, vars)
	if err != nil {
		if rerr := h.renderRequestError(ctx, err); rerr != nil {
			return "", 0, nil, rerr
		}
	}
	if out.Text == nil || utf8.RuneCountInString(*out.Text) < 1 || utf8.RuneCountInString(*out.Text) > maxSMSBodyRunes {
		return "", 0, nil, badRequest("invalid_request", "rendered body must be 1–1600 characters.")
	}
	if vars == nil {
		vars = map[string]string{}
	}
	raw, _ := json.Marshal(vars)
	return *out.Text, resolvedVersion, raw, nil
}

// --- SMS templates ---

type createSMSTemplateRequest struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

func validSMSTemplateBody(body string) (string, bool) {
	if n := utf8.RuneCountInString(body); n < 1 || n > maxSMSBodyRunes {
		return "body must be 1–1600 characters.", false
	}
	if err := render.Validate(&body); err != nil {
		return "The template contains a malformed {{variable}} placeholder.", false
	}
	return "", true
}

func (h *handlers) createSMSTemplate(c *gin.Context) {
	var req createSMSTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS template JSON.")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		fail(c, http.StatusBadRequest, "invalid_request", "name must be 1–120 characters.")
		return
	}
	if msg, ok := validSMSTemplateBody(req.Body); !ok {
		fail(c, http.StatusBadRequest, "invalid_template", msg)
		return
	}
	t, err := h.store.CreateSMSTemplate(c.Request.Context(), keyOf(c).ProjectID, name, req.Body, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "sms_template_exists", "An SMS template with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the SMS template. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, smsTemplateJSON(t))
}

func (h *handlers) listSMSTemplates(c *gin.Context) {
	items, err := h.store.ListSMSTemplates(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list SMS templates. Try again shortly.")
		return
	}
	data := make([]gin.H, 0, len(items))
	for _, t := range items {
		data = append(data, smsTemplateJSON(t))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getSMSTemplate(c *gin.Context) {
	t, err := h.store.GetSMSTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_template_not_found", "There is no SMS template with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsTemplateJSON(t))
}

type updateSMSTemplateRequest struct {
	Name *string `json:"name"`
	Body *string `json:"body"`
}

func (h *handlers) updateSMSTemplate(c *gin.Context) {
	var req updateSMSTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS template JSON.")
		return
	}
	var name *string
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		if v == "" || utf8.RuneCountInString(v) > 120 {
			fail(c, http.StatusBadRequest, "invalid_request", "name must be 1–120 characters.")
			return
		}
		name = &v
	}
	if req.Body != nil {
		if msg, ok := validSMSTemplateBody(*req.Body); !ok {
			fail(c, http.StatusBadRequest, "invalid_template", msg)
			return
		}
	}
	if name == nil && req.Body == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Send name, body, or both.")
		return
	}
	t, err := h.store.UpdateSMSTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), name, req.Body, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "sms_template_exists", "An SMS template with that name already exists in this project.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_template_not_found", "There is no SMS template with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the SMS template. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsTemplateJSON(t))
}

func (h *handlers) deleteSMSTemplate(c *gin.Context) {
	err := h.store.DeleteSMSTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_template_not_found", "There is no SMS template with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the SMS template. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) listSMSTemplateVersions(c *gin.Context) {
	versions, err := h.store.ListSMSTemplateVersions(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_template_not_found", "There is no SMS template with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list SMS template versions. Try again shortly.")
		return
	}
	data := make([]gin.H, 0, len(versions))
	for _, v := range versions {
		data = append(data, smsTemplateVersionJSON(v))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

type previewSMSTemplateRequest struct {
	Variables map[string]string `json:"variables"`
	Version   int               `json:"version"`
}

func (h *handlers) previewSMSTemplate(c *gin.Context) {
	var req previewSMSTemplateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	body, version, _, rerr := h.renderSMSTemplate(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), req.Version, req.Variables)
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusOK, gin.H{"body": body, "version": version, "chars": utf8.RuneCountInString(body)})
}

// --- batch SMS ---

const maxBatchSMS = 100

type batchSMSRequest struct {
	Messages []sendSMSRequest `json:"messages"`
}

func (h *handlers) sendSMSBatch(c *gin.Context) {
	var req batchSMSRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an SMS batch.")
		return
	}
	if len(req.Messages) == 0 || len(req.Messages) > maxBatchSMS {
		fail(c, http.StatusBadRequest, "invalid_request", "A batch must contain between 1 and 100 messages.")
		return
	}
	projectID := keyOf(c).ProjectID
	ctx := c.Request.Context()
	results := make([]gin.H, len(req.Messages))
	for i := range req.Messages {
		item := req.Messages[i]
		if item.InReplyTo != nil && strings.TrimSpace(*item.InReplyTo) != "" {
			results[i] = batchError("invalid_request", "in_reply_to is not supported in a batch; use POST /v1/sms/messages.")
			continue
		}
		if n := utf8.RuneCountInString(item.IdempotencyKey); n > 255 {
			results[i] = batchError("invalid_idempotency_key", "idempotency_key may be at most 255 characters.")
			continue
		}
		metadata := item.Metadata
		if len(metadata) > 0 {
			if len(metadata) > maxSMSMetadataBytes {
				results[i] = batchError("invalid_request", "metadata must be at most 8192 bytes.")
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(metadata, &obj); err != nil || obj == nil {
				results[i] = batchError("invalid_request", "metadata must be a JSON object.")
				continue
			}
		}
		mediaURLs, mediaOK := h.validateSMSMediaURLs(ctx, item.MediaURLs)
		if !mediaOK {
			results[i] = batchError("invalid_request", "media_urls must be at most 10 public http(s) URLs, each at most 2048 characters.")
			continue
		}
		if item.To == nil {
			results[i] = batchError("invalid_request", "to must be an E.164 number like +14155550132.")
			continue
		}
		to, ok := normalizeE164(*item.To)
		if !ok {
			results[i] = batchError("invalid_request", "to must be an E.164 number like +14155550132.")
			continue
		}
		if !destinationAllowed(h.allowedDestPrefixes, to) {
			results[i] = batchError("destination_not_allowed", "Destination is blocked by this instance's HERALD_ALLOWED_DESTINATION_PREFIXES setting.")
			continue
		}
		var templateIDPtr *string
		var templateVersionPtr *int
		variables := json.RawMessage("{}")
		tid := ""
		if item.TemplateID != nil {
			tid = strings.TrimSpace(*item.TemplateID)
		}
		if tid != "" {
			if strings.TrimSpace(item.Body) != "" {
				results[i] = batchError("invalid_request", "Send either body or template_id, not both.")
				continue
			}
			rendered, version, vars, rerr := h.renderSMSTemplate(ctx, projectID, tid, derefInt(item.TemplateVersion), item.Variables)
			if rerr != nil {
				results[i] = batchError(rerr.code, rerr.msg)
				continue
			}
			item.Body = rendered
			templateIDPtr = &tid
			templateVersionPtr = &version
			variables = vars
		}
		if n := utf8.RuneCountInString(item.Body); n < 1 || n > maxSMSBodyRunes {
			results[i] = batchError("invalid_request", "body must be 1–1600 characters.")
			continue
		}
		scheduledAt, schedOK := parseScheduledSMSAt(item.ScheduledAt)
		if !schedOK {
			results[i] = batchError("invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
			continue
		}
		requestedSender := ""
		if item.SenderID != nil {
			requestedSender = strings.TrimSpace(*item.SenderID)
		}
		hits, err := h.store.SuppressedAddressesForChannel(ctx, projectID, "sms", []string{to})
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
			return
		}
		suppressed := false
		if sup, hit := hits[to]; hit && sup.Type == "sms" {
			suppressed = true
		}
		var senderID *string
		chosenKind := ""
		if requestedSender != "" {
			snd, err := h.store.GetSMSSender(ctx, projectID, requestedSender)
			if errors.Is(err, store.ErrNotFound) {
				results[i] = batchError("sms_sender_not_found", "No such SMS sender in this project.")
				continue
			}
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
				return
			}
			if !snd.Enabled && !suppressed {
				results[i] = batchError("invalid_request", "That SMS sender is disabled.")
				continue
			}
			senderID = &snd.ID
			chosenKind = snd.Kind
		} else if !suppressed {
			snd, err := h.store.FirstEnabledSMSSender(ctx, projectID)
			if errors.Is(err, store.ErrNotFound) {
				results[i] = batchError("no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.")
				continue
			}
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign an SMS sender. Try again shortly.")
				return
			}
			senderID = &snd.ID
			chosenKind = snd.Kind
		}
		if len(mediaURLs) > 0 && !suppressed && senderID != nil && !smsSenderSupportsMedia(chosenKind) {
			results[i] = batchError("unsupported_media", "MMS media_urls are only supported by twilio, plivo, telnyx and http senders.")
			continue
		}
		extraHash := ""
		if templateIDPtr != nil || scheduledAt != nil {
			rawExtra, _ := json.Marshal(map[string]any{"scheduled_at": scheduledAt, "template_id": templateIDPtr, "template_version": templateVersionPtr, "variables": json.RawMessage(variables)})
			extraHash = string(rawExtra)
		}
		hash := smsBodyHashFull(to, item.Body, requestedSender, metadata, mediaURLs, "", extraHash)
		if item.IdempotencyKey != "" {
			existing, found, err := h.store.FindIdempotentSMS(ctx, projectID, item.IdempotencyKey, hash)
			if errors.Is(err, store.ErrIdempotencyConflict) {
				results[i] = batchError("idempotency_conflict", "That idempotency_key was already used with a different payload.")
				continue
			}
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
				return
			}
			if found {
				results[i] = smsMessageJSON(existing)
				continue
			}
		}
		created, duplicate, err := h.store.CreateSMSMessage(ctx, store.CreateSMSInput{
			ProjectID: projectID, SenderID: senderID, ToNumber: to, Body: item.Body, MediaURLs: mediaURLs,
			IdempotencyKey: item.IdempotencyKey, IdempotencyHash: hash, Metadata: metadata,
			Suppressed: suppressed, Actor: actorOf(c), ScheduledAt: scheduledAt,
			TemplateID: templateIDPtr, TemplateVersion: templateVersionPtr, Variables: variables,
			DailyCap: h.smsDailyCap,
		})
		if errors.Is(err, store.ErrIdempotencyConflict) {
			results[i] = batchError("idempotency_conflict", "That idempotency_key was already used with a different payload.")
			continue
		}
		if errors.Is(err, store.ErrSMSDailyLimit) {
			results[i] = batchError("daily_cap_reached", smsDailyCapMessage)
			continue
		}
		if err != nil {
			results[i] = batchError("unavailable", "Could not queue the SMS. Try again shortly.")
			continue
		}
		_ = duplicate
		results[i] = smsMessageJSON(created)
	}
	c.JSON(http.StatusAccepted, gin.H{"data": results})
}

// --- carrier / number lookup ---

type smsLookupRequest struct {
	Number   string  `json:"number"`
	SenderID *string `json:"sender_id"`
}

func (h *handlers) lookupSMSNumber(c *gin.Context) {
	var req smsLookupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	raw := strings.TrimSpace(req.Number)
	number, ok := normalizeE164(raw)
	if !ok {
		c.JSON(http.StatusOK, gin.H{"input": raw, "valid": false, "e164": nil, "country_code": nil, "carrier": nil, "line_type": nil, "source": "validation", "reason": "not a valid E.164 number"})
		return
	}
	out := gin.H{"input": raw, "valid": true, "e164": number, "country_code": nullString(lookupCountryCode(number)), "carrier": nil, "line_type": nil, "source": "validation"}
	if req.SenderID == nil || strings.TrimSpace(*req.SenderID) == "" {
		c.JSON(http.StatusOK, out)
		return
	}
	snd, err := h.store.GetSMSSender(c.Request.Context(), keyOf(c).ProjectID, strings.TrimSpace(*req.SenderID))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
		return
	}
	creds, err := h.openSMSCreds(snd)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
		return
	}
	guard := h.webhookGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	adapter, err := smsprovider.NewForSender(snd, creds, guard.HTTPClient(15*time.Second))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "This sender is not configured completely enough to look up numbers: "+err.Error())
		return
	}
	ls, ok := adapter.(smsprovider.LookupSender)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "This sender kind does not support carrier lookup; omit sender_id for offline E.164 validation.")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	res, err := ls.Lookup(ctx, number)
	if err != nil {
		fail(c, http.StatusBadGateway, "sms_lookup_failed", "The carrier lookup failed: "+err.Error())
		return
	}
	out["source"] = snd.Kind
	if res.CountryCode != "" {
		out["country_code"] = res.CountryCode
	}
	if res.Carrier != "" {
		out["carrier"] = res.Carrier
	}
	if res.LineType != "" {
		out["line_type"] = res.LineType
	}
	if !res.Valid {
		out["valid"] = false
		out["reason"] = "the carrier lookup did not recognize this number"
	}
	c.JSON(http.StatusOK, out)
}

// lookupCountryCode derives the ISO 3166-1 alpha-2 country from an E.164
// number offline, matching the country_code shape Twilio/Telnyx return.
func lookupCountryCode(number string) string {
	pn, err := phonenumbers.Parse(number, "ZZ")
	if err != nil || pn == nil {
		return ""
	}
	return phonenumbers.GetRegionCodeForNumber(pn)
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// --- SMS broadcasts ---

func smsBroadcastJSON(b store.SMSBroadcast) gin.H {
	vars := b.Variables
	if len(vars) == 0 {
		vars = json.RawMessage("{}")
	}
	var varsAny any
	_ = json.Unmarshal(vars, &varsAny)
	return gin.H{
		"id": b.ID, "name": b.Name, "body": b.Body, "status": b.Status,
		"sender_id": nullablePtr(b.SenderID), "scheduled_at": nullableTimePtr(b.ScheduledAt),
		"template_id": nullablePtr(b.TemplateID), "template_version": nullableIntPtr(b.TemplateVersion),
		"variables": varsAny, "counts": b.Counts, "created_at": b.CreatedAt, "updated_at": b.UpdatedAt,
	}
}

func nullableIntPtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullableTimePtr(p *time.Time) any {
	if p == nil {
		return nil
	}
	return *p
}

type createSMSBroadcastRequest struct {
	Name            string            `json:"name"`
	Body            string            `json:"body"`
	TemplateID      *string           `json:"template_id"`
	TemplateVersion *int              `json:"template_version"`
	Variables       map[string]string `json:"variables"`
	SenderID        *string           `json:"sender_id"`
	Recipients      []string          `json:"recipients"`
	ScheduledAt     *string           `json:"scheduled_at"`
}

func (h *handlers) createSMSBroadcast(c *gin.Context) {
	var req createSMSBroadcastRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid SMS broadcast JSON.")
		return
	}
	projectID := keyOf(c).ProjectID
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		fail(c, http.StatusBadRequest, "invalid_request", "name must be 1–120 characters.")
		return
	}
	if len(req.Recipients) == 0 || len(req.Recipients) > 1000 {
		fail(c, http.StatusBadRequest, "invalid_request", "recipients must contain between 1 and 1000 E.164 numbers.")
		return
	}
	seen := map[string]bool{}
	recipients := make([]string, 0, len(req.Recipients))
	for _, raw := range req.Recipients {
		n, ok := normalizeE164(raw)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "Every recipient must be an E.164 number like +14155550132.")
			return
		}
		if !seen[n] {
			seen[n] = true
			recipients = append(recipients, n)
		}
	}
	for _, n := range recipients {
		if !h.requireDestinationAllowed(c, n) {
			return
		}
	}
	var templateIDPtr *string
	var templateVersionPtr *int
	variables := json.RawMessage("{}")
	tid := ""
	if req.TemplateID != nil {
		tid = strings.TrimSpace(*req.TemplateID)
	}
	body := req.Body
	if tid != "" {
		if strings.TrimSpace(body) != "" {
			fail(c, http.StatusBadRequest, "invalid_request", "Send either body or template_id, not both.")
			return
		}
		rendered, version, vars, rerr := h.renderSMSTemplate(c.Request.Context(), projectID, tid, derefInt(req.TemplateVersion), req.Variables)
		if rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		body = rendered
		templateIDPtr = &tid
		templateVersionPtr = &version
		variables = vars
	}
	if n := utf8.RuneCountInString(body); n < 1 || n > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "body must be 1–1600 characters.")
		return
	}
	var senderID *string
	if req.SenderID != nil && strings.TrimSpace(*req.SenderID) != "" {
		sid := strings.TrimSpace(*req.SenderID)
		if _, err := h.store.GetSMSSender(c.Request.Context(), projectID, sid); errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "sms_sender_not_found", "No such SMS sender in this project.")
			return
		} else if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
			return
		}
		senderID = &sid
	}
	scheduledAt, ok := parseScheduledSMSAt(req.ScheduledAt)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "scheduled_at must be a future RFC 3339 timestamp.")
		return
	}
	b, err := h.store.CreateSMSBroadcast(c.Request.Context(), projectID, name, body, templateIDPtr, templateVersionPtr, variables, senderID, recipients, scheduledAt, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the SMS broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, smsBroadcastJSON(b))
}

func (h *handlers) listSMSBroadcasts(c *gin.Context) {
	items, err := h.store.ListSMSBroadcasts(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list SMS broadcasts. Try again shortly.")
		return
	}
	data := make([]gin.H, 0, len(items))
	for _, b := range items {
		data = append(data, smsBroadcastJSON(b))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getSMSBroadcast(c *gin.Context) {
	b, err := h.store.GetSMSBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_broadcast_not_found", "There is no SMS broadcast with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS broadcast. Try again shortly.")
		return
	}
	recips, err := h.store.ListSMSBroadcastRecipients(c.Request.Context(), b.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list broadcast recipients. Try again shortly.")
		return
	}
	out := smsBroadcastJSON(b)
	out["recipients"] = recips
	c.JSON(http.StatusOK, out)
}

func (h *handlers) deleteSMSBroadcast(c *gin.Context) {
	err := h.store.DeleteSMSBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_broadcast_not_found", "There is no SMS broadcast with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrSMSBroadcastActive) {
		fail(c, http.StatusConflict, "sms_broadcast_active", "An active broadcast cannot be deleted; cancel it or leave it for history.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the SMS broadcast. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) sendSMSBroadcast(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	b, err := h.store.GetSMSBroadcast(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_broadcast_not_found", "There is no SMS broadcast with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS broadcast. Try again shortly.")
		return
	}
	recips, err := h.store.ListSMSBroadcastRecipients(ctx, b.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS broadcast recipients. Try again shortly.")
		return
	}
	for _, r := range recips {
		if !h.requireDestinationAllowed(c, r.ToNumber) {
			return
		}
	}
	dailyCap, err := h.store.EffectiveSMSDailyCap(ctx, projectID, h.smsDailyCap)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the SMS daily cap. Try again shortly.")
		return
	}
	if dailyCap > 0 {
		today, err := h.store.CountSMSMessagesSince(ctx, projectID, time.Now().UTC().Truncate(24*time.Hour))
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the SMS daily cap. Try again shortly.")
			return
		}
		if today+len(recips) > dailyCap {
			fail(c, http.StatusTooManyRequests, "daily_cap_reached", smsDailyCapMessage)
			return
		}
	}
	b, err = h.store.SendSMSBroadcast(ctx, projectID, b.ID, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_broadcast_not_found", "There is no SMS broadcast with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrSMSBroadcastNotSendable) {
		fail(c, http.StatusConflict, "sms_broadcast_not_sendable", "Only a draft or scheduled broadcast can be sent.")
		return
	}
	if errors.Is(err, store.ErrNoSMSSender) {
		fail(c, http.StatusBadRequest, "no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not send the SMS broadcast. Try again shortly.")
		return
	}
	recips, err = h.store.ListSMSBroadcastRecipients(ctx, b.ID)
	if err != nil {
		recips = nil
	}
	out := smsBroadcastJSON(b)
	out["recipients"] = recips
	c.JSON(http.StatusOK, out)
}

func (h *handlers) cancelSMSBroadcast(c *gin.Context) {
	b, err := h.store.CancelSMSBroadcast(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "sms_broadcast_not_found", "There is no SMS broadcast with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrSMSBroadcastNotCancelable) {
		fail(c, http.StatusConflict, "sms_broadcast_not_cancelable", "Only a draft or scheduled broadcast can be canceled.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel the SMS broadcast. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, smsBroadcastJSON(b))
}
