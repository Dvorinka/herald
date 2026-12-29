package api

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/render"
	"github.com/Dvorinka/herald/internal/store"
)

type batchEmailRequest struct {
	sendEmailRequest
	IdempotencyKey string `json:"idempotency_key"`
}

type batchSendRequest struct {
	Emails []batchEmailRequest `json:"emails"`
}

func batchError(code, message string) gin.H {
	return gin.H{"error": gin.H{"code": code, "message": message}}
}

// sendEmailsBatch queues up to 100 independent emails in one transaction.
// Each item follows single-send rules (validation, per-item idempotency,
// suppression before handoff); a rejected item reports its single-send
// error code in its result slot and never blocks its neighbours.
func (h *handlers) sendEmailsBatch(c *gin.Context) {
	var req batchSendRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON for an email batch.")
		return
	}
	if len(req.Emails) == 0 || len(req.Emails) > maxBatchEmails {
		fail(c, http.StatusBadRequest, "invalid_request", "A batch must contain between 1 and 100 emails.")
		return
	}
	projectID := keyOf(c).ProjectID
	results := make([]gin.H, len(req.Emails))
	var inputs []store.CreateEmailInput
	var pending []int
	for i := range req.Emails {
		item := &req.Emails[i]
		if rerr := normalizeEmailRequest(&item.sendEmailRequest); rerr != nil {
			results[i] = batchError(rerr.code, rerr.msg)
			continue
		}
		if len(item.IdempotencyKey) > 255 {
			results[i] = batchError("invalid_idempotency_key", "idempotency_key may be at most 255 characters.")
			continue
		}
		var hash [sha256.Size]byte
		if item.IdempotencyKey != "" {
			hash = sha256.Sum256(canonicalBody(item.sendEmailRequest))
		}
		if item.IdempotencyKey != "" {
			e, duplicate, err := h.store.FindIdempotentEmailScoped(c.Request.Context(), projectID, "http", keyOf(c).Mode, item.IdempotencyKey, hash[:])
			if errors.Is(err, store.ErrIdempotencyConflict) {
				results[i] = batchError("idempotency_conflict", "That idempotency_key was already used with a different payload.")
				continue
			}
			if err != nil {
				h.log.ErrorContext(c.Request.Context(), "check idempotency key", "error", err)
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the idempotency key. Try again shortly.")
				return
			}
			if duplicate {
				results[i] = gin.H{"id": e.ID, "status": e.Status, "message_id": e.MessageID}
				continue
			}
		}
		if rerr := h.senderDomainGate(c.Request.Context(), projectID, keyOf(c).Mode, item.From, item.ReplyTo); rerr != nil {
			if rerr.status == http.StatusServiceUnavailable {
				fail(c, rerr.status, rerr.code, rerr.msg)
				return
			}
			results[i] = batchError(rerr.code, rerr.msg)
			continue
		}
		var templateIDPtr *string
		var templateVersionPtr *int
		var topicIDPtr *string
		if item.TemplateID != "" {
			src, rerr := h.templateSourceCtx(c.Request.Context(), projectID, item.TemplateID, item.TemplateVersion)
			if rerr != nil {
				results[i] = batchError(rerr.code, rerr.msg)
				continue
			}
			subjectSrc := src.Subject
			if strings.TrimSpace(item.Subject) != "" {
				subjectSrc = item.Subject
			}
			rendered, err := render.Render(render.Input{Subject: subjectSrc, HTML: src.HTML, Text: src.Text, Format: src.Format}, item.Variables)
			if rerr := h.renderRequestError(c.Request.Context(), err); rerr != nil {
				results[i] = batchError(rerr.code, rerr.msg)
				continue
			}
			if strings.ContainsAny(rendered.Subject, "\r\n") || len(rendered.Subject) > 998 {
				results[i] = batchError("invalid_subject", "The rendered subject must be one line of at most 998 characters.")
				continue
			}
			item.Subject, item.HTML, item.Text = rendered.Subject, rendered.HTML, rendered.Text
			version := src.Version
			templateIDPtr, templateVersionPtr = &item.TemplateID, &version
		}
		if item.TopicID != "" {
			if _, err := h.store.GetTopic(c.Request.Context(), projectID, item.TopicID); errors.Is(err, store.ErrNotFound) {
				results[i] = batchError("invalid_request", "topic_id does not exist in this project.")
				continue
			} else if err != nil {
				h.log.ErrorContext(c.Request.Context(), "read topic", "error", err)
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the topic. Try again shortly.")
				return
			}
			topicIDPtr = &item.TopicID
			remaining := append(append(append([]string{}, item.To...), item.CC...), item.BCC...)
			unsub, err := h.store.TopicUnsubscribedAddresses(c.Request.Context(), projectID, item.TopicID, remaining)
			if err != nil {
				h.log.ErrorContext(c.Request.Context(), "check topic subscriptions", "error", err)
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check topic subscriptions. Try again shortly.")
				return
			}
			keep := func(values []string) []string {
				out := []string{}
				for _, v := range values {
					if !unsub[v] {
						out = append(out, v)
					}
				}
				return out
			}
			item.To, item.CC, item.BCC = keep(item.To), keep(item.CC), keep(item.BCC)
		}
		pendingAtt, badCode, badMsg := prepareAttachments(item.Attachments)
		if badCode != "" {
			results[i] = batchError(badCode, badMsg)
			continue
		}
		attachments, badCode, badMsg, _ := h.fetchAttachmentURLs(c.Request.Context(), pendingAtt)
		if badCode != "" {
			results[i] = batchError(badCode, badMsg)
			continue
		}
		pending = append(pending, i)
		inputs = append(inputs, store.CreateEmailInput{
			ProjectID: projectID, Mode: keyOf(c).Mode, Sender: item.From, MessageID: item.MessageID, Subject: item.Subject, HTML: item.HTML, Text: item.Text,
			ReplyTo: item.ReplyTo, Headers: item.Headers, Tags: item.Tags, To: item.To, CC: item.CC, BCC: item.BCC,
			ScheduledAt: item.ScheduledAt, Attachments: attachments, IdempotencyKey: item.IdempotencyKey, IdempotencyTransport: "http", BodyHash: hash[:],
			TemplateID: templateIDPtr, TemplateVersion: templateVersionPtr, Variables: item.Variables, TopicID: topicIDPtr,
			APIKeyID: sendingKeyID(c), ActorUserID: actorUserID(c),
		})
	}
	if len(inputs) > 0 {
		seen := map[string]bool{}
		var all []string
		for _, in := range inputs {
			for _, a := range append(append(append([]string{}, in.To...), in.CC...), in.BCC...) {
				if !seen[a] {
					seen[a] = true
					all = append(all, a)
				}
			}
		}
		hits, err := h.store.SuppressedAddresses(c.Request.Context(), projectID, all)
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "check suppressions", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
			return
		}
		for j := range inputs {
			item := &req.Emails[pending[j]]
			in := &inputs[j]
			dropped := map[string]store.Suppression{}
			for _, list := range [][]string{item.To, item.CC, item.BCC} {
				for _, a := range list {
					if sup, blocked := hits[a]; blocked {
						dropped[a] = sup
					}
				}
			}
			in.To, in.CC, in.BCC = dropSuppressed(in.To, hits), dropSuppressed(in.CC, hits), dropSuppressed(in.BCC, hits)
			in.Dropped = dropped
		}
	}
	var usage, projectUsage store.OrgMonthlyUsage
	if len(inputs) > 0 && keyOf(c).Mode != "test" {
		var qerr error
		usage, qerr = h.store.OrganizationUsage(c.Request.Context(), projectID)
		if qerr != nil {
			h.log.ErrorContext(c.Request.Context(), "check organization quota", "error", qerr)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the organization quota. Try again shortly.")
			return
		}
		projectUsage, qerr = h.store.ProjectMonthlyUsage(c.Request.Context(), projectID)
		if qerr != nil {
			h.log.ErrorContext(c.Request.Context(), "check project quota", "error", qerr)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the project quota. Try again shortly.")
			return
		}
	}
	created, err := h.store.CreateEmailsBatch(c.Request.Context(), inputs, usage, projectUsage)
	if errors.Is(err, store.ErrOrgQuotaExceeded) {
		fail(c, http.StatusTooManyRequests, "org_quota_exceeded", "This batch would exceed the organization's monthly message limit.")
		return
	}
	if errors.Is(err, store.ErrProjectQuotaExceeded) {
		fail(c, http.StatusTooManyRequests, "project_quota_exceeded", "This batch would exceed the project's monthly message limit.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "create email batch", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the emails. Try again shortly.")
		return
	}
	for j, cr := range created {
		i := pending[j]
		if cr.Err != nil {
			if errors.Is(cr.Err, store.ErrMessageIDExists) {
				results[i] = batchError("message_id_exists", "That message_id is already used by another email in this project.")
				continue
			}
			results[i] = batchError("idempotency_conflict", "That idempotency_key was already used with a different payload.")
			continue
		}
		results[i] = gin.H{"id": cr.Email.ID, "status": cr.Email.Status, "message_id": cr.Email.MessageID}
	}
	c.JSON(http.StatusAccepted, gin.H{"data": results})
}
