package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

var appEventName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)

// validAppEventName checks the dotted-lowercase shape and keeps apps out
// of herald's reserved system namespaces.
func validAppEventName(name string) bool {
	if len(name) < 3 || len(name) > 100 || !appEventName.MatchString(name) {
		return false
	}
	for _, prefix := range []string{"email.", "inbound.", "contact.", "broadcast.", "webhook.", "domain."} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}

type ingestEventRequest struct {
	Name         string          `json:"name"`
	ContactID    *string         `json:"contact_id"`
	EmailAddress *string         `json:"email_address"`
	Properties   json.RawMessage `json:"properties"`
}

func (h *handlers) ingestEvent(c *gin.Context) {
	var req ingestEventRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid event JSON.")
		return
	}
	if !validAppEventName(req.Name) {
		fail(c, http.StatusBadRequest, "invalid_request", "name must be a dotted lowercase event name like user.signed_up and must not use a reserved system prefix.")
		return
	}
	if (req.ContactID == nil) == (req.EmailAddress == nil) {
		fail(c, http.StatusBadRequest, "invalid_request", "Give exactly one of contact_id or email_address.")
		return
	}
	if len(req.Properties) == 0 {
		req.Properties = json.RawMessage("{}")
	}
	var props map[string]any
	if err := json.Unmarshal(req.Properties, &props); err != nil || props == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "properties must be a JSON object.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	actor := actorOf(c)
	var contact store.Contact
	if req.ContactID != nil {
		ct, err := h.store.GetContact(ctx, projectID, *req.ContactID)
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the event. Try again shortly.")
			return
		}
		contact = ct
	} else {
		email, msg := normalizeContactEmail(*req.EmailAddress)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		ct, err := h.store.FindOrCreateContactByEmail(ctx, projectID, email, req.Properties, actor)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the event. Try again shortly.")
			return
		}
		contact = ct
	}

	ev, err := h.store.IngestAppEvent(ctx, projectID, req.Name, contact.ID, props, actor)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the event. Try again shortly.")
		return
	}
	triggered := h.fireTriggers(c, projectID, contact, req.Name, props)
	c.JSON(http.StatusAccepted, gin.H{"id": ev.ID, "contact_id": contact.ID, "triggered": triggered})
}

// fireTriggers evaluates enabled rules for one ingested event and queues
// their sends. Failures are logged, never fatal: the event is already stored.
func (h *handlers) fireTriggers(c *gin.Context, projectID string, contact store.Contact, eventName string, props map[string]any) int {
	ctx := c.Request.Context()
	triggers, err := h.store.ListEnabledTriggersForEvent(ctx, projectID, eventName)
	if err != nil {
		h.log.ErrorContext(ctx, "list triggers for event", "error", err, "event", eventName)
		return 0
	}
	if len(triggers) == 0 {
		return 0
	}
	var subs []store.Subscription
	subsLoaded := false
	subscribedTo := func(topicID string) bool {
		if !subsLoaded {
			subs, _ = h.store.ListSubscriptions(ctx, projectID, contact.ID)
			subsLoaded = true
		}
		for _, s := range subs {
			if s.TopicID == topicID && s.Status == "subscribed" {
				return true
			}
		}
		return false
	}
	vars := store.FlattenProperties(contact.Properties)
	for k, v := range store.FlattenProperties(reqPropsJSON(props)) {
		vars[k] = v
	}
	vars["email"] = contact.EmailAddress
	hits, err := h.store.SuppressedAddresses(ctx, projectID, []string{contact.EmailAddress})
	if err != nil {
		h.log.ErrorContext(ctx, "trigger suppression lookup", "error", err, "project_id", projectID)
		return 0
	}
	mode := keyOf(c).Mode
	if mode == "" {
		mode = string(apikey.Live)
	}
	live := mode != string(apikey.Test)

	triggered := 0
	for _, trg := range triggers {
		if !filterMatches(trg.Filter, props) {
			continue
		}
		if trg.TopicID != nil && !subscribedTo(*trg.TopicID) {
			continue
		}
		if live {
			if rerr := h.senderDomainGate(ctx, projectID, mode, trg.From, nil); rerr != nil {
				h.log.WarnContext(ctx, "trigger skipped by sender domain gate", "trigger", trg.ID, "code", rerr.code)
				continue
			}
			if over, err := h.store.OrgQuotaExceeded(ctx, projectID); err != nil || over {
				h.log.WarnContext(ctx, "trigger skipped by org quota", "trigger", trg.ID, "error", err, "over", over)
				continue
			}
			if over, err := h.store.ProjectQuotaExceeded(ctx, projectID); err != nil || over {
				h.log.WarnContext(ctx, "trigger skipped by project quota", "trigger", trg.ID, "error", err, "over", over)
				continue
			}
		}
		tpl, err := h.store.GetTemplate(ctx, projectID, trg.TemplateID)
		if err != nil {
			h.log.ErrorContext(ctx, "trigger template", "error", err, "trigger", trg.ID)
			continue
		}
		out, err := render.Render(render.Input{Subject: tpl.Subject, HTML: tpl.HTML, Text: tpl.Text, Format: tpl.Format}, vars)
		if err != nil {
			h.log.WarnContext(ctx, "trigger render skipped", "trigger", trg.ID, "error", err)
			continue
		}
		if strings.ContainsAny(out.Subject, "\r\n") || len(out.Subject) > 998 {
			h.log.WarnContext(ctx, "trigger skipped invalid rendered subject", "trigger", trg.ID)
			continue
		}
		in := store.CreateEmailInput{
			ProjectID: projectID, Mode: mode, Sender: trg.From, Subject: out.Subject, HTML: out.HTML, Text: out.Text,
			To: []string{contact.EmailAddress}, Tags: map[string]string{"trigger": trg.ID},
			TemplateID: &trg.TemplateID, TemplateVersion: &tpl.Version, Variables: vars,
			APIKeyID: sendingKeyID(c), ActorUserID: actorUserID(c),
		}
		if trg.DelaySeconds > 0 {
			when := time.Now().Add(time.Duration(trg.DelaySeconds) * time.Second)
			in.ScheduledAt = &when
		}
		if sup, blocked := hits[contact.EmailAddress]; blocked {
			in.To = nil
			in.Dropped = map[string]store.Suppression{contact.EmailAddress: sup}
		}
		if _, _, err := h.store.CreateEmail(ctx, in); err != nil {
			h.log.ErrorContext(ctx, "trigger send", "error", err, "trigger", trg.ID)
			continue
		}
		triggered++
	}
	return triggered
}

