package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	defaultVerificationCodeLen = 6
	defaultVerificationTTL     = 600
	defaultVerificationMaxAtt  = 5
	verificationBurstLimit     = 5
	verificationBurstWindow    = 10 * time.Minute
	verificationDailyLimit     = 20
	verificationDailyWindow    = 24 * time.Hour
)

type createVerificationRequest struct {
	Channel     string          `json:"channel"`
	To          string          `json:"to"`
	From        string          `json:"from"`
	SenderID    string          `json:"sender_id"`
	TemplateID  string          `json:"template_id"`
	CodeLength  *int            `json:"code_length"`
	TTLSeconds  *int            `json:"ttl_seconds"`
	MaxAttempts *int            `json:"max_attempts"`
	Subject     string          `json:"subject"`
	BrandName   string          `json:"brand_name"`
	Metadata    json.RawMessage `json:"metadata"`
}

type checkVerificationRequest struct {
	Code string `json:"code"`
}

func generateOTPCode(length int) (string, error) {
	var b strings.Builder
	b.Grow(length)
	ten := big.NewInt(10)
	for range length {
		d, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", err
		}
		b.WriteByte(byte('0' + d.Int64()))
	}
	return b.String(), nil
}

func verificationDigestWithKey(key secret.Key, salt []byte, code string) []byte {
	mac := hmac.New(sha256.New, key[:])
	mac.Write(salt)
	mac.Write([]byte(":"))
	mac.Write([]byte(code))
	return mac.Sum(nil)
}

func (h *handlers) verificationDigest(salt []byte, code string) []byte {
	var k secret.Key
	if h.secretKeyring != nil {
		k = h.secretKeyring.DeriveSubkey("verification")
	} else {
		k = secret.DeriveSubkey(h.secretKey, "verification")
	}
	return verificationDigestWithKey(k, salt, code)
}

func (h *handlers) verificationMatches(salt, hash []byte, code string) bool {
	matched := false
	for _, key := range h.secretKeyring.VerificationKeys(h.secretKey) {
		sub := secret.DeriveSubkey(key, "verification")
		if subtle.ConstantTimeCompare(verificationDigestWithKey(sub, salt, code), hash) == 1 {
			matched = true
		}
		if subtle.ConstantTimeCompare(verificationDigestWithKey(key, salt, code), hash) == 1 {
			matched = true
		}
	}
	return matched
}

