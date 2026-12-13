package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

var routeDomainRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// validRouteMailbox validates one exact mailbox condition and returns it
// lowercased, or "" plus the rejection message.
func validRouteMailbox(v, field string) (string, string) {
	v = strings.TrimSpace(v)
	parsed, err := mail.ParseAddress(v)
	if err != nil || parsed.Name != "" || !strings.Contains(parsed.Address, "@") || len([]rune(v)) > 320 {
		return "", field + " must be an email address of at most 320 characters."
	}
	return strings.ToLower(parsed.Address), ""
}

// parseInboundRouteConditions validates the raw conditions object and
// returns the typed form, or "" plus the rejection message. Unknown keys
// are rejected, like segment definitions.
func parseInboundRouteConditions(raw json.RawMessage) (store.InboundRouteConditions, string) {
	var cond store.InboundRouteConditions
	if len(raw) == 0 {
		return cond, ""
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return cond, "conditions must be a JSON object."
	}
	for key := range top {
		switch key {
		case "recipient", "sender", "sender_domain", "subject_contains", "header":
		default:
			return cond, "conditions has an unknown condition: " + key + "."
		}
	}
	if err := json.Unmarshal(raw, &cond); err != nil {
		return cond, "conditions is not valid."
	}
	if cond.Recipient != "" {
		v, msg := validRouteMailbox(cond.Recipient, "conditions.recipient")
		if msg != "" {
			return cond, msg
		}
		cond.Recipient = v
	}
	if cond.Sender != "" {
		v, msg := validRouteMailbox(cond.Sender, "conditions.sender")
		if msg != "" {
			return cond, msg
		}
		cond.Sender = v
	}
	if cond.SenderDomain != "" {
		d := strings.ToLower(strings.TrimSpace(cond.SenderDomain))
		if len(d) > 253 || !routeDomainRE.MatchString(d) {
			return cond, "conditions.sender_domain must be a domain name."
		}
		cond.SenderDomain = d
	}
	if len([]rune(cond.SubjectContains)) > 200 {
		return cond, "conditions.subject_contains must be at most 200 characters."
	}
	if cond.Header != nil {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(top["header"], &keys); err != nil || keys == nil {
			return cond, "conditions.header must be an object."
		}
		for key := range keys {
			switch key {
			case "name", "value_contains":
			default:
				return cond, "conditions.header has an unknown field: " + key + "."
			}
		}
		name := strings.TrimSpace(cond.Header.Name)
		if name == "" || len([]rune(name)) > 200 || strings.ContainsAny(name, " \t\r\n:") {
			return cond, "conditions.header.name is required (at most 200 characters, no spaces or colon)."
		}
		cond.Header.Name = name
		if len([]rune(cond.Header.ValueContains)) > 1000 {
			return cond, "conditions.header.value_contains must be at most 1000 characters."
		}
	}
	return cond, ""
}

// parseInboundRouteActionConfig validates the raw action_config object.
func parseInboundRouteActionConfig(raw json.RawMessage) (store.InboundRouteActionConfig, string) {
	var cfg store.InboundRouteActionConfig
	if len(raw) == 0 {
		return cfg, ""
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return cfg, "action_config must be a JSON object."
	}
	for key := range top {
		switch key {
		case "endpoint_id", "forward_to":
		default:
			return cfg, "action_config has an unknown field: " + key + "."
		}
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, "action_config is not valid."
	}
	cfg.EndpointID = strings.TrimSpace(cfg.EndpointID)
	if strings.TrimSpace(cfg.ForwardTo) != "" {
		v, msg := validRouteMailbox(cfg.ForwardTo, "action_config.forward_to")
		if msg != "" {
			return cfg, msg
		}
		cfg.ForwardTo = v
	}
	return cfg, ""
}

func inboundRouteJSON(r store.InboundRoute) gin.H {
	condRaw, err := json.Marshal(r.Conditions)
	if err != nil {
		condRaw = json.RawMessage("{}")
	}
	cfgRaw, err := json.Marshal(r.ActionConfig)
	if err != nil {
		cfgRaw = json.RawMessage("{}")
	}
	return gin.H{"id": r.ID, "position": r.Position, "enabled": r.Enabled, "name": r.Name,
		"conditions": json.RawMessage(condRaw), "action": r.Action,
		"action_config": json.RawMessage(cfgRaw), "created_at": r.CreatedAt, "updated_at": r.UpdatedAt}
}

