package webhook

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ValidPayloadFormat reports whether f is a supported webhook payload format.
func ValidPayloadFormat(f string) bool {
	switch f {
	case "", "herald", "slack", "discord", "teams", "pagerduty":
		return true
	}
	return false
}

// ReservedCustomHeader reports headers that tenant custom_headers may never override.
func ReservedCustomHeader(name string) bool {
	k := strings.ToLower(strings.TrimSpace(name))
	if k == "" {
		return true
	}
	if strings.HasPrefix(k, "webhook-signature") {
		return true
	}
	switch k {
	case "host", "content-length", "content-type", "transfer-encoding", "connection",
		"webhook-id", "webhook-timestamp", "keep-alive", "proxy-authorization", "te", "trailer", "upgrade":
		return true
	}
	return false
}

// HeaderNames returns sorted custom header names without exposing values.
func HeaderNames(m map[string]string) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// FormatPayload renders a Herald webhook event body in the endpoint's chosen
// connector format. Unknown formats or unparseable JSON fall back verbatim.
func FormatPayload(format, eventID, eventType, rawJSON string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "herald":
		return rawJSON
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &env); err != nil {
		return rawJSON
	}
	summary := fmt.Sprintf("Herald event: %s (%s)", eventType, eventID)
	dataStr := ""
	if data, ok := env["data"]; ok {
		if b, err := json.Marshal(data); err == nil {
			dataStr = string(b)
			if len(dataStr) > 1200 {
				dataStr = dataStr[:1200] + "..."
			}
		}
	}
	var out map[string]any
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "slack":
		out = map[string]any{
			"text": summary,
			"blocks": []map[string]any{
				{
					"type": "section",
					"text": map[string]any{"type": "mrkdwn", "text": fmt.Sprintf("*%s*\n`%s`", eventType, eventID)},
				},
			},
		}
		if dataStr != "" {
			blocks := out["blocks"].([]map[string]any)
			blocks = append(blocks, map[string]any{
				"type": "section",
				"text": map[string]any{"type": "mrkdwn", "text": "```" + dataStr + "```"},
			})
			out["blocks"] = blocks
		}
	case "discord":
		embed := map[string]any{
			"title": eventType,
			"footer": map[string]any{
				"text": eventID,
			},
		}
		if dataStr != "" {
			embed["description"] = "```json\n" + dataStr + "\n```"
		}
		out = map[string]any{
			"content": summary,
			"embeds":  []map[string]any{embed},
		}
	case "teams":
		out = map[string]any{
			"@type":      "MessageCard",
			"@context":   "http://schema.org/extensions",
			"summary":    summary,
			"themeColor": "111111",
			"title":      eventType,
			"text":       fmt.Sprintf("Event `%s`", eventID),
		}
		if dataStr != "" {
			out["sections"] = []map[string]any{
				{"text": "```\n" + dataStr + "\n```"},
			}
		}
	case "pagerduty":
		severity := "info"
		if strings.Contains(eventType, "failed") || strings.Contains(eventType, "bounced") || strings.Contains(eventType, "complained") || strings.Contains(eventType, "disabled") {
			severity = "error"
		} else if strings.Contains(eventType, "degraded") || strings.Contains(eventType, "delayed") {
			severity = "warning"
		}
		out = map[string]any{
			"event_action": "trigger",
			"dedup_key":    eventID,
			"payload": map[string]any{
				"summary":        summary,
				"source":         "herald",
				"severity":       severity,
				"custom_details": env["data"],
			},
		}
	default:
		return rawJSON
	}
	b, err := json.Marshal(out)
	if err != nil {
		return rawJSON
	}
	return string(b)
}
