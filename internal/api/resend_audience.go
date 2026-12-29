package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// Reserved contact property keys used to map Resend's top-level contact
// fields onto herald's contact properties JSON without adding a table.
const (
	resendFirstNameProp    = "first_name"
	resendLastNameProp     = "last_name"
	resendUnsubscribedProp = store.ContactUnsubscribedProp
)

func resendReservedProp(key string) bool {
	return key == resendFirstNameProp || key == resendLastNameProp || key == resendUnsubscribedProp
}

func resendPropertiesMap(raw json.RawMessage) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func resendScalarType(raw json.RawMessage) string {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return "null"
	}
	var v any
	if err := json.Unmarshal(t, &v); err != nil {
		return "string"
	}
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	default:
		return "string"
	}
}

func resendScalarValue(raw json.RawMessage) (json.RawMessage, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return json.RawMessage("null"), true
	}
	if bytes.Equal(t, []byte("null")) {
		return t, true
	}
	var v any
	if err := json.Unmarshal(t, &v); err != nil {
		return nil, false
	}
	switch v.(type) {
	case string, float64, bool:
		return t, true
	}
	// Accept the wrapped shape returned by GET as an update input too.
	var wrapped map[string]json.RawMessage
	if json.Unmarshal(t, &wrapped) == nil && len(wrapped) == 2 {
		val, hasValue := wrapped["value"]
		_, hasType := wrapped["type"]
		if hasValue && hasType {
			return resendScalarValue(val)
		}
	}
	return nil, false
}

func resendNormalizeProperties(in map[string]json.RawMessage) (map[string]json.RawMessage, *requestError) {
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		key := strings.TrimSpace(k)
		if key == "" || utf8.RuneCountInString(key) > 100 {
			return nil, badRequest("invalid_request", "property keys must be 1 to 100 characters.")
		}
		norm, ok := resendScalarValue(v)
		if !ok {
			return nil, badRequest("invalid_request", "property values must be strings, numbers, booleans or null.")
		}
		out[key] = norm
	}
	return out, nil
}

type resendContactFields struct {
	FirstName    json.RawMessage            `json:"first_name"`
	LastName     json.RawMessage            `json:"last_name"`
	Unsubscribed *bool                      `json:"unsubscribed"`
	Properties   map[string]json.RawMessage `json:"properties"`
	Segments     json.RawMessage            `json:"segments"`
}

// applyResendContactFields folds Resend's contact fields into a properties
// patch. With create set, a null name is ignored instead of stored.
func applyResendContactFields(patch map[string]json.RawMessage, f resendContactFields, create bool) *requestError {
	if resendJSONSet(f.Segments) {
		return unsupportedOption("segments cannot be assigned; herald segments are dynamic filters.")
	}
	if f.Properties != nil {
		norm, rerr := resendNormalizeProperties(f.Properties)
		if rerr != nil {
			return rerr
		}
		for k, v := range norm {
			patch[k] = v
		}
	}
	for _, field := range []struct {
		raw json.RawMessage
		key string
	}{
		{f.FirstName, resendFirstNameProp},
		{f.LastName, resendLastNameProp},
	} {
		t := bytes.TrimSpace(field.raw)
		if len(t) == 0 {
			continue
		}
		if bytes.Equal(t, []byte("null")) {
			if !create {
				patch[field.key] = json.RawMessage("null")
			}
			continue
		}
		var s string
		if err := json.Unmarshal(t, &s); err != nil {
			return badRequest("invalid_request", field.key+" must be a string.")
		}
		if utf8.RuneCountInString(s) > 500 {
			return badRequest("invalid_request", field.key+" must be at most 500 characters.")
		}
		b, _ := json.Marshal(s)
		patch[field.key] = b
	}
	if f.Unsubscribed != nil {
		patch[resendUnsubscribedProp] = json.RawMessage(strconv.FormatBool(*f.Unsubscribed))
	}
	return nil
}

func resendContactIdentity(c store.Contact) (first, last *string, unsubscribed bool) {
	props := resendPropertiesMap(c.Properties)
	if raw, ok := props[resendFirstNameProp]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			first = &s
		}
	}
	if raw, ok := props[resendLastNameProp]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			last = &s
		}
	}
	return first, last, c.Unsubscribed()
}

func resendContactSummaryJSON(c store.Contact, unsubOverride *bool) gin.H {
	first, last, unsub := resendContactIdentity(c)
	if unsubOverride != nil {
		unsub = *unsubOverride
	}
	return gin.H{
		"id": c.ID, "email": c.EmailAddress,
		"first_name": first, "last_name": last,
		"created_at": c.CreatedAt, "unsubscribed": unsub,
	}
}

