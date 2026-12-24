package api

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

// simulateSandboxEmailRequest is the body for POST /v1/sandbox/simulate.
type simulateSandboxEmailRequest struct {
	Outcome string   `json:"outcome"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	HTML    *string  `json:"html"`
	Text    *string  `json:"text"`
}

func (h *handlers) simulateSandboxEmail(c *gin.Context) {
	var req simulateSandboxEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid simulator JSON.")
		return
	}
	outcome := strings.ToLower(strings.TrimSpace(req.Outcome))
	if _, _, ok := store.SimulatedOutcomePlan(outcome); !ok {
		fail(c, http.StatusBadRequest, "invalid_request", "outcome must be delivered, delayed, bounced, complained, failed or suppressed.")
		return
	}

	from := strings.TrimSpace(req.From)
	if from == "" {
		from = "Sandbox <sandbox@herald.test>"
	}
	if _, err := mail.ParseAddress(from); err != nil {
		fail(c, http.StatusBadRequest, "invalid_sender", "from must be a valid RFC 5322 address.")
		return
	}

	to := req.To
	if len(to) == 0 {
		to = []string{outcome + "@herald.test"}
	}
	if len(to) > 50 {
		fail(c, http.StatusBadRequest, "invalid_request", "to may contain at most 50 recipients.")
		return
	}
	parsedTo, err := parseAddressList(to)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", err.Error())
		return
	}
	to = parsedTo

	subject := strings.TrimSpace(req.Subject)
	if subject == "" {
		subject = "Sandbox simulation: " + outcome
	}
	if strings.ContainsAny(subject, "\r\n") || len(subject) > 998 {
		fail(c, http.StatusBadRequest, "invalid_subject", "subject must be one line of at most 998 characters.")
		return
	}

	html, text := req.HTML, req.Text
	if html != nil && *html == "" {
		html = nil
	}
	if text != nil && *text == "" {
		text = nil
	}
	if html != nil && len(*html) > 1<<20 {
		fail(c, http.StatusBadRequest, "invalid_request", "html may be at most 1 MiB.")
		return
	}
	if text != nil && len(*text) > 1<<20 {
		fail(c, http.StatusBadRequest, "invalid_request", "text may be at most 1 MiB.")
		return
	}
	if html == nil && text == nil {
		fallback := "This is a sandbox simulation of a " + outcome + " email. No message left herald."
		text = &fallback
	}

	projectID := keyOf(c).ProjectID
	e, duplicate, err := h.store.CreateEmail(c.Request.Context(), store.CreateEmailInput{
		ProjectID: projectID, Mode: string(apikey.Test), Sender: from, Subject: subject,
		HTML: html, Text: text, To: to, SimulatedOutcome: outcome,
		APIKeyID: sendingKeyID(c), ActorUserID: actorUserID(c),
	})
	if errors.Is(err, store.ErrIdempotencyConflict) {
		fail(c, http.StatusConflict, "idempotency_conflict", "That Idempotency-Key was already used with a different payload.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "simulate sandbox email", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not record the sandbox simulation. Try again shortly.")
		return
	}
	if duplicate {
		fail(c, http.StatusConflict, "conflict", "A simulation cannot be a duplicate.")
		return
	}
	events, _, err := h.store.ListEvents(c.Request.Context(), projectID, e.ID, "", "", 200)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "read simulated events", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the simulation events. Try again shortly.")
		return
	}
	out := make([]gin.H, 0, len(events))
	for _, ev := range events {
		detail, _ := ev.Data["detail"].(string)
		out = append(out, gin.H{"type": ev.Type, "detail": detail, "created_at": ev.CreatedAt})
	}
	c.JSON(http.StatusCreated, gin.H{
		"id": e.ID, "status": e.Status, "mode": emailMode(e), "outcome": outcome, "events": out,
	})
}
