package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/inbound"
	"github.com/Dvorinka/herald/internal/store"
)

// sesReceiptNotification is the SES payload inside an SNS Notification for
// the receipt-rule action this adapter consumes: notificationType
// "Received", envelope recipients at receipt.recipients (mail.destination
// is copied from MIME headers, so it is never trusted as the envelope),
// and the S3 object SES stored the raw message in at receipt.action.
// Shape verified against examples/ses-s3-lambda, which reads the same
// fields for the Lambda pusher.
type sesReceiptNotification struct {
	NotificationType string `json:"notificationType"`
	Mail             struct {
		MessageID string `json:"messageId"`
	} `json:"mail"`
	Receipt struct {
		Recipients []string `json:"recipients"`
		Action     struct {
			Type       string `json:"type"`
			BucketName string `json:"bucketName"`
			ObjectKey  string `json:"objectKey"`
		} `json:"action"`
	} `json:"receipt"`
}

// sesSetupMessageID is the mail.messageId of the test notification SES
// sends when a receipt rule is saved; it carries no mail.
const sesSetupMessageID = "AMAZON_SES_SETUP_NOTIFICATION"

// sesInbound is the SNS endpoint of one ses inbound source: the token in
// the path names the source (like a push source's token), and the SNS
// signature is verified exactly as SES feedback is — anyone can publish
// to their own SNS topic, so a valid signature only proves the message
// came through SNS, and the token proves it was meant for this source.
// On a Received notification the raw message is fetched from S3 with the
// source's credentials and committed through the one accept path before
// the 200; any fetch or store failure answers 503 so SNS retries and
// nothing is acknowledged early or dropped silently.
func (h *handlers) sesInbound(c *gin.Context) {
	ctx := c.Request.Context()
	token := c.Param("token")
	if !apikey.PlausibleSourceToken(token) {
		fail(c, http.StatusNotFound, "not_found", "There is no ses inbound source with that token.")
		return
	}
	src, err := h.store.GetInboundSourceByTokenHashAndType(ctx, apikey.Hash(token), store.InboundSourceSES)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no ses inbound source with that token.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "read ses inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The notification could not be checked; it was not acknowledged.")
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
		client = h.webhookGuard.HTTPClient(snsHTTPTimeout)
	}
	if err := feedback.VerifySNSSignature(ctx, client, env); err != nil {
		h.log.WarnContext(ctx, "ses inbound rejected", "error", err, "type", env.Type, "source", src.ID)
		fail(c, http.StatusUnauthorized, "unauthorized", "The SNS message could not be authenticated.")
		return
	}
	creds, err := h.storedCredentials(src)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored source credentials.")
		return
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		h.log.ErrorContext(ctx, "ses inbound source has no AWS credentials", "source", src.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The ses source has no AWS credentials configured.")
		return
	}
	// When the source configures an expected topic ARN, a message from
	// any other topic is rejected before anything else happens: no
	// SubscribeURL confirmation and no S3 read.
	if expected := strings.TrimSpace(creds.TopicARN); expected != "" && subtle.ConstantTimeCompare([]byte(env.TopicARN), []byte(expected)) != 1 {
		h.log.WarnContext(ctx, "ses inbound topic mismatch", "source", src.ID, "type", env.Type)
		fail(c, http.StatusForbidden, "forbidden", "The SNS message is not from the configured topic.")
		return
	}
	switch env.Type {
	case "SubscriptionConfirmation":
		if err := feedback.ConfirmSubscription(ctx, client, env.SubscribeURL); err != nil {
			h.log.ErrorContext(ctx, "ses inbound subscription confirmation failed", "error", err, "source", src.ID)
			fail(c, http.StatusServiceUnavailable, "unavailable", "The subscription could not be confirmed. Try again shortly.")
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	case "Notification":
		// Handled below.
	default:
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}

	var n sesReceiptNotification
	if err := json.Unmarshal([]byte(env.Message), &n); err != nil {
		fail(c, http.StatusBadRequest, "invalid_notification", "The SNS message is not an SES receipt notification.")
		return
	}
	if n.Mail.MessageID == sesSetupMessageID {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}
	if n.NotificationType != "Received" {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
		return
	}
	action := n.Receipt.Action
	if action.Type != "S3" || !blobstore.ValidBucketName(action.BucketName) || action.ObjectKey == "" {
		h.log.WarnContext(ctx, "ses inbound notification without S3 action", "source", src.ID, "action_type", action.Type)
		fail(c, http.StatusBadRequest, "invalid_notification", "The SES receipt action does not name an S3 object; configure the receipt rule with an S3 action.")
		return
	}
	recipients := make([]string, 0, len(n.Receipt.Recipients))
	for _, r := range n.Receipt.Recipients {
		if r = strings.TrimSpace(r); r != "" {
			recipients = append(recipients, r)
		}
	}
	if len(recipients) == 0 {
		fail(c, http.StatusBadRequest, "invalid_notification", "The SES receipt names no envelope recipients.")
		return
	}
	if len(recipients) > maxInboundRecipients {
		fail(c, http.StatusBadRequest, "invalid_recipient", "At most 100 envelope recipients are accepted.")
		return
	}
	recipients, err = parseAddressList(recipients)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_recipient", "Every recipient must be an email address.")
		return
	}
	if creds.BucketName != "" && action.BucketName != creds.BucketName {
		h.log.WarnContext(ctx, "ses inbound bucket mismatch", "source", src.ID, "bucket", action.BucketName)
		fail(c, http.StatusForbidden, "forbidden", "The SES receipt bucket does not match the configured allowlist.")
		return
	}
	var s3Client *http.Client
	if h.sesS3Endpoint != "" {
		s3Client = &http.Client{Timeout: 30 * time.Second}
	} else {
		s3Client = h.webhookGuard.HTTPClient(30 * time.Second)
	}
	bucketStore, err := blobstore.NewS3(blobstore.Config{
		Endpoint:     h.sesS3Endpoint,
		Region:       creds.Region,
		Bucket:       action.BucketName,
		AccessKey:    creds.AccessKeyID,
		SecretKey:    creds.SecretAccessKey,
		HTTP:         s3Client,
		MaxReadBytes: h.inboundMaxBytes,
	})
	if err != nil {
		h.log.ErrorContext(ctx, "ses inbound S3 client", "error", err, "source", src.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The receipt object could not be read; it was not acknowledged.")
		return
	}
	raw, err := bucketStore.Get(ctx, action.ObjectKey)
	if errors.Is(err, blobstore.ErrTooLarge) {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "ses inbound S3 fetch", "error", err, "source", src.ID, "bucket", action.BucketName, "key", action.ObjectKey)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The receipt object could not be read; it was not acknowledged.")
		return
	}
	if len(raw) == 0 {
		fail(c, http.StatusBadRequest, "invalid_notification", "The receipt object is empty.")
		return
	}
	if int64(len(raw)) > h.inboundMaxBytes {
		fail(c, http.StatusRequestEntityTooLarge, "message_too_large", "The inbound message is over the configured size limit.")
		return
	}
	disabled, err := h.allReceivingDisabled(ctx, src.ProjectID, recipients)
	if err != nil {
		h.log.ErrorContext(ctx, "read recipient domain", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be checked; it was not acknowledged.")
		return
	}
	if disabled {
		fail(c, http.StatusForbidden, "domain_receiving_disabled", "Receiving is disabled for every recipient domain. Nothing was stored; retry after the operator re-enables receiving.")
		return
	}
	m, duplicate, err := inbound.AcceptPushed(ctx, h.store, src.ProjectID, "ses", recipients, raw, "", "")
	if err != nil {
		h.log.ErrorContext(ctx, "accept ses inbound", "error", err, "source", src.ID)
		fail(c, http.StatusServiceUnavailable, "unavailable", "The message could not be stored; it was not acknowledged.")
		return
	}
	if !duplicate {
		h.processDSN(ctx, src.ProjectID, recipients, raw)
	}
	if err := h.store.TouchInboundSource(ctx, src.ID); err != nil {
		h.log.WarnContext(ctx, "touch inbound source", "error", err, "source", src.ID)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok", "id": m.ID, "duplicate": duplicate})
}

func (h *handlers) registerSESInboundRoute(r gin.IRouter) {
	r.POST("/v1/inbound/ses/:token", h.sesInbound)
}