func reqPropsJSON(props map[string]any) json.RawMessage {
	raw, _ := json.Marshal(props)
	return raw
}

// filterMatches reports whether every filter entry equals the event
// property of the same key (JSON-decoded deep equality).
func filterMatches(filter json.RawMessage, props map[string]any) bool {
	if len(filter) == 0 {
		return true
	}
	var want map[string]any
	if err := json.Unmarshal(filter, &want); err != nil {
		return false
	}
	for k, v := range want {
		got, ok := props[k]
		if !ok || !reflect.DeepEqual(got, v) {
			return false
		}
	}
	return true
}

// --- Trigger CRUD ----------------------------------------------------------

func triggerJSON(t store.Trigger) gin.H {
	filter := t.Filter
	if len(filter) == 0 {
		filter = json.RawMessage("{}")
	}
	return gin.H{"id": t.ID, "name": t.Name, "event_name": t.EventName,
		"filter": json.RawMessage(filter), "template_id": t.TemplateID, "from": t.From,
		"topic_id": nullablePtr(t.TopicID), "delay_seconds": t.DelaySeconds,
		"enabled": t.Enabled, "created_at": t.CreatedAt, "updated_at": t.UpdatedAt}
}

type createTriggerRequest struct {
	Name         string          `json:"name"`
	EventName    string          `json:"event_name"`
	Filter       json.RawMessage `json:"filter"`
	TemplateID   string          `json:"template_id"`
	From         string          `json:"from"`
	TopicID      *string         `json:"topic_id"`
	DelaySeconds *int            `json:"delay_seconds"`
	Enabled      *bool           `json:"enabled"`
}

func (h *handlers) validateTriggerShape(c *gin.Context, name, eventName, templateID, from string, topicID *string, delay *int) (store.Trigger, string) {
	projectID := keyOf(c).ProjectID
	ctx := c.Request.Context()
	trg := store.Trigger{ProjectID: projectID}
	var msg string
	if trg.Name, msg = validTopicName(name); msg != "" {
		return trg, msg
	}
	if !validAppEventName(eventName) {
		return trg, "event_name must be a dotted lowercase event name like user.signed_up without a reserved system prefix."
	}
	trg.EventName = eventName
	if _, err := h.store.GetTemplate(ctx, projectID, templateID); errors.Is(err, store.ErrNotFound) {
		return trg, "template_id does not exist in this project."
	}
	trg.TemplateID = templateID
	f, msg := normalizeContactEmail(from)
	if msg != "" {
		return trg, "from must be a valid email address."
	}
	trg.From = f
	if topicID != nil {
		if _, err := h.store.GetTopic(ctx, projectID, *topicID); errors.Is(err, store.ErrNotFound) {
			return trg, "topic_id does not exist in this project."
		}
		trg.TopicID = topicID
	}
	if delay != nil {
		if *delay < 0 || *delay > 2592000 {
			return trg, "delay_seconds must be between 0 and 2592000."
		}
		trg.DelaySeconds = *delay
	}
	trg.Enabled = true
	return trg, ""
}

