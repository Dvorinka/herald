package api

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/store"
)

type snsInboundSMSMessage struct {
	OriginationNumber  string `json:"originationNumber"`
	DestinationNumber  string `json:"destinationNumber"`
	MessageBody        string `json:"messageBody"`
	InboundMessageID   string `json:"inboundMessageId"`
	MessageKeyword     string `json:"messageKeyword"`
	PreviousPublished  string `json:"previousPublishedMessageId"`
}

// smsSNSInbound handles AWS SNS two-way inbound SMS notifications for an SNS
// sender: verifies the SNS signature, checks any configured topic_arn pin,
// confirms SubscriptionConfirmation via netguard, and persists the inbound SMS
// before returning 200.
func (h *handlers) smsSNSInbound(c *gin.Context) {
	ctx := c.Request.Context()
	snd, ok := h.lookupEnabledSMSSender(c, "sns", "sns-inbound")
	if !ok {
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body could not be read.")
		return
	}
	var env feedback.SNSEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not a JSON SNS message.")
		return
	}
	client := h.feedbackClient
	if client == nil {
		client = h.webhookGuard.HTTPClient(10 * time.Second)
	}
	if err := feedback.VerifySNSSignature(ctx, client, env); err != nil {
		fail(c, http.StatusForbidden, "invalid_signature", "SNS signature verification failed.")
		return
	}
	var cfg struct {
		TopicARN string `json:"topic_arn"`
	}
	if len(snd.ConfigJSON) > 0 {
		_ = json.Unmarshal(snd.ConfigJSON, &cfg)
	}
	if pin := strings.TrimSpace(cfg.TopicARN); pin != "" {
		if subtle.ConstantTimeCompare([]byte(env.TopicARN), []byte(pin)) != 1 {
			fail(c, http.StatusForbidden, "topic_mismatch", "SNS TopicArn does not match this sender's pinned topic_arn.")
			return
		}
	}
	if env.Type == "SubscriptionConfirmation" {
		if err := feedback.ConfirmSubscription(ctx, client, env.SubscribeURL); err != nil {
			fail(c, http.StatusBadGateway, "confirmation_failed", "Could not confirm SNS subscription.")
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "confirmed"})
		return
	}
	if env.Type != "Notification" {
		c.JSON(http.StatusOK, gin.H{"status": "ignored"})
		return
	}
	var msg snsInboundSMSMessage
	if err := json.Unmarshal([]byte(env.Message), &msg); err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "SNS Message is not a valid inbound SMS payload.")
		return
	}
	from := normalizeInboundNumber(msg.OriginationNumber)
	if !validInboundNumber(from) {
		fail(c, http.StatusBadRequest, "invalid_request", "originationNumber is required.")
		return
	}
	if utf8.RuneCountInString(msg.MessageBody) > maxSMSBodyRunes {
		fail(c, http.StatusBadRequest, "invalid_request", "messageBody may be at most 1600 characters.")
		return
	}
	var provID *string
	if id := strings.TrimSpace(msg.InboundMessageID); id != "" && utf8.RuneCountInString(id) <= 255 {
		provID = &id
	}
	senderID := snd.ID
	m, err := h.store.RecordSMSInbound(ctx, store.RecordSMSInboundInput{
		ProjectID:         snd.ProjectID,
		SenderID:          &senderID,
		FromNumber:        from,
		ToNumber:          inboundPtr(msg.DestinationNumber),
		Body:              msg.MessageBody,
		ProviderMessageID: provID,
		ReceivedAt:        time.Now().UTC(),
	})
	if err != nil {
		h.log.ErrorContext(ctx, "record sns inbound sms", "error", err, "request_id", c.GetString(ctxRequestID), "sender_id", snd.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not persist inbound SMS; retry later.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": m.ID, "action": m.Action})
}