func resendContactJSON(c store.Contact, unsubOverride *bool) gin.H {
	out := resendContactSummaryJSON(c, unsubOverride)
	out["object"] = "contact"
	props := resendPropertiesMap(c.Properties)
	custom := gin.H{}
	for k, raw := range props {
		if resendReservedProp(k) {
			continue
		}
		custom[k] = gin.H{"value": raw, "type": resendScalarType(raw)}
	}
	out["properties"] = custom
	return out
}

func (h *handlers) resendContactByRef(c *gin.Context, projectID, ref string) (store.Contact, bool) {
	ctx := c.Request.Context()
	ref = strings.TrimSpace(ref)
	var ct store.Contact
	var err error
	if strings.HasPrefix(ref, "ct_") {
		ct, err = h.store.GetContact(ctx, projectID, ref)
	} else {
		ct, err = h.store.GetContactByEmail(ctx, projectID, ref)
	}
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no contact with that id or email in this project.")
		return store.Contact{}, false
	}
	if err != nil {
		h.log.ErrorContext(ctx, "resend read contact", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the contact. Try again shortly.")
		return store.Contact{}, false
	}
	return ct, true
}

func resendLimit(c *gin.Context) (int, bool) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			resendFail(c, http.StatusBadRequest, "invalid_request", "limit must be an integer between 1 and 100.")
			return 0, false
		}
		limit = n
	}
	return limit, true
}

func resendPage[T any](items []T, idOf func(T) string, limit int, after, before string) ([]T, bool, *requestError) {
	if after != "" && before != "" {
		return nil, false, badRequest("invalid_request", "Pass either after or before, not both.")
	}
	idxOf := func(id string) int {
		for i, item := range items {
			if idOf(item) == id {
				return i
			}
		}
		return -1
	}
	start, end := 0, len(items)
	if after != "" {
		i := idxOf(after)
		if i < 0 {
			return nil, false, badRequest("invalid_cursor", "That cursor is unknown or belongs to another project.")
		}
		start = i + 1
	}
	if before != "" {
		i := idxOf(before)
		if i < 0 {
			return nil, false, badRequest("invalid_cursor", "That cursor is unknown or belongs to another project.")
		}
		end = i
	}
	if start > end {
		start = end
	}
	page := items[start:end]
	hasMore := len(page) > limit
	if hasMore {
		page = page[:limit]
	}
	return page, hasMore, nil
}

// --- Audiences (herald topics) --------------------------------------------

type resendAudienceRequest struct {
	Name string `json:"name"`
}

func resendAudienceJSON(t store.Topic) gin.H {
	return gin.H{"object": "audience", "id": t.ID, "name": t.Name, "created_at": t.CreatedAt}
}

