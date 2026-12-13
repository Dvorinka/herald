package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// --- Topics ---------------------------------------------------------------

func topicJSON(t store.Topic) gin.H {
	return gin.H{"id": t.ID, "name": t.Name, "created_at": t.CreatedAt}
}

func validTopicName(name string) (string, string) {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n == 0 || n > 120 {
		return "", "name must be between 1 and 120 characters."
	}
	return name, ""
}

type topicRequest struct {
	Name string `json:"name"`
}

func (h *handlers) listTopics(c *gin.Context) {
	items, err := h.store.ListTopics(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list topics. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, topicJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) createTopic(c *gin.Context) {
	var req topicRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid topic JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	t, err := h.store.CreateTopic(c.Request.Context(), keyOf(c).ProjectID, name)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "topic_exists", "A topic with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the topic. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, topicJSON(t))
}

func (h *handlers) getTopic(c *gin.Context) {
	t, err := h.store.GetTopic(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no topic with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the topic. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, topicJSON(t))
}

func (h *handlers) updateTopic(c *gin.Context) {
	var req topicRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid topic JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	t, err := h.store.UpdateTopic(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), name)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no topic with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "topic_exists", "A topic with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the topic. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, topicJSON(t))
}

func (h *handlers) deleteTopic(c *gin.Context) {
	err := h.store.DeleteTopic(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no topic with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the topic. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

// --- Subscriptions --------------------------------------------------------

func subscriptionJSON(s store.Subscription) gin.H {
	return gin.H{"contact_id": s.ContactID, "topic_id": s.TopicID,
		"status": s.Status, "updated_at": s.UpdatedAt}
}

func (h *handlers) listSubscriptions(c *gin.Context) {
	items, err := h.store.ListSubscriptions(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list subscriptions. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, subscriptionJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

type setSubscriptionRequest struct {
	Status string `json:"status"`
}

func (h *handlers) setSubscription(c *gin.Context) {
	var req setSubscriptionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid subscription JSON.")
		return
	}
	if req.Status != "subscribed" && req.Status != "unsubscribed" {
		fail(c, http.StatusBadRequest, "invalid_request", "status must be subscribed or unsubscribed.")
		return
	}
	sub, err := h.store.SetSubscription(c.Request.Context(), keyOf(c).ProjectID,
		c.Param("id"), c.Param("topic_id"), req.Status, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrTopicNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no topic with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not set the subscription. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, subscriptionJSON(sub))
}

// --- Segments -------------------------------------------------------------

// parseSegmentDefinition validates the raw definition object and returns
// the typed form, or "" plus the rejection message.
func parseSegmentDefinition(raw json.RawMessage) (store.SegmentDefinition, string) {
	var def store.SegmentDefinition
	if len(raw) == 0 {
		return def, "definition is required."
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return def, "definition must be a JSON object."
	}
	for key := range top {
		switch key {
		case "email_contains", "properties", "topic", "event":
		default:
			return def, "definition has an unknown condition: " + key + "."
		}
	}
	if err := json.Unmarshal(raw, &def); err != nil {
		return def, "definition is not valid."
	}
	if len([]rune(def.EmailContains)) > 200 {
		return def, "definition.email_contains must be at most 200 characters."
	}
	// Validate each property condition from the raw form so unknown
	// operators are rejected instead of silently ignored.
	var rawProps map[string]map[string]json.RawMessage
	if _, ok := top["properties"]; ok {
		if err := json.Unmarshal(top["properties"], &rawProps); err != nil || rawProps == nil {
			return def, "definition.properties must be an object of conditions."
		}
		for key, cond := range rawProps {
			hasEquals, hasExists := false, false
			for op, v := range cond {
				switch op {
				case "equals":
					hasEquals = true
					if string(v) == "null" {
						return def, "definition.properties." + key + ".equals must not be null."
					}
				case "exists":
					hasExists = true
					var b bool
					if err := json.Unmarshal(v, &b); err != nil {
						return def, "definition.properties." + key + ".exists must be true or false."
					}
				default:
					return def, "definition.properties." + key + " has an unknown operator: " + op + "."
				}
			}
			if hasEquals == hasExists {
				return def, "definition.properties." + key + " needs exactly one of equals or exists."
			}
		}
	}
	if def.Topic != nil {
		if strings.TrimSpace(def.Topic.TopicID) == "" {
			return def, "definition.topic.topic_id is required."
		}
		if def.Topic.Status != "subscribed" && def.Topic.Status != "unsubscribed" {
			return def, "definition.topic.status must be subscribed or unsubscribed."
		}
	}
	if def.Event != nil {
		if strings.TrimSpace(def.Event.Type) == "" || len([]rune(def.Event.Type)) > 100 {
			return def, "definition.event.type is required (at most 100 characters)."
		}
		if def.Event.WithinDays != nil && (*def.Event.WithinDays < 1 || *def.Event.WithinDays > 3650) {
			return def, "definition.event.within_days must be between 1 and 3650."
		}
	}
	return def, ""
}

func segmentJSON(s store.Segment) gin.H {
	raw, err := json.Marshal(s.Definition)
	if err != nil || len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	return gin.H{"id": s.ID, "name": s.Name, "definition": json.RawMessage(raw),
		"contact_count": s.ContactCount, "created_at": s.CreatedAt, "updated_at": s.UpdatedAt}
}

type createSegmentRequest struct {
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
}

func (h *handlers) createSegment(c *gin.Context) {
	var req createSegmentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid segment JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	def, msg := parseSegmentDefinition(req.Definition)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	seg, err := h.store.CreateSegment(c.Request.Context(), keyOf(c).ProjectID, name, def)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "segment_exists", "A segment with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the segment. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, segmentJSON(seg))
}

func (h *handlers) listSegments(c *gin.Context) {
	items, err := h.store.ListSegments(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list segments. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, segmentJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getSegment(c *gin.Context) {
	seg, err := h.store.GetSegment(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no segment with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the segment. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, segmentJSON(seg))
}

type updateSegmentRequest struct {
	Name       *string         `json:"name"`
	Definition json.RawMessage `json:"definition"`
}

func (h *handlers) updateSegment(c *gin.Context) {
	var req updateSegmentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid segment JSON.")
		return
	}
	if req.Name == nil && len(req.Definition) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "Give name and/or definition to update.")
		return
	}
	var name *string
	if req.Name != nil {
		v, msg := validTopicName(*req.Name)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		name = &v
	}
	var def *store.SegmentDefinition
	if len(req.Definition) > 0 {
		parsed, msg := parseSegmentDefinition(req.Definition)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		def = &parsed
	}
	seg, err := h.store.UpdateSegment(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), name, def)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no segment with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "segment_exists", "A segment with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the segment. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, segmentJSON(seg))
}

func (h *handlers) deleteSegment(c *gin.Context) {
	err := h.store.DeleteSegment(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no segment with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the segment. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

type segmentPreviewRequest struct {
	Definition json.RawMessage `json:"definition"`
	Limit      int             `json:"limit"`
}

func (h *handlers) previewSegment(c *gin.Context) {
	var req segmentPreviewRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid segment preview JSON.")
		return
	}
	def, msg := parseSegmentDefinition(req.Definition)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	count, err := h.store.CountSegmentContacts(ctx, projectID, def)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not preview the segment. Try again shortly.")
		return
	}
	items, _, err := h.store.ListSegmentContacts(ctx, projectID, def, "", req.Limit)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not preview the segment. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, contactJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"count": count, "contacts": data})
}

