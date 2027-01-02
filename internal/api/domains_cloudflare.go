package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/store"
)

type cloudflareDNSSyncRequest struct {
	APIToken string `json:"api_token"`
	ZoneID   string `json:"zone_id"`
}

func (h *handlers) cfBase() string {
	if strings.TrimSpace(h.cloudflareAPIBase) != "" {
		return strings.TrimRight(strings.TrimSpace(h.cloudflareAPIBase), "/")
	}
	return "https://api.cloudflare.com/client/v4"
}

func (h *handlers) cfClient() *http.Client {
	if h.webhookGuard != nil {
		return h.webhookGuard.HTTPClient(15 * time.Second)
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func cfDoJSON(ctx context.Context, hc *http.Client, method, endpoint, token string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	var env struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("cloudflare returned non-JSON (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !env.Success {
		if len(env.Errors) > 0 && env.Errors[0].Message != "" {
			return fmt.Errorf("cloudflare error: %s", env.Errors[0].Message)
		}
		return fmt.Errorf("cloudflare HTTP %d", resp.StatusCode)
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// parseMXValue splits "10 mail.example.com" into priority and target host.
func parseMXValue(val string) (int, string) {
	parts := strings.Fields(val)
	if len(parts) == 2 {
		if prio, err := strconv.Atoi(parts[0]); err == nil {
			return prio, strings.TrimSuffix(parts[1], ".")
		}
	}
	return 10, strings.TrimSuffix(strings.TrimSpace(val), ".")
}

// syncDomainCloudflareDNS pushes Herald's required DNS records to Cloudflare
// using a one-shot API token that is never logged or stored.
func (h *handlers) syncDomainCloudflareDNS(c *gin.Context) {
	var req cloudflareDNSSyncRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	token := strings.TrimSpace(req.APIToken)
	if token == "" || len(token) > 512 {
		fail(c, http.StatusBadRequest, "invalid_request", "Provide a one-shot Cloudflare api_token with DNS Edit permission.")
		return
	}
	d, err := h.store.GetDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the domain.")
		return
	}
	ctx := c.Request.Context()
	base := h.cfBase()
	hc := h.cfClient()

	zoneID := strings.TrimSpace(req.ZoneID)
	if zoneID == "" {
		// Walk parent labels until Cloudflare returns a matching zone (e.g. mail.acme.test -> acme.test).
		labels := strings.Split(strings.TrimSuffix(strings.ToLower(d.Name), "."), ".")
		for i := 0; i <= len(labels)-2; i++ {
			cand := strings.Join(labels[i:], ".")
			var zones []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			if err := cfDoJSON(ctx, hc, http.MethodGet, base+"/zones?name="+url.QueryEscape(cand), token, nil, &zones); err != nil {
				fail(c, http.StatusBadGateway, "cloudflare_error", err.Error())
				return
			}
			if len(zones) > 0 {
				zoneID = zones[0].ID
				break
			}
		}
		if zoneID == "" {
			fail(c, http.StatusNotFound, "cloudflare_zone_not_found", "No Cloudflare zone matched "+d.Name+". Pass zone_id explicitly or verify token permissions.")
			return
		}
	}

	records := dnscheck.RecordsWithOptions(d, dnscheck.Options{InstanceProvider: h.outboundProvider, MXHost: h.mxHost()})
	created := 0
	updated := 0
	synced := make([]gin.H, 0, len(records))
	for _, rec := range records {
		if !rec.Required {
			continue
		}
		host := strings.TrimSuffix(rec.Host, ".")
		var existing []struct {
			ID      string `json:"id"`
			Content string `json:"content"`
		}
		q := url.Values{"type": {rec.Type}, "name": {host}}
		if err := cfDoJSON(ctx, hc, http.MethodGet, base+"/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), token, nil, &existing); err != nil {
			fail(c, http.StatusBadGateway, "cloudflare_error", err.Error())
			return
		}
		payload := map[string]any{
			"type":    rec.Type,
			"name":    host,
			"content": rec.Value,
			"ttl":     1,
			"proxied": false,
		}
		if rec.Type == "MX" {
			prio, target := parseMXValue(rec.Value)
			payload["priority"] = prio
			payload["content"] = target
		}
		action := "created"
		if len(existing) > 0 {
			action = "updated"
			if err := cfDoJSON(ctx, hc, http.MethodPatch, base+"/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(existing[0].ID), token, payload, nil); err != nil {
				fail(c, http.StatusBadGateway, "cloudflare_error", err.Error())
				return
			}
			updated++
		} else {
			if err := cfDoJSON(ctx, hc, http.MethodPost, base+"/zones/"+url.PathEscape(zoneID)+"/dns_records", token, payload, nil); err != nil {
				fail(c, http.StatusBadGateway, "cloudflare_error", err.Error())
				return
			}
			created++
		}
		synced = append(synced, gin.H{"purpose": rec.Purpose, "type": rec.Type, "host": host, "action": action})
	}
	c.JSON(http.StatusOK, gin.H{
		"zone_id": zoneID,
		"created": created,
		"updated": updated,
		"records": synced,
	})
}
