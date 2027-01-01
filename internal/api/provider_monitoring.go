package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/store"
)

func (h *handlers) getProviderMonitoring(c *gin.Context) {
	p, err := h.store.GetProvider(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
		return
	}
	if p.Type != "ses" && p.Type != "sesv2" {
		fail(c, http.StatusBadRequest, "invalid_request", "Only Amazon SES providers expose live monitoring.")
		return
	}
	if p.Region == nil || *p.Region == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "This provider has no AWS region configured.")
		return
	}
	creds, err := h.openCredentials(p)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the stored credentials. Try again shortly.")
		return
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "This provider is not configured completely enough to monitor.")
		return
	}
	guard := h.webhookGuard
	if guard == nil {
		guard = netguard.NewDefault()
	}
	baseURL := ""
	if p.Host != nil {
		baseURL = *p.Host
	}
	adapter, err := provider.NewSESv2(provider.SESv2Config{
		Region:          *p.Region,
		AccessKeyID:     creds.AccessKeyID,
		SecretAccessKey: creds.SecretAccessKey,
		BaseURL:         baseURL,
		HTTPClient:      guard.HTTPClient(15 * time.Second),
	})
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_request", "This provider is not configured completely enough to monitor.")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	out, err := adapter.Monitoring(ctx)
	if err != nil {
		status, code := http.StatusServiceUnavailable, "provider_monitoring_failed"
		if provider.IsPermanent(err) {
			status, code = http.StatusBadGateway, "provider_monitoring_rejected"
		}
		fail(c, status, code, "The AWS monitoring query failed: "+err.Error())
		return
	}
	out.ProviderID = p.ID
	c.JSON(http.StatusOK, out)
}