func (h *handlers) listSegmentContacts(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	seg, err := h.store.GetSegment(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no segment with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the segment. Try again shortly.")
		return
	}
	items, next, err := h.store.ListSegmentContacts(ctx, projectID, seg.Definition, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list segment contacts. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, contactJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) registerAudienceRoutes(v1 *gin.RouterGroup) {
	v1.GET("/topics", need(apikey.ContactsRead), h.listTopics)
	v1.POST("/topics", need(apikey.ContactsWrite), h.createTopic)
	v1.GET("/topics/:id", need(apikey.ContactsRead), h.getTopic)
	v1.PATCH("/topics/:id", need(apikey.ContactsWrite), h.updateTopic)
	v1.DELETE("/topics/:id", need(apikey.ContactsWrite), h.deleteTopic)
	v1.GET("/contacts/:id/subscriptions", need(apikey.ContactsRead), h.listSubscriptions)
	v1.PUT("/contacts/:id/subscriptions/:topic_id", need(apikey.ContactsWrite), h.setSubscription)
	v1.GET("/segments", need(apikey.ContactsRead), h.listSegments)
	v1.POST("/segments", need(apikey.ContactsWrite), h.createSegment)
	v1.POST("/segments/preview", need(apikey.ContactsRead), h.previewSegment)
	v1.GET("/segments/:id", need(apikey.ContactsRead), h.getSegment)
	v1.PATCH("/segments/:id", need(apikey.ContactsWrite), h.updateSegment)
	v1.DELETE("/segments/:id", need(apikey.ContactsWrite), h.deleteSegment)
	v1.GET("/segments/:id/contacts", need(apikey.ContactsRead), h.listSegmentContacts)
}
