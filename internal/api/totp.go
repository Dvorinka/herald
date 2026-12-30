package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// Authenticator-app TOTP (RFC 6238): SHA-1, 30-second steps, six digits,
// one step of clock skew either way. The shared secret is sealed with
// HERALD_SECRET_KEY like webhook secrets and DKIM keys; the plaintext only
// crosses the wire once, in the enrollment response.

const (
	totpPeriod       = 30 * time.Second
	totpSecretLen    = 20
	recoveryCount    = 8
	recoveryAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 32 unambiguous symbols
)

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func totpStepAt(t time.Time) int64 { return t.Unix() / int64(totpPeriod/time.Second) }

// currentTotpCode is the six-digit code for one time step.
func currentTotpCode(secretBytes []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secretBytes)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (int32(sum[offset])&0x7f)<<24 | (int32(sum[offset+1])&0xff)<<16 |
		(int32(sum[offset+2])&0xff)<<8 | (int32(sum[offset+3]) & 0xff)
	return fmt.Sprintf("%06d", value%1000000)
}

// matchTotpCode returns the step a submitted code belongs to, accepting the
// current step and one step of skew either way.
func matchTotpCode(secretBytes []byte, code string, now time.Time) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return 0, false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	step := totpStepAt(now)
	for _, candidate := range []int64{step - 1, step, step + 1} {
		if candidate < 0 {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(currentTotpCode(secretBytes, candidate))) == 1 {
			return candidate, true
		}
	}
	return 0, false
}

func normalizeRecoveryCode(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	code = strings.ReplaceAll(code, "-", "")
	return strings.ReplaceAll(code, " ", "")
}

func recoveryHash(code string) []byte {
	sum := sha256.Sum256([]byte(normalizeRecoveryCode(code)))
	return sum[:]
}

// newRecoveryCodes returns plain codes for the one-time response and their
// hashes for storage; the plain codes are never persisted.
func newRecoveryCodes() ([]string, [][]byte, error) {
	codes := make([]string, 0, recoveryCount)
	hashes := make([][]byte, 0, recoveryCount)
	raw := make([]byte, 10)
	for range recoveryCount {
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, err
		}
		symbols := make([]byte, 10)
		for i, b := range raw {
			symbols[i] = recoveryAlphabet[int(b)%len(recoveryAlphabet)]
		}
		code := string(symbols[:5]) + "-" + string(symbols[5:])
		codes = append(codes, code)
		hashes = append(hashes, recoveryHash(code))
	}
	return codes, hashes, nil
}

// verifyEnabledTotp checks a submitted code against an enabled enrollment:
// a time-step code is consumed so it cannot be replayed, and a recovery
// code is spent on first use.
func (h *handlers) verifyEnabledTotp(ctx context.Context, userID string, st store.TotpState, code string) (bool, error) {
	encoded, err := secret.OpenWith(h.secretKeyring, h.secretKey, st.SecretEnc)
	if err != nil {
		return false, err
	}
	secretBytes, err := totpEncoding.DecodeString(string(encoded))
	if err != nil {
		return false, err
	}
	if step, ok := matchTotpCode(secretBytes, code, time.Now()); ok {
		return h.store.ConsumeTotpStep(ctx, userID, step)
	}
	return h.store.UseRecoveryCode(ctx, userID, recoveryHash(code))
}

type totpCodeRequest struct {
	Code string `json:"code"`
}

func (h *handlers) bindTotpCode(c *gin.Context) (string, bool) {
	var req totpCodeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return "", false
	}
	return req.Code, true
}

func (h *handlers) totpState(c *gin.Context, userID string) (store.TotpState, bool) {
	st, err := h.store.TotpForUser(c.Request.Context(), userID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return store.TotpState{}, false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your security settings. Try again shortly.")
		return store.TotpState{}, false
	}
	return st, true
}

// revokeOtherTotpSessions revokes every live session except the current
// one after a TOTP lifecycle change and records a durable audit entry.
func (h *handlers) revokeOtherTotpSessions(c *gin.Context, u store.User, action string) bool {
	revoked, err := h.store.RevokeOtherSessions(c.Request.Context(), u.ID, sessionOf(c).ID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "revoke other sessions after totp change", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke your other sessions. Try again shortly.")
		return false
	}
	details, _ := json.Marshal(map[string]any{"revoked_sessions": revoked, "current_session_kept": true})
	if _, err := h.store.AppendAuditRecord(c.Request.Context(), store.AuditRecordInput{
		ActorType: "user", ActorID: u.ID, ActorName: u.Name, ActorIP: peerIP(c),
		Action: action, ResourceType: "user", ResourceID: u.ID, Details: details,
	}); err != nil {
		h.log.WarnContext(c.Request.Context(), "totp audit record", "error", err)
	}
	return true
}

