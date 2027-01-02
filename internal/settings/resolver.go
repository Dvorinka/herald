package settings

import (
	"time"
)

const (
	SourceOverride = "override"
	SourceEnv      = "env"
	SourceDefault  = "default"
)

// StoredOverride holds one decrypted explicit override loaded from Postgres.
type StoredOverride struct {
	Key       string
	Value     string
	UpdatedAt time.Time
	UpdatedBy string
}

// ResolvedEntry is the redacted view exposed by API, CLI, MCP, and UI.
type ResolvedEntry struct {
	Key             string     `json:"key"`
	EnvVar          string     `json:"env_var"`
	Group           string     `json:"group"`
	Type            ValueType  `json:"type"`
	Enum            []string   `json:"enum,omitempty"`
	Value           string     `json:"value"`
	Default         string     `json:"default"`
	Source          string     `json:"source"`
	Secret          bool       `json:"secret"`
	SecretSet       bool       `json:"secret_set"`
	BootstrapOnly   bool       `json:"bootstrap_only"`
	HotReloadable   bool       `json:"hot_reloadable"`
	RestartRequired bool       `json:"restart_required"`
	Drifted         bool       `json:"drifted"`
	Description     string     `json:"description"`
	UpdatedAt       *time.Time `json:"updated_at,omitempty"`
	UpdatedBy       string     `json:"updated_by,omitempty"`
}

// Resolve computes effective settings using strict precedence:
// DB override > process env / managed env file > typed schema default.
// Secret values are never populated in Value; SecretSet reflects presence.
func Resolve(overrides map[string]StoredOverride, getenv func(string) string, envFileVals map[string]string) ([]ResolvedEntry, []string) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	out := make([]ResolvedEntry, 0, len(registry))
	var drifted []string
	for _, e := range registry {
		ov, hasOv := overrides[e.Key]
		envVal := getenv(e.EnvVar)
		fileVal, hasFile := envFileVals[e.EnvVar]
		if envVal == "" && hasFile {
			envVal = fileVal
		}
		effective := e.Default
		source := SourceDefault
		var updatedAt *time.Time
		updatedBy := ""
		isDrifted := false
		if hasOv && !e.BootstrapOnly {
			effective = ov.Value
			source = SourceOverride
			t := ov.UpdatedAt
			updatedAt = &t
			updatedBy = ov.UpdatedBy
			if envFileVals != nil && (!hasFile || fileVal != ov.Value) {
				isDrifted = true
				drifted = append(drifted, e.Key)
			}
		} else if envVal != "" {
			effective = envVal
			source = SourceEnv
		}
		secretSet := false
		displayVal := effective
		if e.Secret {
			secretSet = effective != ""
			displayVal = ""
		}
		out = append(out, ResolvedEntry{
			Key:             e.Key,
			EnvVar:          e.EnvVar,
			Group:           e.Group,
			Type:            e.Type,
			Enum:            e.Enum,
			Value:           displayVal,
			Default:         e.Default,
			Source:          source,
			Secret:          e.Secret,
			SecretSet:       secretSet,
			BootstrapOnly:   e.BootstrapOnly,
			HotReloadable:   e.HotReloadable,
			RestartRequired: hasOv && !e.BootstrapOnly && !e.HotReloadable,
			Drifted:         isDrifted,
			Description:     e.Description,
			UpdatedAt:       updatedAt,
			UpdatedBy:       updatedBy,
		})
	}
	return out, drifted
}

// DesiredEnvMap builds the ENV-var map for SyncEnvFile from explicit DB overrides.
func DesiredEnvMap(overrides map[string]StoredOverride) map[string]string {
	desired := make(map[string]string, len(overrides))
	for k, ov := range overrides {
		e, ok := Lookup(k)
		if !ok || e.BootstrapOnly {
			continue
		}
		desired[e.EnvVar] = ov.Value
	}
	return desired
}

// LayeredGetenv returns a getenv wrapper where non-bootstrap DB overrides win
// over process environment values.
func LayeredGetenv(overrides map[string]StoredOverride, base func(string) string) func(string) string {
	return func(envVar string) string {
		if e, ok := byEnv[envVar]; ok && !e.BootstrapOnly {
			if ov, hasOv := overrides[e.Key]; hasOv {
				return ov.Value
			}
		}
		if base == nil {
			return ""
		}
		return base(envVar)
	}
}