func (h *handlers) resendListAudiences(c *gin.Context) {
	limit, ok := resendLimit(c)
	if !ok {
		return
	}
	topics, err := h.store.ListTopics(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list audiences. Try again shortly.")
		return
	}
	sort.Slice(topics, func(i, j int) bool {
		if !topics[i].CreatedAt.Equal(topics[j].CreatedAt) {
			return topics[i].CreatedAt.After(topics[j].CreatedAt)
		}
		return topics[i].ID > topics[j].ID
	})
	page, hasMore, rerr := resendPage(topics, func(t store.Topic) string { return t.ID }, limit, c.Query("after"), c.Query("before"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	data := []gin.H{}
	for _, t := range page {
		data = append(data, gin.H{"id": t.ID, "name": t.Name, "created_at": t.CreatedAt})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendCreateAudience(c *gin.Context) {
	var req resendAudienceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid audience JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	t, err := h.store.CreateTopic(c.Request.Context(), keyOf(c).ProjectID, name)
	if errors.Is(err, store.ErrExists) {
		resendFail(c, http.StatusConflict, "topic_exists", "An audience with that name already exists in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the audience. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, resendAudienceJSON(t))
}

func (h *handlers) resendGetAudience(c *gin.Context) {
	t, err := h.store.GetTopic(c.Request.Context(), keyOf(c).ProjectID, c.Param("audience_id"))
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the audience. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, resendAudienceJSON(t))
}

func (h *handlers) resendUpdateAudience(c *gin.Context) {
	var req resendAudienceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid audience JSON.")
		return
	}
	name, msg := validTopicName(req.Name)
	if msg != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	t, err := h.store.UpdateTopic(c.Request.Context(), keyOf(c).ProjectID, c.Param("audience_id"), name)
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		resendFail(c, http.StatusConflict, "topic_exists", "An audience with that name already exists in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the audience. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, resendAudienceJSON(t))
}

func (h *handlers) resendDeleteAudience(c *gin.Context) {
	id := c.Param("audience_id")
	if err := h.store.DeleteTopic(c.Request.Context(), keyOf(c).ProjectID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
			return
		}
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the audience. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "audience", "id": id, "deleted": true})
}

// --- Audience contacts (herald topic subscriptions) -----------------------

type resendAudienceContactRequest struct {
	Email string `json:"email"`
	resendContactFields
}

func (h *handlers) resendListAudienceContacts(c *gin.Context) {
	limit, ok := resendLimit(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	projectID, audienceID := keyOf(c).ProjectID, c.Param("audience_id")
	items, err := h.store.ListTopicContacts(ctx, projectID, audienceID)
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list audience contacts. Try again shortly.")
		return
	}
	page, hasMore, rerr := resendPage(items, func(tc store.TopicContact) string { return tc.Contact.ID }, limit, c.Query("after"), c.Query("before"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	data := []gin.H{}
	for _, tc := range page {
		unsub := tc.Status == "unsubscribed"
		data = append(data, resendContactSummaryJSON(tc.Contact, &unsub))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendAddAudienceContact(c *gin.Context) {
	var req resendAudienceContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID, audienceID := keyOf(c).ProjectID, c.Param("audience_id")
	if _, err := h.store.GetTopic(ctx, projectID, audienceID); errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	} else if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the audience. Try again shortly.")
		return
	}
	email, msg := normalizeContactEmail(req.Email)
	if msg != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	patch := map[string]json.RawMessage{}
	if rerr := applyResendContactFields(patch, req.resendContactFields, true); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	// Leaving one audience is not leaving all marketing: the flag maps to
	// this audience's subscription below, not to the project-wide opt-out.
	delete(patch, resendUnsubscribedProp)
	propsRaw, _ := json.Marshal(patch)
	ct, err := h.store.FindOrCreateContactByEmail(ctx, projectID, email, propsRaw, actorOf(c))
	if err != nil {
		h.log.ErrorContext(ctx, "resend audience contact upsert", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the contact. Try again shortly.")
		return
	}
	status := "subscribed"
	if req.Unsubscribed != nil && *req.Unsubscribed {
		status = "unsubscribed"
	}
	if _, err := h.store.SetSubscription(ctx, projectID, ct.ID, audienceID, status, actorOf(c)); err != nil {
		h.log.ErrorContext(ctx, "resend audience contact subscription", "error", err)
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not add the contact to the audience. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"object": "contact", "id": ct.ID})
}

func (h *handlers) resendGetAudienceContact(c *gin.Context) {
	ctx := c.Request.Context()
	projectID, audienceID := keyOf(c).ProjectID, c.Param("audience_id")
	if _, err := h.store.GetTopic(ctx, projectID, audienceID); errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	} else if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the audience. Try again shortly.")
		return
	}
	ct, ok := h.resendContactByRef(c, projectID, c.Param("contact_id"))
	if !ok {
		return
	}
	sub, err := h.store.GetSubscription(ctx, projectID, ct.ID, audienceID)
	if errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this audience.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the subscription. Try again shortly.")
		return
	}
	unsub := sub.Status == "unsubscribed"
	c.JSON(http.StatusOK, resendContactJSON(ct, &unsub))
}

func (h *handlers) resendUpdateAudienceContact(c *gin.Context) {
	var req resendContactFields
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID, audienceID := keyOf(c).ProjectID, c.Param("audience_id")
	if _, err := h.store.GetTopic(ctx, projectID, audienceID); errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	} else if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the audience. Try again shortly.")
		return
	}
	ct, ok := h.resendContactByRef(c, projectID, c.Param("contact_id"))
	if !ok {
		return
	}
	if _, err := h.store.GetSubscription(ctx, projectID, ct.ID, audienceID); errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this audience.")
		return
	} else if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the subscription. Try again shortly.")
		return
	}
	patch := map[string]json.RawMessage{}
	if rerr := applyResendContactFields(patch, req, false); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if len(patch) == 0 {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Send at least one of first_name, last_name, unsubscribed or properties.")
		return
	}
	delete(patch, resendUnsubscribedProp) // audience-scoped; see resendAddAudienceContact
	if len(patch) > 0 {
		if _, err := h.store.UpdateContact(ctx, projectID, ct.ID, nil, patch, actorOf(c)); err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the contact. Try again shortly.")
			return
		}
	}
	if req.Unsubscribed != nil {
		status := "subscribed"
		if *req.Unsubscribed {
			status = "unsubscribed"
		}
		if _, err := h.store.SetSubscription(ctx, projectID, ct.ID, audienceID, status, actorOf(c)); err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the subscription. Try again shortly.")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"object": "contact", "id": ct.ID})
}

