package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// mockHerald is an httptest herald /v1 stand-in covering the seven resources
// the provider manages. It stores request bodies, mimics server-side defaults
// and never echoes provider credentials or API key secrets on reads.
type mockHerald struct {
	mu       sync.Mutex
	items    map[string]map[string]map[string]any
	security map[string]any
	seq      int
	bodies   map[string]map[string]any // "METHOD path" -> decoded request body
	server   *httptest.Server
	client   *Client
	requests []string
}

func newMockHerald(t *testing.T) *mockHerald {
	t.Helper()
	m := &mockHerald{
		items:  map[string]map[string]map[string]any{},
		bodies: map[string]map[string]any{},
		security: map[string]any{
			"require_totp":                    false,
			"encrypt_bodies_at_rest":          false,
			"instance_encrypt_bodies_at_rest": false,
			"siem_enabled":                    false,
			"siem_webhook_set":                false,
		},
	}
	for _, c := range []string{"domains", "providers", "api-keys", "webhook-endpoints", "inbound-routes", "templates", "suppressions"} {
		m.items[c] = map[string]map[string]any{}
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	m.client = &Client{BaseURL: m.server.URL, APIKey: "testkey", Project: "default"}
	return m
}

func (m *mockHerald) handle(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer testkey" {
		writeJSON(w, http.StatusUnauthorized, errorEnvelope("unauthorized", "invalid API key"))
		return
	}
	if pm := r.Header.Get("Herald-Project"); pm != "" && pm != "default" {
		writeJSON(w, http.StatusBadRequest, errorEnvelope("invalid_project", "unexpected project header"))
		return
	}
	path := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[0] != "v1" {
		writeJSON(w, http.StatusNotFound, errorEnvelope("not_found", "route not found"))
		return
	}
	if path == "v1/settings/security" {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, cloneMap(m.security))
		case http.MethodPatch:
			var body map[string]any
			if r.Body != nil {
				raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
				if len(strings.TrimSpace(string(raw))) > 0 {
					_ = json.Unmarshal(raw, &body)
				}
			}
			m.bodies[r.Method+" "+r.URL.Path] = body
			for _, k := range []string{"require_totp", "encrypt_bodies_at_rest", "siem_enabled"} {
				if v, ok := body[k]; ok {
					m.security[k] = v
				}
			}
			if rawURL, ok := body["siem_webhook_url"].(string); ok {
				m.security["siem_webhook_set"] = strings.TrimSpace(rawURL) != ""
			}
			writeJSON(w, http.StatusOK, cloneMap(m.security))
		default:
			writeJSON(w, http.StatusMethodNotAllowed, errorEnvelope("method_not_allowed", "method not allowed"))
		}
		return
	}
	coll := parts[1]
	store, ok := m.items[coll]
	if !ok {
		writeJSON(w, http.StatusNotFound, errorEnvelope("not_found", "unknown collection"))
		return
	}
	var body map[string]any
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if len(strings.TrimSpace(string(raw))) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeJSON(w, http.StatusBadRequest, errorEnvelope("invalid_json", "bad request body"))
				return
			}
		}
	}
	m.bodies[r.Method+" "+r.URL.Path] = body

	if len(parts) == 2 {
		switch r.Method {
		case http.MethodGet:
			data := make([]map[string]any, 0, len(store))
			for _, obj := range store {
				data = append(data, cloneMap(obj))
			}
			writeJSON(w, http.StatusOK, map[string]any{"data": data})
		case http.MethodPost:
			m.seq++
			id := fmt.Sprintf("%s_%03d", collPrefix(coll), m.seq)
			obj, response := m.createObject(coll, id, body)
			store[id] = obj
			writeJSON(w, http.StatusCreated, response)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, errorEnvelope("method_not_allowed", "method not allowed"))
		}
		return
	}

	id := parts[2]
	obj, exists := store[id]
	if !exists {
		writeJSON(w, http.StatusNotFound, errorEnvelope("not_found", coll+" not found"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		resp := cloneMap(obj)
		delete(resp, "key")
		writeJSON(w, http.StatusOK, resp)
	case http.MethodPatch:
		if coll == "templates" {
			switch v := obj["version"].(type) {
			case int:
				obj["version"] = v + 1
			case float64:
				obj["version"] = int(v) + 1
			}
		}
		if coll == "providers" {
			// Credentials are write-only and never echoed back.
			for k, v := range body {
				if isProviderCredential(k) {
					continue
				}
				obj[k] = v
			}
		} else if coll == "webhook-endpoints" {
			for k, v := range body {
				if k == "custom_headers" {
					names := []any{}
					if hdrs, ok := v.(map[string]any); ok {
						for hk := range hdrs {
							names = append(names, hk)
						}
					}
					obj["custom_header_names"] = names
					continue
				}
				obj[k] = v
			}
		} else {
			for k, v := range body {
				obj[k] = v
			}
		}
		obj["updated_at"] = "2026-12-24T12:05:00Z"
		resp := cloneMap(obj)
		delete(resp, "key")
		writeJSON(w, http.StatusOK, resp)
	case http.MethodDelete:
		delete(store, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, errorEnvelope("method_not_allowed", "method not allowed"))
	}
}

func (m *mockHerald) createObject(coll, id string, body map[string]any) (stored, response map[string]any) {
	now := "2026-12-24T12:00:00Z"
	obj := cloneMap(body)
	obj["id"] = id
	switch coll {
	case "domains":
		obj["status"] = "pending"
		if _, ok := obj["sending"]; !ok {
			obj["sending"] = true
		}
		if _, ok := obj["receiving"]; !ok {
			obj["receiving"] = true
		}
		if _, ok := obj["provider"]; !ok {
			obj["provider"] = "ses"
		}
		if _, ok := obj["provider_id"]; !ok {
			obj["provider_id"] = nil
		}
		if _, ok := obj["region"]; !ok {
			obj["region"] = nil
		}
		obj["records_required"] = 4
		obj["records_found"] = 0
		obj["created_at"] = now
		return obj, cloneMap(obj)
	case "providers":
		if _, ok := obj["region"]; !ok {
			obj["region"] = nil
		}
		if _, ok := obj["host"]; !ok {
			obj["host"] = nil
		}
		if _, ok := obj["port"]; !ok {
			obj["port"] = nil
		}
		if _, ok := obj["security"]; !ok {
			obj["security"] = nil
		}
		obj["credentials_set"] = true
		obj["created_at"] = now
		obj["updated_at"] = now
		for k := range obj {
			if isProviderCredential(k) {
				delete(obj, k)
			}
		}
		return obj, cloneMap(obj)
	case "api-keys":
		if _, ok := obj["mode"]; !ok {
			obj["mode"] = "live"
		}
		if _, ok := obj["allowed_cidrs"]; !ok {
			obj["allowed_cidrs"] = []any{}
		}
		obj["prefix"] = "hk_test"
		obj["created_at"] = now
		obj["last_used_at"] = nil
		obj["revoked_at"] = nil
		if _, ok := obj["expires_at"]; !ok {
			obj["expires_at"] = nil
		}
		resp := cloneMap(obj)
		resp["key"] = "hk_test_secret_123"
		return obj, resp
	case "webhook-endpoints":
		if _, ok := obj["description"]; !ok {
			obj["description"] = ""
		}
		if _, ok := obj["inbound_include"]; !ok {
			obj["inbound_include"] = []any{}
		}
		if _, ok := obj["payload_format"]; !ok {
			obj["payload_format"] = "herald"
		}
		names := []any{}
		if hdrs, ok := obj["custom_headers"].(map[string]any); ok {
			for k := range hdrs {
				names = append(names, k)
			}
			delete(obj, "custom_headers")
		}
		obj["custom_header_names"] = names
		obj["status"] = "enabled"
		obj["waiting"] = 0
		obj["failing_since"] = nil
		obj["old_secret_expires_at"] = nil
		obj["disable_at"] = nil
		obj["created_at"] = now
		obj["secret"] = "whsec_test_secret"
		return obj, cloneMap(obj)
	case "inbound-routes":
		if _, ok := obj["position"]; !ok {
			obj["position"] = m.seq
		}
		if _, ok := obj["enabled"]; !ok {
			obj["enabled"] = true
		}
		if _, ok := obj["conditions"]; !ok {
			obj["conditions"] = map[string]any{}
		}
		if _, ok := obj["action_config"]; !ok {
			obj["action_config"] = map[string]any{}
		}
		obj["created_at"] = now
		obj["updated_at"] = now
		return obj, cloneMap(obj)
	case "templates":
		obj["version"] = 1
		if _, ok := obj["format"]; !ok {
			obj["format"] = "html"
		}
		if _, ok := obj["html"]; !ok {
			obj["html"] = nil
		}
		if _, ok := obj["text"]; !ok {
			obj["text"] = nil
		}
		obj["variables"] = []any{"name"}
		obj["created_at"] = now
		obj["updated_at"] = now
		return obj, cloneMap(obj)
	case "suppressions":
		if _, ok := obj["type"]; !ok {
			obj["type"] = "manual"
		}
		for _, k := range []string{"address", "domain", "notes"} {
			if _, ok := obj[k]; !ok {
				obj[k] = nil
			}
		}
		obj["created_at"] = now
		return obj, cloneMap(obj)
	}
	return obj, cloneMap(obj)
}

func collPrefix(coll string) string {
	switch coll {
	case "domains":
		return "dom"
	case "providers":
		return "pv"
	case "api-keys":
		return "ak"
	case "webhook-endpoints":
		return "we"
	case "inbound-routes":
		return "inr"
	case "templates":
		return "tp"
	case "suppressions":
		return "sup"
	}
	return "obj"
}

func isProviderCredential(k string) bool {
	switch k {
	case "access_key_id", "secret_access_key", "server_token", "webhook_username", "webhook_password",
		"api_key", "api_token", "account_id", "public_key", "signing_key", "project_id", "domain",
		"username", "password", "message_stream":
		return true
	}
	return false
}

func errorEnvelope(code, message string) map[string]any {
	return map[string]any{"error": map[string]any{"code": code, "message": message}}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch tv := v.(type) {
		case map[string]any:
			out[k] = cloneMap(tv)
		case []any:
			cp := make([]any, len(tv))
			copy(cp, tv)
			out[k] = cp
		default:
			out[k] = v
		}
	}
	return out
}