// validateInboundRouteAction checks the action/config pair against the
// project, or returns the rejection message. Config fields are
// exclusive to their action: endpoint_id only for webhook, forward_to
// only for forward.
func (h *handlers) validateInboundRouteAction(c *gin.Context, action string, cfg store.InboundRouteActionConfig) string {
	switch action {
	case "webhook":
		if cfg.ForwardTo != "" {
			return "action_config.forward_to is only valid for the forward action."
		}
		if cfg.EndpointID == "" {
			return "action_config.endpoint_id is required for the webhook action."
		}
		if _, err := h.store.GetWebhookEndpoint(c.Request.Context(), keyOf(c).ProjectID, cfg.EndpointID); errors.Is(err, store.ErrNotFound) {
			return "action_config.endpoint_id must be a webhook endpoint in this project."
		} else if err != nil {
			return "unavailable"
		}
	case "forward":
		if cfg.EndpointID != "" {
			return "action_config.endpoint_id is only valid for the webhook action."
		}
		if cfg.ForwardTo == "" {
			return "action_config.forward_to is required for the forward action."
		}
	case "store", "drop":
		if cfg.EndpointID != "" {
			return "action_config.endpoint_id is only valid for the webhook action."
		}
		if cfg.ForwardTo != "" {
			return "action_config.forward_to is only valid for the forward action."
		}
	default:
		return "action must be webhook, store, drop or forward."
	}
	return ""
}

type createInboundRouteRequest struct {
	Name         string          `json:"name"`
	Position     *int            `json:"position"`
	Enabled      *bool           `json:"enabled"`
	Conditions   json.RawMessage `json:"conditions"`
	Action       string          `json:"action"`
	ActionConfig json.RawMessage `json:"action_config"`
}

func (h *handlers) createInboundRoute(c *gin.Context) {
	var req createInboundRouteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound route JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	cond, msg := parseInboundRouteConditions(req.Conditions)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	cfg, msg := parseInboundRouteActionConfig(req.ActionConfig)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	if msg := h.validateInboundRouteAction(c, req.Action, cfg); msg != "" {
		if msg == "unavailable" {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not validate the webhook endpoint. Try again shortly.")
		} else {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
		}
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	r, err := h.store.CreateInboundRoute(c.Request.Context(), keyOf(c).ProjectID, name, req.Position, enabled, cond, req.Action, cfg)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound route. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, inboundRouteJSON(r))
}

func (h *handlers) listInboundRoutes(c *gin.Context) {
	items, err := h.store.ListInboundRoutes(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound routes. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, inboundRouteJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getInboundRoute(c *gin.Context) {
	r, err := h.store.GetInboundRoute(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound route with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound route. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, inboundRouteJSON(r))
}

type updateInboundRouteRequest struct {
	Name         *string         `json:"name"`
	Position     *int            `json:"position"`
	Enabled      *bool           `json:"enabled"`
	Conditions   json.RawMessage `json:"conditions"`
	Action       *string         `json:"action"`
	ActionConfig json.RawMessage `json:"action_config"`
}

func (h *handlers) updateInboundRoute(c *gin.Context) {
	var req updateInboundRouteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound route JSON.")
		return
	}
	if req.Name == nil && req.Position == nil && req.Enabled == nil && len(req.Conditions) == 0 && req.Action == nil && len(req.ActionConfig) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "Give at least one field to update.")
		return
	}
	current, err := h.store.GetInboundRoute(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound route with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound route. Try again shortly.")
		return
	}
	merged := current
	if req.Name != nil {
		name, msg := validTopicName(*req.Name)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		merged.Name = name
	}
	if req.Position != nil {
		merged.Position = *req.Position
	}
	if req.Enabled != nil {
		merged.Enabled = *req.Enabled
	}
	if len(req.Conditions) > 0 {
		cond, msg := parseInboundRouteConditions(req.Conditions)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		merged.Conditions = cond
	}
	if req.Action != nil {
		merged.Action = *req.Action
	}
	if len(req.ActionConfig) > 0 {
		cfg, msg := parseInboundRouteActionConfig(req.ActionConfig)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		merged.ActionConfig = cfg
	}
	if msg := h.validateInboundRouteAction(c, merged.Action, merged.ActionConfig); msg != "" {
		if msg == "unavailable" {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not validate the webhook endpoint. Try again shortly.")
		} else {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
		}
		return
	}
	updated, err := h.store.UpdateInboundRoute(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), merged)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound route with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the inbound route. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, inboundRouteJSON(updated))
}