func (h *handlers) createTrigger(c *gin.Context) {
	var req createTriggerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid trigger JSON.")
		return
	}
	if len(req.Filter) == 0 {
		req.Filter = json.RawMessage("{}")
	}
	var filterObj map[string]any
	if err := json.Unmarshal(req.Filter, &filterObj); err != nil || filterObj == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "filter must be a JSON object.")
		return
	}
	trg, msg := h.validateTriggerShape(c, req.Name, req.EventName, req.TemplateID, req.From, req.TopicID, req.DelaySeconds)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	trg.Filter = req.Filter
	if req.Enabled != nil {
		trg.Enabled = *req.Enabled
	}
	created, err := h.store.CreateTrigger(c.Request.Context(), trg)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "trigger_exists", "A trigger with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the trigger. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, triggerJSON(created))
}

func (h *handlers) listTriggers(c *gin.Context) {
	items, err := h.store.ListTriggers(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list triggers. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, triggerJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getTrigger(c *gin.Context) {
	t, err := h.store.GetTrigger(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no trigger with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the trigger. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, triggerJSON(t))
}

type updateTriggerRequest struct {
	Name         *string         `json:"name"`
	EventName    *string         `json:"event_name"`
	Filter       json.RawMessage `json:"filter"`
	TemplateID   *string         `json:"template_id"`
	From         *string         `json:"from"`
	TopicID      **string        `json:"topic_id"`
	DelaySeconds *int            `json:"delay_seconds"`
	Enabled      *bool           `json:"enabled"`
}

func (h *handlers) updateTrigger(c *gin.Context) {
	var req updateTriggerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid trigger JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	// Validate supplied references before applying anything.
	if req.TemplateID != nil {
		if _, err := h.store.GetTemplate(ctx, projectID, *req.TemplateID); errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", "template_id does not exist in this project.")
			return
		}
	}
	if req.TopicID != nil && *req.TopicID != nil {
		if _, err := h.store.GetTopic(ctx, projectID, **req.TopicID); errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", "topic_id does not exist in this project.")
			return
		}
	}
	patch := store.TriggerPatch{TopicID: req.TopicID, DelaySeconds: req.DelaySeconds, Enabled: req.Enabled, Filter: req.Filter}
	if req.Name != nil {
		v, msg := validTopicName(*req.Name)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		patch.Name = &v
	}
	if req.EventName != nil {
		if !validAppEventName(*req.EventName) {
			fail(c, http.StatusBadRequest, "invalid_request", "event_name must be a dotted lowercase event name like user.signed_up without a reserved system prefix.")
			return
		}
		patch.EventName = req.EventName
	}
	if req.Filter != nil {
		var filterObj map[string]any
		if err := json.Unmarshal(req.Filter, &filterObj); err != nil || filterObj == nil {
			fail(c, http.StatusBadRequest, "invalid_request", "filter must be a JSON object.")
			return
		}
	}
	if req.TemplateID != nil {
		patch.TemplateID = req.TemplateID
	}
	if req.From != nil {
		v, msg := normalizeContactEmail(*req.From)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", "from must be a valid email address.")
			return
		}
		patch.From = &v
	}
	if req.DelaySeconds != nil && (*req.DelaySeconds < 0 || *req.DelaySeconds > 2592000) {
		fail(c, http.StatusBadRequest, "invalid_request", "delay_seconds must be between 0 and 2592000.")
		return
	}
	t, err := h.store.UpdateTrigger(ctx, projectID, c.Param("id"), patch)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no trigger with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "trigger_exists", "A trigger with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the trigger. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, triggerJSON(t))
}

func (h *handlers) deleteTrigger(c *gin.Context) {
	err := h.store.DeleteTrigger(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no trigger with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the trigger. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) listTriggerFirings(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	if _, err := h.store.GetTrigger(ctx, projectID, c.Param("id")); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no trigger with that id in this project.")
		return
	}
	items, next, err := h.store.ListTriggerFirings(ctx, projectID, c.Param("id"), c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list firings. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, emailSummary(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) registerTriggerRoutes(v1 *gin.RouterGroup) {
	v1.POST("/events", need(apikey.EventsSend), h.ingestEvent)
	v1.GET("/triggers", need(apikey.TriggersRead), h.listTriggers)
	v1.POST("/triggers", need(apikey.TriggersWrite), h.createTrigger)
	v1.GET("/triggers/:id", need(apikey.TriggersRead), h.getTrigger)
	v1.PATCH("/triggers/:id", need(apikey.TriggersWrite), h.updateTrigger)
	v1.DELETE("/triggers/:id", need(apikey.TriggersWrite), h.deleteTrigger)
	v1.GET("/triggers/:id/firings", need(apikey.TriggersRead), h.listTriggerFirings)
}
