package api

import (
	"context"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/settings"
)

func (h *handlers) registerInstanceSettingsRoutes(v1 *gin.RouterGroup) {
	v1.GET("/settings/schema", need(apikey.SettingsAdmin), h.getSettingsSchema)
	v1.GET("/settings/instance", need(apikey.SettingsAdmin), h.getInstanceSettings)
	v1.PATCH("/settings/instance", need(apikey.SettingsAdmin), h.updateInstanceSettings)
	v1.DELETE("/settings/instance/:key", need(apikey.SettingsAdmin), h.unsetInstanceSetting)
	v1.POST("/settings/instance/sync", need(apikey.SettingsAdmin), h.syncInstanceSettings)
}

func (h *handlers) instanceEnvLookup() func(string) string {
	if h.envLookup != nil {
		return h.envLookup
	}
	return os.Getenv
}

func (h *handlers) loadInstanceOverrides(ctx context.Context) (map[string]settings.StoredOverride, error) {
	rows, err := h.store.ListInstanceSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]settings.StoredOverride, len(rows))
	for _, r := range rows {
		entry, ok := settings.Lookup(r.Key)
		if !ok {
			continue
		}
		val := ""
		if entry.Secret {
			if len(r.ValueEncrypted) > 0 {
				plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, r.ValueEncrypted)
				if err != nil {
					h.log.WarnContext(ctx, "could not decrypt instance setting", "key", r.Key, "error", err)
					continue
				}
				val = string(plain)
			}
		} else if r.ValueText != nil {
			val = *r.ValueText
		}
		out[entry.Key] = settings.StoredOverride{
			Key:       entry.Key,
			Value:     val,
			UpdatedAt: r.UpdatedAt,
			UpdatedBy: r.UpdatedBy,
		}
	}
	return out, nil
}

func (h *handlers) buildInstanceSettingsSnapshot(ctx context.Context, syncResult *settings.SyncResult) (gin.H, error) {
	overrides, err := h.loadInstanceOverrides(ctx)
	if err != nil {
		return nil, err
	}
	var fileVals map[string]string
	var readErr error
	if h.envFilePath != "" {
		fileVals, readErr = settings.ReadEnvFile(h.envFilePath)
	}
	resolved, drifted := settings.Resolve(overrides, h.instanceEnvLookup(), fileVals)
	restartReq := false
	for _, r := range resolved {
		if r.RestartRequired {
			restartReq = true
			break
		}
	}
	envSync := settings.SyncResult{Status: settings.SyncUnconfigured}
	if syncResult != nil {
		envSync = *syncResult
		if len(envSync.DriftedKeys) == 0 && len(drifted) > 0 {
			envSync.DriftedKeys = drifted
		}
	} else if h.envFilePath != "" {
		envSync.Path = h.envFilePath
		if readErr != nil {
			envSync.Status = settings.SyncError
			envSync.Error = readErr.Error()
		} else if len(drifted) > 0 {
			envSync.Status = settings.SyncPending
			envSync.DriftedKeys = drifted
		} else {
			envSync.Status = settings.SyncSynced
		}
	}
	return gin.H{
		"settings":         resolved,
		"env_sync":         envSync,
		"restart_required": restartReq,
	}, nil
}

func (h *handlers) applyHotReloadableSetting(key, val string) {
	switch key {
	case "tls_pq_mode":
		if mode, err := pqc.ParseTLSMode(val); err == nil {
			pqc.SetDefaultTLSMode(mode)
		}
	case "encrypt_bodies_at_rest":
		on := strings.EqualFold(val, "true") || val == "1"
		h.encryptBodiesDefault = on
		h.store.SetEncryptBodiesDefault(on)
	}
}

func (h *handlers) getSettingsSchema(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"groups":   settings.Groups(),
		"settings": settings.Registry(),
	})
}

func (h *handlers) getInstanceSettings(c *gin.Context) {
	snap, err := h.buildInstanceSettingsSnapshot(c.Request.Context(), nil)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get instance settings", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read instance settings. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, snap)
}

type updateInstanceSettingsRequest struct {
	Values map[string]string `json:"values"`
	DryRun bool              `json:"dry_run"`
}

