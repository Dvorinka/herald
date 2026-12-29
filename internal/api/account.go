package api

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/store"
)

// Account security for the signed-in user: the password and the dashboard
// sessions. Every operation is session+CSRF only (never an API key), and
// every query is scoped to the session's own user.

func (h *handlers) listMySessions(c *gin.Context) {
	sessions, err := h.store.ListSessionsForUser(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your sessions. Try again shortly.")
		return
	}
	currentID := sessionOf(c).ID
	out := make([]gin.H, 0, len(sessions))
	for _, sess := range sessions {
		out = append(out, gin.H{
			"id":           sess.ID,
			"created_at":   sess.CreatedAt,
			"last_seen_at": sess.LastSeenAt,
			"expires_at":   sess.ExpiresAt,
			"current":      sess.ID == currentID,
			"ip_address":   sess.IPAddress,
			"user_agent":   sess.UserAgent,
		})
	}
	c.JSON(http.StatusOK, gin.H{"sessions": out})
}

func (h *handlers) revokeMySession(c *gin.Context) {
	sessionID := c.Param("sessionId")
	if err := h.store.RevokeSessionForUser(c.Request.Context(), userOf(c).ID, sessionID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no session with that id for this account.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke that session. Try again shortly.")
		return
	}
	if sessionID == sessionOf(c).ID {
		clearSessionCookie(c, h.useSecureCookies(c))
	}
	u := userOf(c)
	h.appendAuthAudit(c, u.ID, u.Name, "auth.session.revoked", map[string]any{"session_id": sessionID})
	c.Status(http.StatusNoContent)
}

func (h *handlers) revokeOtherSessions(c *gin.Context) {
	revoked, err := h.store.RevokeOtherSessions(c.Request.Context(), userOf(c).ID, sessionOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke your other sessions. Try again shortly.")
		return
	}
	u := userOf(c)
	h.appendAuthAudit(c, u.ID, u.Name, "auth.sessions.revoked_others", map[string]any{"revoked": revoked})
	c.JSON(http.StatusOK, gin.H{"revoked": revoked})
}

type passwordChangeRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *handlers) changePassword(c *gin.Context) {
	u := userOf(c)
	if !h.allowAttemptSurface(c, "account:"+u.ID, loginEmailLimit, "account") {
		return
	}
	var req passwordChangeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	if !checkPassword(req.CurrentPassword, u.PasswordHash) {
		h.metrics.RecordAuthFailure("invalid_login")
		fail(c, http.StatusUnauthorized, "invalid_current_password", "That current password is not right.")
		return
	}
	newRunes := utf8.RuneCountInString(req.NewPassword)
	if newRunes < 12 || newRunes > 1024 {
		fail(c, http.StatusBadRequest, "invalid_request", "The new password must be 12 to 1024 characters.")
		return
	}
	hash, err := hashPassword(req.NewPassword)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not change your password.")
		return
	}
	if err := h.store.SetUserPassword(c.Request.Context(), u.ID, hash, sessionOf(c).ID); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not change your password. Try again shortly.")
		return
	}
	h.appendAuthAudit(c, u.ID, u.Name, "auth.password.changed", map[string]any{})
	c.Status(http.StatusNoContent)
}