func (h *handlers) deleteInboundRoute(c *gin.Context) {
	err := h.store.DeleteInboundRoute(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound route with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the inbound route. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

type testInboundRouteHeaderRequest struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type testInboundRouteRequest struct {
	Recipients []string                        `json:"recipients"`
	To         []string                        `json:"to"`
	From       string                          `json:"from"`
	Subject    string                          `json:"subject"`
	Headers    []testInboundRouteHeaderRequest `json:"headers"`
}

// testInboundRoute evaluates the project's enabled routing rules against
// a synthetic sample message. It reuses the production matcher
// (store.EvaluateInboundRoutes over a parsed shape built from the
// sample) and persists nothing: no message, no event.
func (h *handlers) testInboundRoute(c *gin.Context) {
	var req testInboundRouteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound route test JSON.")
		return
	}
	if len(req.Recipients) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "recipients must have at least one envelope recipient.")
		return
	}
	if len(req.Recipients) > 100 {
		fail(c, http.StatusBadRequest, "invalid_request", "recipients must have at most 100 entries.")
		return
	}
	envelope := make([]string, 0, len(req.Recipients))
	for _, rcpt := range req.Recipients {
		v, msg := validRouteMailbox(rcpt, "recipients")
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		envelope = append(envelope, v)
	}
	if len(req.To) > 100 {
		fail(c, http.StatusBadRequest, "invalid_request", "to must have at most 100 entries.")
		return
	}
	to := make([]string, 0, len(req.To))
	for _, v := range req.To {
		v = strings.TrimSpace(v)
		if v == "" || len([]rune(v)) > 320 {
			fail(c, http.StatusBadRequest, "invalid_request", "to entries must be non-empty addresses of at most 320 characters.")
			return
		}
		to = append(to, v)
	}
	if len([]rune(req.From)) > 1000 {
		fail(c, http.StatusBadRequest, "invalid_request", "from must be at most 1000 characters.")
		return
	}
	if len([]rune(req.Subject)) > 1000 {
		fail(c, http.StatusBadRequest, "invalid_request", "subject must be at most 1000 characters.")
		return
	}
	if len(req.Headers) > 100 {
		fail(c, http.StatusBadRequest, "invalid_request", "headers must have at most 100 entries.")
		return
	}
	headers := make([]map[string]string, 0, len(req.Headers))
	for _, hdr := range req.Headers {
		name := strings.TrimSpace(hdr.Name)
		if name == "" || len([]rune(name)) > 200 || strings.ContainsAny(name, " \t\r\n:") {
			fail(c, http.StatusBadRequest, "invalid_request", "headers.name is required (at most 200 characters, no spaces or colon).")
			return
		}
		if len([]rune(hdr.Value)) > 1000 {
			fail(c, http.StatusBadRequest, "invalid_request", "headers.value must be at most 1000 characters.")
			return
		}
		headers = append(headers, map[string]string{"name": name, "value": strings.TrimSpace(hdr.Value)})
	}

	parsed := store.InboundParsed{To: to, Headers: headers}
	if from := strings.TrimSpace(req.From); from != "" {
		parsed.From = &from
	}
	if subject := strings.TrimSpace(req.Subject); subject != "" {
		parsed.Subject = &subject
	}
	evaluated, matched, err := h.store.EvaluateInboundRoutes(c.Request.Context(), keyOf(c).ProjectID, envelope, parsed)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not evaluate the inbound routes. Try again shortly.")
		return
	}
	out := make([]gin.H, 0, len(evaluated))
	for _, e := range evaluated {
		out = append(out, gin.H{"rule_id": e.Rule.ID, "name": e.Rule.Name, "matched": e.Matched})
	}
	var matchedID, action *string
	if matched != nil {
		matchedID = &matched.ID
		action = &matched.Action
	}
	c.JSON(http.StatusOK, gin.H{"matched_rule_id": matchedID, "action": action, "evaluated": out})
}

func (h *handlers) registerInboundRouteRoutes(v1 *gin.RouterGroup) {
	v1.GET("/inbound-routes", need(apikey.InboundAdmin), h.listInboundRoutes)
	v1.POST("/inbound-routes", need(apikey.InboundAdmin), h.createInboundRoute)
	v1.POST("/inbound-routes/test", need(apikey.InboundAdmin), h.testInboundRoute)
	v1.GET("/inbound-routes/:id", need(apikey.InboundAdmin), h.getInboundRoute)
	v1.PATCH("/inbound-routes/:id", need(apikey.InboundAdmin), h.updateInboundRoute)
	v1.DELETE("/inbound-routes/:id", need(apikey.InboundAdmin), h.deleteInboundRoute)
}