func (h *handlers) updateInstanceSettings(c *gin.Context) {
	var req updateInstanceSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid instance settings JSON.")
		return
	}
	if len(req.Values) == 0 {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide at least one setting key and value.")
		return
	}
	ctx := c.Request.Context()
	overrides, err := h.loadInstanceOverrides(ctx)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read existing instance settings.")
		return
	}
	var fileVals map[string]string
	if h.envFilePath != "" {
		fileVals, _ = settings.ReadEnvFile(h.envFilePath)
	}
	beforeResolved, _ := settings.Resolve(overrides, h.instanceEnvLookup(), fileVals)
	beforeByKey := map[string]settings.ResolvedEntry{}
	for _, r := range beforeResolved {
		beforeByKey[r.Key] = r
	}

	type validated struct {
		entry settings.Entry
		val   string
	}
	var batch []validated
	changes := make([]gin.H, 0, len(req.Values))
	for rawKey, rawVal := range req.Values {
		entry, ok := settings.Lookup(rawKey)
		if !ok {
			fail(c, http.StatusBadRequest, "unknown_setting", "Unknown setting key: "+rawKey)
			return
		}
		if entry.BootstrapOnly {
			fail(c, http.StatusBadRequest, "bootstrap_only", entry.EnvVar+" is bootstrap-only and can only be set in the environment.")
			return
		}
		val := strings.TrimSpace(rawVal)
		if err := settings.ValidateValue(entry, val); err != nil {
			fail(c, http.StatusBadRequest, "invalid_setting", err.Error())
			return
		}
		batch = append(batch, validated{entry: entry, val: val})
		prev := beforeByKey[entry.Key]
		beforeDisp := prev.Value
		afterDisp := val
		if entry.Secret {
			beforeDisp = "(not set)"
			if prev.SecretSet {
				beforeDisp = "(set)"
			}
			afterDisp = "(not set)"
			if val != "" {
				afterDisp = "(set)"
			}
		}
		changes = append(changes, gin.H{
			"key":              entry.Key,
			"env_var":          entry.EnvVar,
			"before":           beforeDisp,
			"after":            afterDisp,
			"secret":           entry.Secret,
			"restart_required": !entry.HotReloadable,
		})
	}

	if req.DryRun {
		snap, err := h.buildInstanceSettingsSnapshot(ctx, nil)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not preview instance settings.")
			return
		}
		snap["dry_run"] = true
		snap["changes"] = changes
		c.JSON(http.StatusOK, snap)
		return
	}

	actor := actorOf(c)
	for _, item := range batch {
		if err := h.store.UpsertInstanceSetting(ctx, item.entry.Key, item.val, item.entry.Secret, h.secretKeyring, h.secretKey, actor); err != nil {
			h.log.ErrorContext(ctx, "upsert instance setting", "key", item.entry.Key, "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save instance setting "+item.entry.Key+".")
			return
		}
		if item.entry.HotReloadable {
			h.applyHotReloadableSetting(item.entry.Key, item.val)
		}
	}

	var syncRes *settings.SyncResult
	if h.envFilePath != "" {
		nextOverrides, lerr := h.loadInstanceOverrides(ctx)
		if lerr == nil {
			res, serr := settings.SyncEnvFile(h.envFilePath, settings.DesiredEnvMap(nextOverrides), settings.OwnedEnvVars())
			if serr != nil {
				h.log.WarnContext(ctx, "env file sync failed", "path", h.envFilePath, "error", serr)
			}
			syncRes = &res
		}
	}
	snap, err := h.buildInstanceSettingsSnapshot(ctx, syncRes)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Saved settings, but could not reload snapshot.")
		return
	}
	snap["dry_run"] = false
	snap["changes"] = changes
	c.JSON(http.StatusOK, snap)
}

func (h *handlers) unsetInstanceSetting(c *gin.Context) {
	entry, ok := settings.Lookup(c.Param("key"))
	if !ok {
		fail(c, http.StatusBadRequest, "unknown_setting", "Unknown setting key: "+c.Param("key"))
		return
	}
	if entry.BootstrapOnly {
		fail(c, http.StatusBadRequest, "bootstrap_only", entry.EnvVar+" is bootstrap-only and cannot be unset via the API.")
		return
	}
	ctx := c.Request.Context()
	removed, err := h.store.DeleteInstanceSetting(ctx, entry.Key, actorOf(c))
	if err != nil {
		h.log.ErrorContext(ctx, "delete instance setting", "key", entry.Key, "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not unset instance setting "+entry.Key+".")
		return
	}
	if entry.HotReloadable {
		fallback := h.instanceEnvLookup()(entry.EnvVar)
		if fallback == "" {
			fallback = entry.Default
		}
		h.applyHotReloadableSetting(entry.Key, fallback)
	}
	var syncRes *settings.SyncResult
	if h.envFilePath != "" {
		nextOverrides, lerr := h.loadInstanceOverrides(ctx)
		if lerr == nil {
			res, serr := settings.SyncEnvFile(h.envFilePath, settings.DesiredEnvMap(nextOverrides), settings.OwnedEnvVars())
			if serr != nil {
				h.log.WarnContext(ctx, "env file sync failed after unset", "path", h.envFilePath, "error", serr)
			}
			syncRes = &res
		}
	}
	snap, err := h.buildInstanceSettingsSnapshot(ctx, syncRes)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Unset setting, but could not reload snapshot.")
		return
	}
	snap["removed"] = removed
	c.JSON(http.StatusOK, snap)
}

func (h *handlers) syncInstanceSettings(c *gin.Context) {
	ctx := c.Request.Context()
	overrides, err := h.loadInstanceOverrides(ctx)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load instance settings overrides.")
		return
	}
	res := settings.SyncResult{Status: settings.SyncUnconfigured}
	if h.envFilePath != "" {
		r, serr := settings.SyncEnvFile(h.envFilePath, settings.DesiredEnvMap(overrides), settings.OwnedEnvVars())
		if serr != nil {
			h.log.WarnContext(ctx, "manual env file sync failed", "path", h.envFilePath, "error", serr)
		}
		res = r
	}
	snap, err := h.buildInstanceSettingsSnapshot(ctx, &res)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not inspect restart state.")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"env_sync":         snap["env_sync"],
		"restart_required": snap["restart_required"],
	})
}