func verificationJSON(v store.Verification, testCode string) gin.H {
	var meta map[string]any
	if len(v.Metadata) > 0 {
		_ = json.Unmarshal(v.Metadata, &meta)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	out := gin.H{
		"id":           v.ID,
		"mode":         v.Mode,
		"channel":      v.Channel,
		"to":           v.Recipient,
		"status":       v.Status,
		"attempts":     v.Attempts,
		"max_attempts": v.MaxAttempts,
		"message_id":   v.MessageID,
		"metadata":     meta,
		"expires_at":   v.ExpiresAt,
		"verified_at":  v.VerifiedAt,
		"created_at":   v.CreatedAt,
	}
	if testCode != "" && v.Mode == string(apikey.Test) {
		out["test_code"] = testCode
	}
	return out
}

func (h *handlers) createVerification(c *gin.Context) {
	var req createVerificationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid verification JSON.")
		return
	}
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel != "email" && channel != "sms" && channel != "voice" {
		fail(c, http.StatusBadRequest, "invalid_request", "channel must be email, sms or voice.")
		return
	}
	codeLen := defaultVerificationCodeLen
	if req.CodeLength != nil {
		codeLen = *req.CodeLength
	}
	if codeLen < 4 || codeLen > 8 {
		fail(c, http.StatusBadRequest, "invalid_request", "code_length must be between 4 and 8.")
		return
	}
	ttlSec := defaultVerificationTTL
	if req.TTLSeconds != nil {
		ttlSec = *req.TTLSeconds
	}
	if ttlSec < 60 || ttlSec > 3600 {
		fail(c, http.StatusBadRequest, "invalid_request", "ttl_seconds must be between 60 and 3600.")
		return
	}
	maxAtt := defaultVerificationMaxAtt
	if req.MaxAttempts != nil {
		maxAtt = *req.MaxAttempts
	}
	if maxAtt < 1 || maxAtt > 10 {
		fail(c, http.StatusBadRequest, "invalid_request", "max_attempts must be between 1 and 10.")
		return
	}
	meta := req.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage("{}")
	} else {
		var obj map[string]any
		if err := json.Unmarshal(meta, &obj); err != nil || obj == nil {
			fail(c, http.StatusBadRequest, "invalid_request", "metadata must be a JSON object.")
			return
		}
	}

	ctx := c.Request.Context()
	key := keyOf(c)
	projectID := key.ProjectID
	mode := string(key.Mode)
	if mode == "" {
		mode = string(apikey.Live)
	}

	recipient := strings.TrimSpace(req.To)
	if recipient == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "to is required.")
		return
	}
	if channel == "email" {
		norm, ok := normalizeEmail(recipient)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "to must be a valid email address.")
			return
		}
		recipient = norm
	} else {
		norm, ok := normalizeE164(recipient)
		if !ok {
			fail(c, http.StatusBadRequest, "invalid_request", "to must be an E.164 number like +14155550132.")
			return
		}
		recipient = norm
		if mode == string(apikey.Live) && !h.requireDestinationAllowed(c, recipient) {
			return
		}
	}

	// Enforce channel suppressions before generating or dispatching a code.
	supHits, err := h.store.SuppressedAddresses(ctx, projectID, []string{recipient})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check suppressions. Try again shortly.")
		return
	}
	if sup, hit := supHits[recipient]; hit {
		if (channel == "email" && sup.Type != "sms" && sup.Type != "voice") ||
			(channel == "sms" && sup.Type == "sms") ||
			(channel == "voice" && sup.Type == "voice") {
			fail(c, http.StatusUnprocessableEntity, "recipient_suppressed", "That destination is suppressed for this channel.")
			return
		}
	}

	code, err := generateOTPCode(codeLen)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not generate a verification code.")
		return
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not generate a verification salt.")
		return
	}
	digest := h.verificationDigest(salt, code)

	brand := strings.TrimSpace(req.BrandName)
	if brand == "" {
		brand = "Herald"
	}
	if len(brand) > 80 || strings.ContainsAny(brand, "\r\n") {
		fail(c, http.StatusBadRequest, "invalid_request", "brand_name must be one line of at most 80 characters.")
		return
	}
	mins := (ttlSec + 59) / 60

	// Validate channel inputs and resolve senders before persisting the
	// challenge, so an invalid request never leaves a dangling row.
	from := strings.TrimSpace(req.From)
	subject := strings.TrimSpace(req.Subject)
	var smsSenderID *string
	var voiceSender store.VoiceSender
	switch channel {
	case "email":
		if from == "" {
			fail(c, http.StatusBadRequest, "invalid_request", "from is required for email verifications.")
			return
		}
		if subject == "" {
			subject = fmt.Sprintf("Your %s verification code", brand)
		}
		if len(subject) > 200 || strings.ContainsAny(subject, "\r\n") {
			fail(c, http.StatusBadRequest, "invalid_subject", "subject must be one line of at most 200 characters.")
			return
		}
	case "sms":
		if mode == string(apikey.Live) {
			if sid := strings.TrimSpace(req.SenderID); sid != "" {
				snd, err := h.store.GetSMSSender(ctx, projectID, sid)
				if errors.Is(err, store.ErrNotFound) {
					fail(c, http.StatusNotFound, "sms_sender_not_found", "No such SMS sender in this project.")
					return
				}
				if err != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the SMS sender. Try again shortly.")
					return
				}
				if !snd.Enabled {
					fail(c, http.StatusBadRequest, "invalid_request", "That SMS sender is disabled.")
					return
				}
				smsSenderID = &snd.ID
			} else {
				snd, err := h.store.FirstEnabledSMSSender(ctx, projectID)
				if errors.Is(err, store.ErrNotFound) {
					fail(c, http.StatusBadRequest, "no_sms_sender", "This project has no enabled SMS sender; create one at POST /v1/sms/senders first.")
					return
				}
				if err != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign an SMS sender. Try again shortly.")
					return
				}
				smsSenderID = &snd.ID
			}
		}
	case "voice":
		if mode == string(apikey.Live) {
			if sid := strings.TrimSpace(req.SenderID); sid != "" {
				voiceSender, err = h.store.GetVoiceSender(ctx, projectID, sid)
				if errors.Is(err, store.ErrNotFound) {
					fail(c, http.StatusNotFound, "voice_sender_not_found", "No such voice sender in this project.")
					return
				}
				if err != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the voice sender. Try again shortly.")
					return
				}
				if !voiceSender.Enabled {
					fail(c, http.StatusBadRequest, "invalid_request", "That voice sender is disabled.")
					return
				}
			} else {
				voiceSender, err = h.store.FirstEnabledVoiceSender(ctx, projectID)
				if errors.Is(err, store.ErrNotFound) {
					fail(c, http.StatusBadRequest, "no_voice_sender", "This project has no enabled voice sender; create one at POST /v1/voice/senders first.")
					return
				}
				if err != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Could not assign a voice sender. Try again shortly.")
					return
				}
			}
		}
	}

	// Persist the pending challenge first; the caller's Idempotency-Key is
	// never forwarded into the internal dispatch, so a replay can never
	// return a stale email while a new code is generated.
	verID := id.New("ver")
	v, err := h.store.CreateVerification(ctx, store.CreateVerificationInput{
		ID:          verID,
		ProjectID:   projectID,
		Mode:        mode,
		Channel:     channel,
		Recipient:   recipient,
		CodeHash:    digest,
		CodeSalt:    salt,
		MaxAttempts: maxAtt,
		Metadata:    meta,
		ExpiresAt:   time.Now().Add(time.Duration(ttlSec) * time.Second),
		Actor:       actorOf(c),
		BurstLimit:  verificationBurstLimit,
		BurstWindow: verificationBurstWindow,
		DailyLimit:  verificationDailyLimit,
		DailyWindow: verificationDailyWindow,
	})
	if errors.Is(err, store.ErrVerificationRateLimited) {
		c.Header("Retry-After", "60")
		fail(c, http.StatusTooManyRequests, "verification_rate_limited", "Too many verification codes requested for that destination. Wait before requesting another.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "create verification", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create verification. Try again shortly.")
		return
	}
	failChallenge := func(detail string) {
		if _, ferr := h.store.FailVerification(ctx, projectID, mode, v.ID, detail, actorOf(c)); ferr != nil {
			h.log.ErrorContext(ctx, "mark verification failed after dispatch error", "error", ferr, "verification_id", v.ID)
		}
	}

	var messageID string
	switch channel {
	case "email":
		textBody := fmt.Sprintf("Your %s verification code is %s. It expires in %d minutes.", brand, code, mins)
		htmlBody := fmt.Sprintf("<p>Your %s verification code is <strong>%s</strong>.</p><p>It expires in %d minutes.</p>", html.EscapeString(brand), html.EscapeString(code), mins)
		sendReq := sendEmailRequest{
			From:    from,
			To:      []string{recipient},
			Subject: subject,
		}
		if tid := strings.TrimSpace(req.TemplateID); tid != "" {
			sendReq.TemplateID = tid
			sendReq.Variables = map[string]string{
				"code":            code,
				"expires_minutes": fmt.Sprint(mins),
				"brand_name":      brand,
			}
		} else {
			sendReq.Text = &textBody
			sendReq.HTML = &htmlBody
		}
		em, _, rerr := h.queueEmail(ctx, projectID, mode, sendReq, "verification:"+v.ID, actorOf(c))
		if rerr != nil {
			failChallenge("Could not dispatch verification email.")
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		messageID = em.ID

	case "sms":
		if mode == string(apikey.Live) {
			body := fmt.Sprintf("Your %s verification code is %s. Expires in %d min.", brand, code, mins)
			smsMsg, _, err := h.store.CreateSMSMessage(ctx, store.CreateSMSInput{
				ProjectID: projectID,
				SenderID:  smsSenderID,
				ToNumber:  recipient,
				Body:      body,
				Metadata:  json.RawMessage(`{"purpose":"verification"}`),
				Actor:     actorOf(c),
				DailyCap:  h.smsDailyCap,
			})
			if errors.Is(err, store.ErrSMSDailyLimit) {
				failChallenge("Daily SMS cap reached.")
				fail(c, http.StatusTooManyRequests, "daily_cap_reached", smsDailyCapMessage)
				return
			}
			if err != nil {
				h.log.ErrorContext(ctx, "queue verification sms", "error", err)
				failChallenge("Could not queue verification SMS.")
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the verification SMS.")
				return
			}
			messageID = smsMsg.ID
		}

	case "voice":
		if mode == string(apikey.Live) {
			digits := strings.Join(strings.Split(code, ""), ", ")
			tts := fmt.Sprintf("Your %s verification code is %s. Repeated: %s.", brand, digits, digits)
			call, _, err := h.store.CreateVoiceCall(ctx, store.CreateVoiceCallInput{
				ProjectID:  projectID,
				Mode:       mode,
				SenderID:   &voiceSender.ID,
				ToNumber:   recipient,
				FromNumber: voiceSender.FromNumber,
				TTSText:    &tts,
				Metadata:   json.RawMessage(`{"purpose":"verification"}`),
				Actor:      actorOf(c),
				DailyCap:   h.voiceDailyCap,
			})
			if errors.Is(err, store.ErrVoiceDailyLimit) {
				failChallenge("Daily voice call cap reached.")
				fail(c, http.StatusTooManyRequests, "daily_cap_reached", voiceDailyCapMessage)
				return
			}
			if err != nil {
				h.log.ErrorContext(ctx, "queue verification voice call", "error", err)
				failChallenge("Could not queue verification voice call.")
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not queue the verification voice call.")
				return
			}
			messageID = call.ID
		}
	}

	if messageID != "" {
		updated, err := h.store.SetVerificationMessage(ctx, projectID, mode, v.ID, messageID)
		if err != nil {
			h.log.ErrorContext(ctx, "attach verification message", "error", err, "verification_id", v.ID)
			failChallenge("Could not record the dispatched message id.")
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create verification. Try again shortly.")
			return
		}
		v = updated
	}
	testCode := ""
	if mode == string(apikey.Test) {
		testCode = code
	}
	c.JSON(http.StatusCreated, verificationJSON(v, testCode))
}