func (h *handlers) resendRemoveAudienceContact(c *gin.Context) {
	ctx := c.Request.Context()
	projectID, audienceID := keyOf(c).ProjectID, c.Param("audience_id")
	if _, err := h.store.GetTopic(ctx, projectID, audienceID); errors.Is(err, store.ErrNotFound) {
		resendFail(c, http.StatusNotFound, "not_found", "There is no audience with that id in this project.")
		return
	} else if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the audience. Try again shortly.")
		return
	}
	ct, ok := h.resendContactByRef(c, projectID, c.Param("contact_id"))
	if !ok {
		return
	}
	if err := h.store.DeleteSubscription(ctx, projectID, ct.ID, audienceID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this audience.")
			return
		}
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not remove the contact from the audience. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "contact", "id": ct.ID, "contact": ct.ID, "deleted": true})
}

// --- Contacts -------------------------------------------------------------

type resendCreateContactRequest struct {
	Email string `json:"email"`
	resendContactFields
	Topics json.RawMessage `json:"topics"`
}

type resendContactTopicInput struct {
	ID           string `json:"id"`
	Subscription string `json:"subscription"`
}

func resendTopicSubscriptionStatus(sub string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(sub)) {
	case "opt_in", "subscribed":
		return "subscribed", true
	case "opt_out", "unsubscribed":
		return "unsubscribed", true
	}
	return "", false
}

func (h *handlers) resendListContacts(c *gin.Context) {
	limit, ok := resendLimit(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	var items []store.Contact
	segmentID := strings.TrimSpace(c.Query("segment_id"))
	if segmentID != "" {
		seg, err := h.store.GetSegment(ctx, projectID, segmentID)
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no segment with that id in this project.")
			return
		}
		if err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the segment. Try again shortly.")
			return
		}
		cursor := ""
		for {
			page, next, err := h.store.ListSegmentContacts(ctx, projectID, seg.Definition, cursor, 200)
			if err != nil {
				resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list contacts. Try again shortly.")
				return
			}
			items = append(items, page...)
			if next == "" {
				break
			}
			cursor = next
		}
	} else {
		all, err := h.store.ListAllContacts(ctx, projectID, "")
		if err != nil {
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not list contacts. Try again shortly.")
			return
		}
		for i := len(all) - 1; i >= 0; i-- {
			items = append(items, all[i])
		}
	}
	page, hasMore, rerr := resendPage(items, func(ct store.Contact) string { return ct.ID }, limit, c.Query("after"), c.Query("before"))
	if rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	data := []gin.H{}
	for _, ct := range page {
		data = append(data, resendContactSummaryJSON(ct, nil))
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "has_more": hasMore, "data": data})
}

