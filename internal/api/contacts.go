package api

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	maxContactImportRows     = 5000
	maxContactImportBytes    = 16 << 20
	contactExportContentType = "text/csv; charset=utf-8"
	contactExportDisposition = `attachment; filename="herald-contacts.csv"`
)

type createContactRequest struct {
	Email      string         `json:"email"`
	Properties map[string]any `json:"properties"`
}

type updateContactRequest struct {
	Email      *string         `json:"email"`
	Properties *map[string]any `json:"properties"`
}

func contactJSON(contact store.Contact) gin.H {
	properties := contact.Properties
	if properties == nil {
		properties = map[string]any{}
	}
	return gin.H{
		"id": contact.ID, "email": contact.Email, "properties": properties,
		"created_at": contact.CreatedAt, "updated_at": contact.UpdatedAt,
	}
}

func normalizedContactEmail(raw string) (string, bool) {
	return normalizeEmail(raw)
}

func (h *handlers) createContact(c *gin.Context) {
	var req createContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	email, ok := normalizedContactEmail(req.Email)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_email", "email must be one valid plain email address.")
		return
	}
	if err := store.ValidateContactProperties(req.Properties); err != nil {
		fail(c, http.StatusBadRequest, "invalid_properties", err.Error())
		return
	}
	contact, err := h.store.CreateContact(c.Request.Context(), keyOf(c).ProjectID, email, req.Properties)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "contact_exists", "A contact with that email address already exists in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create contact", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, contactJSON(contact))
}

func contactListFilter(c *gin.Context) (store.ContactFilter, bool) {
	filter := store.ContactFilter{Q: c.Query("q"), Cursor: c.Query("cursor"), Limit: pageLimit(c)}
	if raw := c.Query("email"); raw != "" {
		email, ok := normalizedContactEmail(raw)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_filter", "email must be one valid plain email address.")
			return filter, false
		}
		filter.Email = email
	}
	return filter, true
}

func (h *handlers) listContacts(c *gin.Context) {
	format := c.DefaultQuery("format", "json")
	if format != "json" && format != "csv" {
		fail(c, http.StatusBadRequest, "invalid_request", "format must be json or csv.")
		return
	}
	filter, ok := contactListFilter(c)
	if !ok {
		return
	}
	if format == "csv" {
		h.exportContacts(c, filter)
		return
	}
	contacts, next, err := h.store.ListContacts(c.Request.Context(), keyOf(c).ProjectID, filter)
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list contacts", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list contacts. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, contact := range contacts {
		data = append(data, contactJSON(contact))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func contactCSVCell(value any) string {
	if s, ok := value.(string); ok && s != "" && !json.Valid([]byte(strings.TrimSpace(s))) {
		return s
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (h *handlers) exportContacts(c *gin.Context, filter store.ContactFilter) {
	keys, err := h.store.ContactPropertyKeys(c.Request.Context(), keyOf(c).ProjectID, filter)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "contact property keys", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not export contacts. Try again shortly.")
		return
	}
	c.Header("Content-Type", contactExportContentType)
	c.Header("Content-Disposition", contactExportDisposition)
	writer := csv.NewWriter(c.Writer)
	_ = writer.Write(append([]string{"email"}, keys...))
	streamErr := h.store.StreamContacts(c.Request.Context(), keyOf(c).ProjectID, filter, func(contact store.Contact) error {
		record := make([]string, 0, len(keys)+1)
		record = append(record, contact.Email)
		for _, key := range keys {
			value, ok := contact.Properties[key]
			if !ok {
				record = append(record, "")
				continue
			}
			record = append(record, contactCSVCell(value))
		}
		return writer.Write(record)
	})
	writer.Flush()
	if streamErr != nil {
		h.log.ErrorContext(c.Request.Context(), "stream contacts", "error", streamErr)
		return
	}
	if err := writer.Error(); err != nil {
		h.log.ErrorContext(c.Request.Context(), "write contacts csv", "error", err)
	}
}

type contactCSVProblem struct {
	Code    string
	Message string
}

func contactCSVValue(cell string) (any, bool) {
	if cell == "" {
		return nil, false
	}
	trimmed := strings.TrimSpace(cell)
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
		return decoded, true
	}
	return cell, true
}

// parseContactsCSV validates the whole import before any database write. Row
// problems are reported independently; structural CSV problems are fatal because
// later rows can no longer be trusted to line up with the header.
func parseContactsCSV(r io.Reader) ([]store.ContactImportRow, []gin.H, *contactCSVProblem) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "The CSV must contain a header row with an email column."}
	}
	if err != nil {
		return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "The CSV header is malformed."}
	}
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\ufeff")
	}
	if len(header) == 0 || len(header) > store.MaxContactProperties+1 {
		return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: fmt.Sprintf("The CSV may have at most %d property columns plus email.", store.MaxContactProperties)}
	}
	emailColumn := -1
	seenHeaders := map[string]bool{}
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
		if header[i] == "" {
			return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "CSV header names must not be empty."}
		}
		if strings.EqualFold(header[i], "email") {
			if emailColumn >= 0 {
				return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "The CSV must have exactly one email column."}
			}
			emailColumn = i
			continue
		}
		if err := store.ValidateContactPropertyKey(header[i]); err != nil {
			return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: err.Error()}
		}
		if seenHeaders[header[i]] {
			return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "CSV header names must be unique."}
		}
		seenHeaders[header[i]] = true
	}
	if emailColumn < 0 {
		return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "The CSV header must include an email column."}
	}

	rows := []store.ContactImportRow{}
	invalid := []gin.H{}
	seenEmails := map[string]bool{}
	rowNumber := 0
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		rowNumber++
		if rowNumber > maxContactImportRows {
			return nil, nil, &contactCSVProblem{Code: "too_many_rows", Message: fmt.Sprintf("A contact import may contain at most %d data rows.", maxContactImportRows)}
		}
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return nil, nil, &contactCSVProblem{Code: "csv_too_large", Message: fmt.Sprintf("The CSV may be at most %d bytes.", maxContactImportBytes)}
			}
			return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: fmt.Sprintf("CSV data row %d is malformed.", rowNumber)}
		}
		if len(record) != len(header) {
			invalid = append(invalid, gin.H{"row": rowNumber, "code": "invalid_row", "message": "The row does not have the same number of fields as the header."})
			continue
		}
		email, ok := normalizedContactEmail(record[emailColumn])
		if !ok {
			invalid = append(invalid, gin.H{"row": rowNumber, "code": "invalid_email", "message": "email must be one valid plain email address."})
			continue
		}
		if seenEmails[email] {
			invalid = append(invalid, gin.H{"row": rowNumber, "code": "duplicate_email", "message": "The CSV contains this email address more than once."})
			continue
		}
		seenEmails[email] = true
		properties := map[string]any{}
		for i, cell := range record {
			if i == emailColumn {
				continue
			}
			value, present := contactCSVValue(cell)
			if present {
				properties[header[i]] = value
			}
		}
		if err := store.ValidateContactProperties(properties); err != nil {
			invalid = append(invalid, gin.H{"row": rowNumber, "code": "invalid_properties", "message": err.Error()})
			continue
		}
		rows = append(rows, store.ContactImportRow{Email: email, Properties: properties, Row: rowNumber})
	}
	if rowNumber == 0 {
		return nil, nil, &contactCSVProblem{Code: "invalid_csv", Message: "The CSV must contain at least one data row."}
	}
	return rows, invalid, nil
}

