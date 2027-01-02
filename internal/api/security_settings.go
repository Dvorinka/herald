package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type securitySettingsUpdateRequest struct {
	RequireTOTP         *bool   `json:"require_totp"`
	EncryptBodiesAtRest *bool   `json:"encrypt_bodies_at_rest"`
	SIEMEnabled         *bool   `json:"siem_enabled"`
	SIEMWebhookURL      *string `json:"siem_webhook_url"`
}

func (h *handlers) registerSecuritySettingsRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/security", need(apikey.SettingsAdmin), h.getSecuritySettings)
	v1.PATCH("/settings/security", need(apikey.SettingsAdmin), h.patchSecuritySettings)
}

func (h *handlers) getSecuritySettings(c *gin.Context) {
	out, err := h.store.GetSecuritySettings(c.Request.Context(), keyOf(c).ProjectID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no such project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get security settings", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read security settings. Try again shortly.")
		return
	}
	if h.encryptBodiesDefault {
		out.InstanceEncryptBodiesAtRest = true
	}
	c.JSON(http.StatusOK, out)
}

func (h *handlers) patchSecuritySettings(c *gin.Context) {
	var req securitySettingsUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid security settings JSON.")
		return
	}
	if req.RequireTOTP == nil && req.EncryptBodiesAtRest == nil && req.SIEMEnabled == nil && req.SIEMWebhookURL == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Give at least one security setting to change.")
		return
	}
	upd := store.SecuritySettingsUpdate{
		RequireTOTP:         req.RequireTOTP,
		EncryptBodiesAtRest: req.EncryptBodiesAtRest,
		SIEMEnabled:         req.SIEMEnabled,
	}
	if req.SIEMWebhookURL != nil {
		trimmed := strings.TrimSpace(*req.SIEMWebhookURL)
		if trimmed == "" {
			upd.ClearSIEMURL = true
		} else {
			if err := h.webhookGuard.ValidateURL(c.Request.Context(), trimmed); err != nil {
				fail(c, http.StatusBadRequest, "invalid_url", "That SIEM webhook URL is not allowed: "+err.Error())
				return
			}
			sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, []byte(trimmed))
			if err != nil {
				h.log.ErrorContext(c.Request.Context(), "seal siem webhook url", "error", err)
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not store the SIEM webhook URL.")
				return
			}
			upd.SIEMWebhookURLEnc = sealed
		}
	}
	out, err := h.store.UpdateSecuritySettings(c.Request.Context(), keyOf(c).ProjectID, upd, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no such project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "update security settings", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update security settings. Try again shortly.")
		return
	}
	if h.encryptBodiesDefault {
		out.InstanceEncryptBodiesAtRest = true
	}
	c.JSON(http.StatusOK, out)
}
