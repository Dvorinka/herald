package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// normalizeContactEmail validates one address and returns its lowercase
// mailbox form, or "" plus the rejection message.
func normalizeContactEmail(raw string) (string, string) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || len([]rune(v)) > 320 {
		return "", "email_address must be a valid email address of at most 320 characters."
	}
	parsed, err := parseAddressList([]string{v})
	if err != nil {
		return "", "email_address must be a valid email address."
	}
	return parsed[0], ""
}

// validContactProperties reports whether raw is a JSON object (or absent).
func validContactProperties(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(raw, &obj) == nil && obj != nil
}

type contactRequest struct {
	EmailAddress string          `json:"email_address"`
	Properties   json.RawMessage `json:"properties"`
	Unsubscribed *bool           `json:"unsubscribed"`
}

func contactJSON(ct store.Contact) gin.H {
	props := ct.Properties
	if len(props) == 0 {
		props = json.RawMessage("{}")
	}
	return gin.H{"id": ct.ID, "email_address": ct.EmailAddress,
		"properties": json.RawMessage(props), "unsubscribed": ct.Unsubscribed(), "created_at": ct.CreatedAt, "updated_at": ct.UpdatedAt}
}

func (h *handlers) listContacts(c *gin.Context) {
	format := c.Query("format")
	if format != "" && format != "json" && format != "csv" {
		fail(c, http.StatusBadRequest, "invalid_request", "format must be json or csv.")
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if len([]rune(q)) > 200 {
		fail(c, http.StatusBadRequest, "invalid_filter", "q must be at most 200 characters.")
		return
	}
	if format == "csv" {
		items, err := h.store.ListAllContacts(c.Request.Context(), keyOf(c).ProjectID, q)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export contacts. Try again shortly.")
			return
		}
		h.writeContactsCSV(c, items)
		return
	}
	items, next, err := h.store.ListContacts(c.Request.Context(), keyOf(c).ProjectID, q, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list contacts. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, item := range items {
		data = append(data, contactJSON(item))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) writeContactsCSV(c *gin.Context, items []store.Contact) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"id", "email_address", "properties", "created_at", "updated_at"})
	for _, item := range items {
		props := item.Properties
		if len(props) == 0 {
			props = json.RawMessage("{}")
		}
		_ = w.Write([]string{item.ID, item.EmailAddress, string(props),
			item.CreatedAt.Format(time.RFC3339), item.UpdatedAt.Format(time.RFC3339)})
	}
	w.Flush()
	c.Header("Content-Disposition", `attachment; filename="contacts.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

func normalizeContact(req contactRequest) (store.ContactInput, string) {
	email, msg := normalizeContactEmail(req.EmailAddress)
	if msg != "" {
		return store.ContactInput{}, msg
	}
	if !validContactProperties(req.Properties) {
		return store.ContactInput{}, "properties must be a JSON object."
	}
	props := req.Properties
	if req.Unsubscribed != nil {
		merged := map[string]json.RawMessage{}
		if len(props) > 0 {
			_ = json.Unmarshal(props, &merged) // validated above
		}
		merged[store.ContactUnsubscribedProp] = json.RawMessage(strconv.FormatBool(*req.Unsubscribed))
		props, _ = json.Marshal(merged)
	}
	return store.ContactInput{EmailAddress: email, Properties: props}, ""
}

func (h *handlers) createContact(c *gin.Context) {
	var req contactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	in, msg := normalizeContact(req)
	if msg != "" {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	ct, err := h.store.CreateContact(c.Request.Context(), keyOf(c).ProjectID, in.EmailAddress, in.Properties, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "contact_exists", "That email address is already a contact in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, contactJSON(ct))
}

func (h *handlers) getContact(c *gin.Context) {
	ct, err := h.store.GetContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, contactJSON(ct))
}

type updateContactRequest struct {
	EmailAddress *string                    `json:"email_address"`
	Properties   map[string]json.RawMessage `json:"properties"`
	Unsubscribed *bool                      `json:"unsubscribed"`
}

func (h *handlers) updateContact(c *gin.Context) {
	var req updateContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	if req.EmailAddress == nil && req.Properties == nil && req.Unsubscribed == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Give email_address, properties and/or unsubscribed to update.")
		return
	}
	if req.Unsubscribed != nil {
		if req.Properties == nil {
			req.Properties = map[string]json.RawMessage{}
		}
		req.Properties[store.ContactUnsubscribedProp] = json.RawMessage(strconv.FormatBool(*req.Unsubscribed))
	}
	var email *string
	if req.EmailAddress != nil {
		v, msg := normalizeContactEmail(*req.EmailAddress)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		email = &v
	}
	ct, err := h.store.UpdateContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), email, req.Properties, actorOf(c), map[string]any{"method": "api"})
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "contact_exists", "That email address is already a contact in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, contactJSON(ct))
}

func (h *handlers) deleteContact(c *gin.Context) {
	err := h.store.DeleteContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the contact. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

type importContactsRequest struct {
	Entries []contactRequest `json:"entries"`
}

// importContactInputs normalizes raw entries, reporting invalid ones by
// index and counting in-request duplicates as existing.
func importContactInputs(reqs []contactRequest) (entries []store.ContactInput, existing int, invalid []gin.H) {
	seen := map[string]bool{}
	invalid = []gin.H{}
	for i, req := range reqs {
		in, msg := normalizeContact(req)
		if msg != "" {
			invalid = append(invalid, gin.H{"index": i, "code": "invalid_request", "message": msg})
			continue
		}
		if seen[in.EmailAddress] {
			existing++
			continue
		}
		seen[in.EmailAddress] = true
		entries = append(entries, in)
	}
	return entries, existing, invalid
}

func (h *handlers) importContacts(c *gin.Context) {
	var reqs []contactRequest
	if strings.Contains(c.GetHeader("Content-Type"), "text/csv") {
		parsed, msg := parseContactsCSV(c.Request.Body)
		if msg != "" {
			fail(c, http.StatusBadRequest, "invalid_request", msg)
			return
		}
		reqs = parsed
	} else {
		var req importContactsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact import JSON.")
			return
		}
		reqs = req.Entries
	}
	if len(reqs) == 0 || len(reqs) > 1000 {
		fail(c, http.StatusBadRequest, "invalid_request", "entries must contain between 1 and 1000 contacts.")
		return
	}
	entries, duplicates, invalid := importContactInputs(reqs)
	created, existing, err := h.store.ImportContacts(c.Request.Context(), keyOf(c).ProjectID, entries, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not import contacts. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"created": created, "existing": existing + duplicates, "invalid": invalid})
}

// parseContactsCSV reads an upload whose header row must name an
// email_address column; every other non-empty column becomes a string
// property.
func parseContactsCSV(body io.Reader) ([]contactRequest, string) {
	r := csv.NewReader(io.LimitReader(body, 10<<20))
	r.FieldsPerRecord = -1
	records, err := r.ReadAll()
	if err != nil {
		return nil, "The CSV body is not valid CSV."
	}
	if len(records) < 2 {
		return nil, "The CSV must have a header row and at least one data row."
	}
	header := records[0]
	emailCol := -1
	for i, name := range header {
		if strings.EqualFold(strings.TrimSpace(name), "email_address") {
			emailCol = i
		}
	}
	if emailCol < 0 {
		return nil, "The CSV header must contain an email_address column."
	}
	out := make([]contactRequest, 0, len(records)-1)
	for _, rec := range records[1:] {
		if emailCol >= len(rec) {
			out = append(out, contactRequest{})
			continue
		}
		props := map[string]any{}
		for i, name := range header {
			key := strings.TrimSpace(name)
			if i == emailCol || key == "" || i >= len(rec) || rec[i] == "" {
				continue
			}
			props[key] = rec[i]
		}
		raw, _ := json.Marshal(props)
		out = append(out, contactRequest{EmailAddress: rec[emailCol], Properties: raw})
	}
	return out, ""
}

func (h *handlers) registerContactRoutes(v1 *gin.RouterGroup) {
	v1.GET("/contacts", need(apikey.ContactsRead), h.listContacts)
	v1.POST("/contacts", need(apikey.ContactsWrite), h.createContact)
	v1.POST("/contacts/import", need(apikey.ContactsWrite), h.importContacts)
	v1.GET("/contacts/:id", need(apikey.ContactsRead), h.getContact)
	v1.GET("/contacts/:id/export", need(apikey.ContactsRead), need(apikey.EmailsRead), h.exportContact)
	v1.POST("/contacts/:id/erase", need(apikey.ContactsWrite), h.eraseContact)
	v1.GET("/contacts/:id/timeline", need(apikey.ContactsRead), h.getContactTimeline)
	v1.PATCH("/contacts/:id", need(apikey.ContactsWrite), h.updateContact)
	v1.DELETE("/contacts/:id", need(apikey.ContactsWrite), h.deleteContact)
}

// exportContact returns the GDPR data export for one contact.
func (h *handlers) exportContact(c *gin.Context) {
	exp, err := h.store.ExportContactData(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export the contact. Try again shortly.")
		return
	}
	ct := exp.Contact
	props := ct.Properties
	if len(props) == 0 {
		props = json.RawMessage("{}")
	}
	subs := []gin.H{}
	for _, sub := range exp.Subscriptions {
		subs = append(subs, gin.H{"topic_id": sub.TopicID, "topic_name": sub.TopicName, "status": sub.Status, "updated_at": sub.UpdatedAt})
	}
	events := []gin.H{}
	for _, ev := range exp.Events {
		events = append(events, gin.H{"id": ev.ID, "type": ev.Type, "data": ev.Data, "created_at": ev.CreatedAt})
	}
	emails := []gin.H{}
	for _, em := range exp.Emails {
		emails = append(emails, gin.H{"email_id": em.EmailID, "subject": em.Subject, "status": em.Status,
			"created_at": em.CreatedAt, "sent_at": nullableTime(em.SentAt), "recipient": em.Recipient, "kind": em.Kind})
	}
	c.JSON(http.StatusOK, gin.H{
		"contact":          contactJSON(ct),
		"properties":       json.RawMessage(props),
		"subscriptions":    subs,
		"list_memberships": exp.ListMemberships,
		"events":           events,
		"emails":           emails,
	})
}

type eraseContactRequest struct {
	PreserveSuppression *bool `json:"preserve_suppression"`
}

// eraseContact runs the idempotent GDPR erasure. preserve_suppression
// defaults to true: an opt-out (unsubscribe/bounce/complaint) keeps an
// exact-address suppression after the contact row is gone.
func (h *handlers) eraseContact(c *gin.Context) {
	preserve := true
	var req eraseContactRequest
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid erasure JSON.")
			return
		}
		if req.PreserveSuppression != nil {
			preserve = *req.PreserveSuppression
		}
	}
	res, err := h.store.EraseContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), preserve, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not erase the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"erased":                res.Erased,
		"contact_id":            res.ContactID,
		"suppression_preserved": res.SuppressionPreserved,
		"events_redacted":       res.EventsRedacted,
	})
}