func (h *handlers) enrollTotp(c *gin.Context) {
	u := userOf(c)
	st, ok := h.totpState(c, u.ID)
	if !ok {
		return
	}
	if st.Enabled {
		fail(c, http.StatusConflict, "totp_enabled", "Authenticator sign-in is already on for this account.")
		return
	}
	raw := make([]byte, totpSecretLen)
	if _, err := rand.Read(raw); err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not start enrollment.")
		return
	}
	encoded := totpEncoding.EncodeToString(raw)
	sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, []byte(encoded))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "TOTP secrets cannot be encrypted with this configuration.")
		return
	}
	if err := h.store.SetTotpPending(c.Request.Context(), u.ID, sealed); errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "totp_enabled", "Authenticator sign-in is already on for this account.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start enrollment. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"secret":      encoded,
		"otpauth_url": fmt.Sprintf("otpauth://totp/herald:%s?secret=%s&issuer=herald&digits=6&period=30", url.PathEscape(u.Email), encoded),
	})
}

func (h *handlers) confirmTotp(c *gin.Context) {
	u := userOf(c)
	if !h.allowAttemptSurface(c, "account:"+u.ID, loginEmailLimit, "account") {
		return
	}
	code, ok := h.bindTotpCode(c)
	if !ok {
		return
	}
	st, okState := h.totpState(c, u.ID)
	if !okState {
		return
	}
	if st.Enabled {
		fail(c, http.StatusConflict, "totp_enabled", "Authenticator sign-in is already on for this account.")
		return
	}
	if len(st.PendingEnc) == 0 {
		fail(c, http.StatusConflict, "totp_not_enrolling", "Start enrollment before confirming a code.")
		return
	}
	encoded, err := secret.OpenWith(h.secretKeyring, h.secretKey, st.PendingEnc)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the pending enrollment. Try again shortly.")
		return
	}
	raw, err := totpEncoding.DecodeString(string(encoded))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the pending enrollment. Try again shortly.")
		return
	}
	step, matched := matchTotpCode(raw, code, time.Now())
	if !matched {
		fail(c, http.StatusBadRequest, "invalid_totp_code", "That code is not right. Check the time on your authenticator app and try again.")
		return
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not create recovery codes.")
		return
	}
	if err := h.store.EnableTotp(c.Request.Context(), u.ID, step, hashes); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusConflict, "totp_not_enrolling", "Start enrollment before confirming a code.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not enable authenticator sign-in. Try again shortly.")
		return
	}
	if !h.revokeOtherTotpSessions(c, u, "auth.totp.enabled") {
		return
	}
	c.JSON(http.StatusOK, gin.H{"recovery_codes": codes})
}

// verifyTotpForSession is the shared gate for disabling TOTP and replacing
// recovery codes: the account must have TOTP on and the code must check out.
func (h *handlers) verifyTotpForSession(c *gin.Context, code string) bool {
	u := userOf(c)
	st, ok := h.totpState(c, u.ID)
	if !ok {
		return false
	}
	if !st.Enabled {
		fail(c, http.StatusConflict, "totp_not_enabled", "Authenticator sign-in is not on for this account.")
		return false
	}
	verified, err := h.verifyEnabledTotp(c.Request.Context(), u.ID, st, code)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check that code. Try again shortly.")
		return false
	}
	if !verified {
		fail(c, http.StatusBadRequest, "invalid_totp_code", "That code is not right.")
		return false
	}
	return true
}

func (h *handlers) disableTotp(c *gin.Context) {
	u := userOf(c)
	if !h.allowAttemptSurface(c, "account:"+u.ID, loginEmailLimit, "account") {
		return
	}
	code, ok := h.bindTotpCode(c)
	if !ok {
		return
	}
	if !h.verifyTotpForSession(c, code) {
		return
	}
	if err := h.store.DisableTotp(c.Request.Context(), u.ID); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not turn off authenticator sign-in. Try again shortly.")
		return
	}
	if !h.revokeOtherTotpSessions(c, u, "auth.totp.disabled") {
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) regenerateTotpRecoveryCodes(c *gin.Context) {
	u := userOf(c)
	if !h.allowAttemptSurface(c, "account:"+u.ID, loginEmailLimit, "account") {
		return
	}
	code, ok := h.bindTotpCode(c)
	if !ok {
		return
	}
	if !h.verifyTotpForSession(c, code) {
		return
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not create recovery codes.")
		return
	}
	if err := h.store.ReplaceRecoveryCodes(c.Request.Context(), u.ID, hashes); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not replace recovery codes. Try again shortly.")
		return
	}
	if !h.revokeOtherTotpSessions(c, u, "auth.totp.recovery_codes_regenerated") {
		return
	}
	c.JSON(http.StatusOK, gin.H{"recovery_codes": codes})
}