func (h *handlers) listVerifications(c *gin.Context) {
	key := keyOf(c)
	mode := string(key.Mode)
	if mode == "" {
		mode = string(apikey.Live)
	}
	f := store.VerificationFilter{
		Mode:    mode,
		Status:  strings.TrimSpace(c.Query("status")),
		Channel: strings.TrimSpace(c.Query("channel")),
		To:      strings.TrimSpace(c.Query("to")),
	}
	if f.Channel == "email" && f.To != "" {
		f.To = strings.ToLower(f.To)
	}
	if f.Status != "" && f.Status != "pending" && f.Status != "verified" && f.Status != "failed" && f.Status != "expired" && f.Status != "canceled" {
		fail(c, http.StatusBadRequest, "invalid_filter", "status must be pending, verified, failed, expired or canceled.")
		return
	}
	if f.Channel != "" && f.Channel != "email" && f.Channel != "sms" && f.Channel != "voice" {
		fail(c, http.StatusBadRequest, "invalid_filter", "channel must be email, sms or voice.")
		return
	}
	rows, next, err := h.store.ListVerifications(c.Request.Context(), key.ProjectID, f, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list verifications. Try again shortly.")
		return
	}
	data := make([]gin.H, 0, len(rows))
	for _, v := range rows {
		data = append(data, verificationJSON(v, ""))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) getVerification(c *gin.Context) {
	key := keyOf(c)
	mode := string(key.Mode)
	if mode == "" {
		mode = string(apikey.Live)
	}
	v, err := h.store.GetVerification(c.Request.Context(), key.ProjectID, mode, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no verification with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read that verification. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, verificationJSON(v, ""))
}

func (h *handlers) checkVerification(c *gin.Context) {
	var req checkVerificationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	code := strings.TrimSpace(req.Code)
	if len(code) < 4 || len(code) > 12 {
		fail(c, http.StatusBadRequest, "invalid_request", "code must be between 4 and 12 characters.")
		return
	}
	key := keyOf(c)
	mode := string(key.Mode)
	if mode == "" {
		mode = string(apikey.Live)
	}
	v, valid, err := h.store.CheckVerificationAny(c.Request.Context(), key.ProjectID, mode, c.Param("id"), func(salt, hash []byte) bool {
		return h.verificationMatches(salt, hash, code)
	}, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no verification with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check that verification. Try again shortly.")
		return
	}
	remaining := 0
	if v.Status == "pending" && v.MaxAttempts > v.Attempts {
		remaining = v.MaxAttempts - v.Attempts
	}
	c.JSON(http.StatusOK, gin.H{
		"id":                 v.ID,
		"status":             v.Status,
		"valid":              valid,
		"attempts":           v.Attempts,
		"max_attempts":       v.MaxAttempts,
		"remaining_attempts": remaining,
		"verified_at":        v.VerifiedAt,
	})
}

func (h *handlers) cancelVerification(c *gin.Context) {
	key := keyOf(c)
	mode := string(key.Mode)
	if mode == "" {
		mode = string(apikey.Live)
	}
	v, err := h.store.CancelVerification(c.Request.Context(), key.ProjectID, mode, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no verification with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrVerificationNotPending) {
		fail(c, http.StatusConflict, "verification_not_pending", "Only pending verifications can be canceled.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not cancel that verification. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, verificationJSON(v, ""))
}

func (h *handlers) registerVerificationRoutes(v1 *gin.RouterGroup) {
	v1.POST("/verifications", need(apikey.VerificationsWrite), h.createVerification)
	v1.GET("/verifications", need(apikey.VerificationsRead), h.listVerifications)
	v1.GET("/verifications/:id", need(apikey.VerificationsRead), h.getVerification)
	v1.POST("/verifications/:id/check", need(apikey.VerificationsWrite), h.checkVerification)
	v1.POST("/verifications/:id/cancel", need(apikey.VerificationsWrite), h.cancelVerification)
}