func (h *handlers) importContacts(c *gin.Context) {
	if c.ContentType() != "text/csv" {
		fail(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send the contact import as text/csv.")
		return
	}
	if c.Request.ContentLength > maxContactImportBytes {
		fail(c, http.StatusRequestEntityTooLarge, "csv_too_large", fmt.Sprintf("The CSV may be at most %d bytes.", maxContactImportBytes))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxContactImportBytes)
	rows, invalid, problem := parseContactsCSV(c.Request.Body)
	if problem != nil {
		status := http.StatusBadRequest
		if problem.Code == "csv_too_large" || problem.Code == "too_many_rows" {
			status = http.StatusRequestEntityTooLarge
		}
		fail(c, status, problem.Code, problem.Message)
		return
	}
	created, updated, mergeInvalid, err := h.store.ImportContacts(c.Request.Context(), keyOf(c).ProjectID, rows)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "import contacts", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not import contacts. Try again shortly.")
		return
	}
	for _, row := range mergeInvalid {
		invalid = append(invalid, gin.H{"row": row.Row, "code": "invalid_properties", "message": row.Message})
	}
	c.JSON(http.StatusOK, gin.H{
		"created": created, "updated": updated, "unchanged": len(rows) - created - updated - len(mergeInvalid), "invalid": invalid,
	})
}

func (h *handlers) getContact(c *gin.Context) {
	contact, err := h.store.GetContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get contact", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, contactJSON(contact))
}

func (h *handlers) updateContact(c *gin.Context) {
	var req updateContactRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid contact JSON.")
		return
	}
	if req.Email == nil && req.Properties == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Send at least one of email or properties.")
		return
	}
	if req.Email != nil {
		email, ok := normalizedContactEmail(*req.Email)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_email", "email must be one valid plain email address.")
			return
		}
		req.Email = &email
	}
	if req.Properties != nil {
		if err := store.ValidateContactProperties(*req.Properties); err != nil {
			fail(c, http.StatusBadRequest, "invalid_properties", err.Error())
			return
		}
	}
	contact, err := h.store.UpdateContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), req.Email, req.Properties)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "contact_exists", "A contact with that email address already exists in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "update contact", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the contact. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, contactJSON(contact))
}

func (h *handlers) deleteContact(c *gin.Context) {
	err := h.store.DeleteContact(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no contact with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "delete contact", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the contact. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerContactRoutes(v1 *gin.RouterGroup) {
	v1.POST("/contacts", need(apikey.Admin), h.createContact)
	v1.GET("/contacts", need(apikey.Read), h.listContacts)
	v1.POST("/contacts/import", need(apikey.Admin), h.importContacts)
	v1.GET("/contacts/:id", need(apikey.Read), h.getContact)
	v1.PATCH("/contacts/:id", need(apikey.Admin), h.updateContact)
	v1.DELETE("/contacts/:id", need(apikey.Admin), h.deleteContact)
}
