package api

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

type createAPIKeyRequest struct {
	Name         string   `json:"name"`
	Scopes       []string `json:"scopes"`
	Mode         string   `json:"mode"`
	ExpiresAt    *string  `json:"expires_at"`
	AllowedCIDRs []string `json:"allowed_cidrs"`
}

func apiKeyJSON(k store.APIKey) gin.H {
	mode := k.Mode
	if mode == "" {
		mode = string(apikey.Live)
	}
	cidrs := k.AllowedCIDRs
	if cidrs == nil {
		cidrs = []string{}
	}
	return gin.H{"id": k.ID, "name": k.Name, "prefix": k.Prefix, "mode": mode, "scopes": k.Scopes,
		"created_at": k.CreatedAt, "last_used_at": k.LastUsedAt, "last_mcp_at": k.LastMcpAt, "revoked_at": k.RevokedAt,
		"expires_at": k.ExpiresAt, "allowed_cidrs": cidrs}
}

func validScopes(values []string) ([]apikey.Scope, bool) {
	out := make([]apikey.Scope, 0, len(values))
	for _, v := range values {
		if !apikey.ValidScope(v) {
			return nil, false
		}
		out = append(out, apikey.Scope(v))
	}
	return out, len(out) > 0
}

func (h *handlers) createAPIKey(c *gin.Context) {
	var req createAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid API-key JSON.")
		return
	}
	requestedScopes := req.Scopes
	if len(requestedScopes) == 0 {
		// Tokens default to read-only; writes are opt-in.
		requestedScopes = []string{string(apikey.Read)}
	}
	scopes, ok := validScopes(requestedScopes)
	if strings.TrimSpace(req.Name) == "" || utf8.RuneCountInString(req.Name) > 120 || !ok || !apikey.ValidMode(req.Mode) {
		fail(c, http.StatusBadRequest, "invalid_request", "name, valid scopes (omitted defaults to read) and a valid mode (live or test) are required.")
		return
	}
	// A key may mint only scopes it effectively holds, so an apikeys:admin
	// key cannot escalate itself into a full admin key.
	if !apikey.CanGrant(keyOf(c).Scopes, scopes) {
		fail(c, http.StatusForbidden, "forbidden", "This API key cannot grant scopes it does not hold.")
		return
	}
	mode := apikey.Live
	if req.Mode == string(apikey.Test) {
		mode = apikey.Test
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpiresAt))
		if err != nil || !t.After(time.Now().UTC()) {
			fail(c, http.StatusBadRequest, "invalid_request", "expires_at must be an RFC3339 timestamp in the future.")
			return
		}
		expiresAt = &t
	}
	cidrs, okCIDRs := apikey.ParseCIDRs(req.AllowedCIDRs)
	if !okCIDRs {
		fail(c, http.StatusBadRequest, "invalid_request", "allowed_cidrs must be at most 16 CIDR prefixes or IP addresses.")
		return
	}
	k, plain, err := h.store.CreateAPIKeyWithPolicy(c.Request.Context(), keyOf(c).ProjectID, req.Name, scopes, mode, expiresAt, cidrs, actorOf(c))
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the API key. Try again shortly.")
		return
	}
	out := apiKeyJSON(k)
	out["key"] = plain
	c.JSON(http.StatusCreated, out)
}

func (h *handlers) listAPIKeys(c *gin.Context) {
	keys, err := h.store.ListAPIKeys(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list API keys. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, k := range keys {
		data = append(data, apiKeyJSON(k))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) revokeAPIKey(c *gin.Context) {
	if c.Param("id") == keyOf(c).ID {
		fail(c, http.StatusBadRequest, "cannot_revoke_current_key", "Use another key to revoke the one making this request.")
		return
	}
	err := h.store.RevokeAPIKey(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no active API key with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke the API key. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) registerAPIKeyRoutes(v1 *gin.RouterGroup) {
	v1.POST("/api-keys", need(apikey.ApiKeysAdmin), needLiveKey(), h.createAPIKey)
	v1.GET("/api-keys", need(apikey.ApiKeysAdmin), needLiveKey(), h.listAPIKeys)
	v1.DELETE("/api-keys/:id", need(apikey.ApiKeysAdmin), needLiveKey(), h.revokeAPIKey)
}