func (h *handlers) resendCreateContact(c *gin.Context) {
	var req resendCreateContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	email, msg := normalizeContactEmail(req.Email)
	if msg != "" {
		resendFail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	patch := map[string]json.RawMessage{}
	if rerr := applyResendContactFields(patch, req.resendContactFields, true); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	type subWrite struct {
		topicID string
		status  string
	}
	var writes []subWrite
	if resendJSONSet(req.Topics) {
		var topics []resendContactTopicInput
		if err := json.Unmarshal(req.Topics, &topics); err != nil {
			resendFail(c, http.StatusBadRequest, "invalid_request", "topics must be an array of {id, subscription}.")
			return
		}
		for _, t := range topics {
			tid := strings.TrimSpace(t.ID)
			status, ok := resendTopicSubscriptionStatus(t.Subscription)
			if tid == "" || !ok {
				resendFail(c, http.StatusBadRequest, "invalid_request", "topics entries need an id and subscription opt_in or opt_out.")
				return
			}
			if _, err := h.store.GetTopic(ctx, projectID, tid); errors.Is(err, store.ErrNotFound) {
				resendFail(c, http.StatusBadRequest, "invalid_request", "topic "+tid+" does not exist in this project.")
				return
			} else if err != nil {
				resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the topic. Try again shortly.")
				return
			}
			writes = append(writes, subWrite{topicID: tid, status: status})
		}
	}
	propsRaw, _ := json.Marshal(patch)
	ct, err := h.store.CreateContact(ctx, projectID, email, propsRaw, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		resendFail(c, http.StatusConflict, "contact_exists", "That email address is already a contact in this project.")
		return
	}
	if err != nil {
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the contact. Try again shortly.")
		return
	}
	for _, w := range writes {
		if _, err := h.store.SetSubscription(ctx, projectID, ct.ID, w.topicID, w.status, actorOf(c)); err != nil {
			h.log.ErrorContext(ctx, "resend contact topic subscription", "error", err)
			resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the contact subscription. Try again shortly.")
			return
		}
	}
	c.JSON(http.StatusCreated, gin.H{"object": "contact", "id": ct.ID})
}

func (h *handlers) resendGetContact(c *gin.Context) {
	ct, ok := h.resendContactByRef(c, keyOf(c).ProjectID, c.Param("contact_id"))
	if !ok {
		return
	}
	c.JSON(http.StatusOK, resendContactJSON(ct, nil))
}

func (h *handlers) resendUpdateContact(c *gin.Context) {
	var req resendContactFields
	if err := c.ShouldBindJSON(&req); err != nil {
		resendFail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	patch := map[string]json.RawMessage{}
	if rerr := applyResendContactFields(patch, req, false); rerr != nil {
		resendFail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if len(patch) == 0 {
		resendFail(c, http.StatusBadRequest, "invalid_request", "Send at least one of first_name, last_name, unsubscribed or properties.")
		return
	}
	projectID := keyOf(c).ProjectID
	ct, ok := h.resendContactByRef(c, projectID, c.Param("contact_id"))
	if !ok {
		return
	}
	if _, err := h.store.UpdateContact(c.Request.Context(), projectID, ct.ID, nil, patch, actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
			return
		}
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "contact", "id": ct.ID})
}

func (h *handlers) resendDeleteContact(c *gin.Context) {
	projectID := keyOf(c).ProjectID
	ct, ok := h.resendContactByRef(c, projectID, c.Param("contact_id"))
	if !ok {
		return
	}
	if err := h.store.DeleteContact(c.Request.Context(), projectID, ct.ID, actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			resendFail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
			return
		}
		resendFail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"object": "contact", "id": ct.ID, "contact": ct.ID, "deleted": true})
}

func (h *handlers) registerResendAudienceRoutes(g *gin.RouterGroup) {
	g.GET("/audiences", needWith(apikey.ContactsRead, resendFail), h.resendListAudiences)
	g.POST("/audiences", needWith(apikey.ContactsWrite, resendFail), h.resendCreateAudience)
	g.GET("/audiences/:audience_id", needWith(apikey.ContactsRead, resendFail), h.resendGetAudience)
	g.PATCH("/audiences/:audience_id", needWith(apikey.ContactsWrite, resendFail), h.resendUpdateAudience)
	g.DELETE("/audiences/:audience_id", needWith(apikey.ContactsWrite, resendFail), h.resendDeleteAudience)
	g.GET("/audiences/:audience_id/contacts", needWith(apikey.ContactsRead, resendFail), h.resendListAudienceContacts)
	g.POST("/audiences/:audience_id/contacts", needWith(apikey.ContactsWrite, resendFail), h.resendAddAudienceContact)
	g.GET("/audiences/:audience_id/contacts/:contact_id", needWith(apikey.ContactsRead, resendFail), h.resendGetAudienceContact)
	g.PATCH("/audiences/:audience_id/contacts/:contact_id", needWith(apikey.ContactsWrite, resendFail), h.resendUpdateAudienceContact)
	g.DELETE("/audiences/:audience_id/contacts/:contact_id", needWith(apikey.ContactsWrite, resendFail), h.resendRemoveAudienceContact)
	g.GET("/contacts", needWith(apikey.ContactsRead, resendFail), h.resendListContacts)
	g.POST("/contacts", needWith(apikey.ContactsWrite, resendFail), h.resendCreateContact)
	g.GET("/contacts/:contact_id", needWith(apikey.ContactsRead, resendFail), h.resendGetContact)
	g.PATCH("/contacts/:contact_id", needWith(apikey.ContactsWrite, resendFail), h.resendUpdateContact)
	g.DELETE("/contacts/:contact_id", needWith(apikey.ContactsWrite, resendFail), h.resendDeleteContact)
}
