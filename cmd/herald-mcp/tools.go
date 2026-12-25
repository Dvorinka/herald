package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// Tool definitions. Every argument mirrors a parameter or field in
// api/openapi.yaml (verified against main); nothing is invented. Schemas
// advertise exactly the arguments each handler forwards.

type toolDef struct {
	name        string
	description string
	schema      map[string]any
	readOnly    bool
	call        func(s *server, ctx context.Context, args json.RawMessage) (any, *rpcError)
}

var toolRegistry []toolDef

func toolByName(name string) (toolDef, bool) {
	for _, t := range toolRegistry {
		if t.name == name {
			return t, true
		}
	}
	return toolDef{}, false
}

// toolList renders the registry for tools/list. annotations.readOnlyHint is
// advisory: the real enforcement is the API key's scopes server-side.
func toolList() []any {
	out := make([]any, 0, len(toolRegistry))
	for _, t := range toolRegistry {
		out = append(out, map[string]any{
			"name":        t.name,
			"description": t.description,
			"inputSchema": t.schema,
			"annotations": map[string]any{"readOnlyHint": t.readOnly},
		})
	}
	return out
}

func init() {
	statusEnum := []string{"scheduled", "queued", "sending", "sent", "delayed", "delivered", "bounced", "complained", "failed", "suppressed", "canceled", "test", "in_flight"}
	inboundStatusEnum := []string{"received", "parsed", "duplicate", "routed", "failed", "dropped"}
	suppressionTypeEnum := []string{"bounce", "complaint", "manual", "sms"}

	toolRegistry = []toolDef{
		{
			name:        "list_emails",
			description: "List sent and scheduled emails, newest first (GET /v1/emails). Filters combine with AND.",
			schema: objectSchema(map[string]any{
				"status": enumProp(statusEnum, "Exact email status, or in_flight for scheduled + queued + sending."),
				"q":      stringProp("Substring match on recipient, sender, subject, tag value, id or provider message id."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_emails", err)
				}
				if err := checkLimit("list_emails", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/emails", q, nil, nil), nil
			},
		},
		{
			name:        "get_email",
			description: "Get one email with its content and headers (GET /v1/emails/{id}).",
			schema: objectSchema(map[string]any{
				"id": stringProp("The email id (em_...)."),
			}, []string{"id"}),
			readOnly: true,
			call:     idOnly("get_email", http.MethodGet, "/v1/emails/", ""),
		},
		{
			name:        "list_inbound",
			description: "List received messages with parsed metadata, newest first (GET /v1/inbound).",
			schema: objectSchema(map[string]any{
				"status": enumProp(inboundStatusEnum, "Exact inbound status."),
				"q":      stringProp("Substring match on sender, any To or Cc address, envelope recipient, subject, id or Message-ID."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
				"wait":   map[string]any{"type": "integer", "minimum": 0, "maximum": 30, "description": "Long-poll hold in seconds (0-30) while no message matches the filters."},
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_inbound", err)
				}
				if err := checkLimit("list_inbound", a.Limit); err != nil {
					return nil, err
				}
				if a.Wait != nil && (*a.Wait < 0 || *a.Wait > 30) {
					return nil, invalidParams("list_inbound wait must be between 0 and 30")
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				if a.Wait != nil {
					q.Set("wait", fmt.Sprint(*a.Wait))
				}
				return s.callAPI(ctx, http.MethodGet, "/v1/inbound", q, nil, nil), nil
			},
		},
		{
			name:        "get_inbound",
			description: "Get one received message, parsed, with its MIME tree and headers (GET /v1/inbound/{id}).",
			schema: objectSchema(map[string]any{
				"id": stringProp("The inbound message id (in_...)."),
			}, []string{"id"}),
			readOnly: true,
			call:     idOnly("get_inbound", http.MethodGet, "/v1/inbound/", ""),
		},
		{
			name:        "list_inbound_addresses",
			description: "List registered inbound addresses with expiry status (GET /v1/inbound-addresses).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/inbound-addresses"),
		},
		{
			name:        "get_inbound_address",
			description: "Get one registered inbound address (GET /v1/inbound-addresses/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("The inbound address id (in_a_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_inbound_address", http.MethodGet, "/v1/inbound-addresses/", ""),
		},
		{
			name:        "create_inbound_address",
			description: "Register an inbound address or generate an expiring agent inbox on a receiving domain (POST /v1/inbound-addresses).",
			schema: objectSchema(map[string]any{
				"address":    stringProp("Full email address, plus-addressing base, or wildcard (*@domain). Mutually exclusive with domain."),
				"domain":     stringProp("Receiving domain for a generated expiring agent inbox address (agent-...@domain). Mutually exclusive with address."),
				"expires_in": map[string]any{"type": "integer", "minimum": 1, "maximum": 2592000, "description": "Expiry in seconds from now (1-2592000). Mutually exclusive with expires_at."},
				"expires_at": stringProp("Future RFC3339 expiry timestamp. Mutually exclusive with expires_in."),
			}, nil),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a createInboundAddressArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("create_inbound_address: %v", err)
				}
				if strings.TrimSpace(a.Address) == "" && strings.TrimSpace(a.Domain) == "" {
					return nil, invalidParams("create_inbound_address needs address or domain")
				}
				if a.ExpiresIn != nil && (*a.ExpiresIn < 1 || *a.ExpiresIn > 2592000) {
					return nil, invalidParams("create_inbound_address expires_in must be between 1 and 2592000")
				}
				body := map[string]any{}
				if a.Address != "" {
					body["address"] = a.Address
				}
				if a.Domain != "" {
					body["domain"] = a.Domain
				}
				if a.ExpiresIn != nil {
					body["expires_in"] = *a.ExpiresIn
				}
				if a.ExpiresAt != "" {
					body["expires_at"] = a.ExpiresAt
				}
				rawBody, err := json.Marshal(body)
				if err != nil {
					return nil, invalidParams("create_inbound_address: %v", err)
				}
				return s.callAPI(ctx, http.MethodPost, "/v1/inbound-addresses", nil, rawBody, nil), nil
			},
		},
		{
			name:        "delete_inbound_address",
			description: "Delete a registered inbound address (DELETE /v1/inbound-addresses/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("The inbound address id (in_a_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("delete_inbound_address", http.MethodDelete, "/v1/inbound-addresses/", ""),
		},
		{
			name:        "list_events",
			description: "List events, optionally for one subject (GET /v1/events).",
			schema: objectSchema(map[string]any{
				"type":       stringProp("Only events of this type; a prefix.* value matches every type under the prefix (e.g. email.*)."),
				"subject_id": stringProp("Only events for this subject id (an email, inbound message or delivery)."),
				"limit":      limitProp(),
				"cursor":     cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a eventsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_events", err)
				}
				if err := checkLimit("list_events", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "type", a.Type)
				setStr(q, "subject_id", a.SubjectID)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/events", q, nil, nil), nil
			},
		},
		{
			name:        "list_domains",
			description: "List domains with their verification state (GET /v1/domains).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				return s.callAPI(ctx, http.MethodGet, "/v1/domains", nil, nil, nil), nil
			},
		},
		{
			name:        "list_suppressions",
			description: "List suppression entries, newest first (GET /v1/suppressions).",
			schema: objectSchema(map[string]any{
				"type":   enumProp(suppressionTypeEnum, "Exact suppression type."),
				"q":      stringProp("Substring match on the suppressed address, domain or reason."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a suppressionsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_suppressions", err)
				}
				if err := checkLimit("list_suppressions", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "type", a.Type)
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/suppressions", q, nil, nil), nil
			},
		},
		{
			name:        "send_email",
			description: "Queue an email (POST /v1/emails). Without template_id, at least one of html or text and a subject are required; with template_id the template provides bodies (and subject unless overridden). A fresh Idempotency-Key is generated per call unless idempotency_key is given.",
			schema: objectSchema(map[string]any{
				"from":             stringProp("Sender mailbox, e.g. \"Acme Billing <billing@mail.acme.test>\" or a bare address."),
				"to":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 50, "description": "Recipient mailboxes, 1 to 50."},
				"subject":          map[string]any{"type": "string", "maxLength": 998, "description": "Subject line. Required unless template_id is set."},
				"html":             stringProp("HTML body. Required (with text as alternative) unless template_id is set; must be omitted with template_id."),
				"text":             stringProp("Plain-text body. Required (with html as alternative) unless template_id is set; must be omitted with template_id."),
				"cc":               stringArrayProp("Cc mailboxes (max 50)."),
				"bcc":              stringArrayProp("Bcc mailboxes (max 50)."),
				"reply_to":         stringProp("Reply-To mailbox."),
				"template_id":      stringProp("Template id (tmpl_... style id from GET /v1/templates) to render instead of html/text."),
				"template_version": map[string]any{"type": "integer", "minimum": 1, "description": "Template version to pin. Omit for the current version."},
				"variables":        map[string]any{"type": "object", "description": "Template variables. Only valid with template_id."},
				"scheduled_at":     stringProp("RFC3339 time to send at; future values schedule the email."),
				"tags":             map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Tag key/value pairs."},
				"headers":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Custom headers (herald-controlled fields are rejected server-side)."},
				"topic_id":         stringProp("Subscription topic id for unsubscribe filtering."),
				"idempotency_key":  stringProp("Idempotency-Key to send. Omit to generate a fresh one per call."),
			}, []string{"from", "to"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a sendArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "send_email", err)
				}
				if strings.TrimSpace(a.From) == "" {
					return nil, invalidParams("send_email needs a non-empty from")
				}
				if len(a.To) == 0 {
					return nil, invalidParams("send_email needs at least one recipient in to")
				}
				for _, to := range a.To {
					if strings.TrimSpace(to) == "" {
						return nil, invalidParams("send_email to contains an empty recipient")
					}
				}
				if a.TemplateID == "" {
					if a.Subject == "" {
						return nil, invalidParams("send_email needs a subject (or a template_id whose subject is used)")
					}
					if a.HTML == "" && a.Text == "" {
						return nil, invalidParams("send_email needs at least one of html or text (or a template_id)")
					}
					if len(a.Variables) > 0 {
						return nil, invalidParams("send_email variables require template_id")
					}
				} else if a.HTML != "" || a.Text != "" {
					return nil, invalidParams("send_email html/text must be omitted when template_id is set")
				}
				payload := map[string]any{"from": a.From, "to": a.To}
				if a.Subject != "" {
					payload["subject"] = a.Subject
				}
				if a.HTML != "" {
					payload["html"] = a.HTML
				}
				if a.Text != "" {
					payload["text"] = a.Text
				}
				if len(a.CC) > 0 {
					payload["cc"] = a.CC
				}
				if len(a.BCC) > 0 {
					payload["bcc"] = a.BCC
				}
				if a.ReplyTo != "" {
					payload["reply_to"] = a.ReplyTo
				}
				if a.TemplateID != "" {
					payload["template_id"] = a.TemplateID
				}
				if a.TemplateVersion != nil {
					payload["template_version"] = *a.TemplateVersion
				}
				if len(a.Variables) > 0 {
					payload["variables"] = a.Variables
				}
				if a.ScheduledAt != "" {
					payload["scheduled_at"] = a.ScheduledAt
				}
				if len(a.Tags) > 0 {
					payload["tags"] = a.Tags
				}
				if len(a.Headers) > 0 {
					payload["headers"] = a.Headers
				}
				if a.TopicID != "" {
					payload["topic_id"] = a.TopicID
				}
				body, _ := json.Marshal(payload)
				key := a.IdempotencyKey
				if key == "" {
					key = newIdempotencyKey()
				}
				extra := map[string]string{"Idempotency-Key": key}
				return s.callAPI(ctx, http.MethodPost, "/v1/emails", nil, body, extra), nil
			},
		},
		{
			name:        "cancel_email",
			description: "Cancel a scheduled email before it sends (POST /v1/emails/{id}/cancel).",
			schema:      objectSchema(map[string]any{"id": stringProp("The email id (em_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("cancel_email", http.MethodPost, "/v1/emails/", "/cancel"),
		},
		{
			name:        "resend_email",
			description: "Re-queue a copy of an email (POST /v1/emails/{id}/resend).",
			schema:      objectSchema(map[string]any{"id": stringProp("The email id (em_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("resend_email", http.MethodPost, "/v1/emails/", "/resend"),
		},
		{
			name:        "get_inbound_raw",
			description: "Get the raw RFC 822 message exactly as stored (GET /v1/inbound/{id}/raw). UTF-8 bodies return as text; binary bodies return base64 in raw_base64.",
			schema:      objectSchema(map[string]any{"id": stringProp("The inbound message id (in_...).")}, []string{"id"}),
			readOnly:    true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a idArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_inbound_raw", err)
				}
				if strings.TrimSpace(a.ID) == "" {
					return nil, invalidParams("get_inbound_raw needs a non-empty id")
				}
				return s.callAPIRaw(ctx, "/v1/inbound/"+url.PathEscape(a.ID)+"/raw"), nil
			},
		},
		{
			name:        "reprocess_inbound",
			description: "Replay processing for a stored inbound message from its raw body (POST /v1/inbound/{id}/reprocess).",
			schema:      objectSchema(map[string]any{"id": stringProp("The inbound message id (in_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("reprocess_inbound", http.MethodPost, "/v1/inbound/", "/reprocess"),
		},
		{
			name:        "list_inbound_routes",
			description: "List inbound routing rules in order (GET /v1/inbound-routes).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/inbound-routes"),
		},
		{
			name:        "test_inbound_route",
			description: "Test a synthetic message against the inbound routing rules without storing it (POST /v1/inbound-routes/test).",
			schema: objectSchema(map[string]any{
				"recipients": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "Envelope recipients (RCPT TO)."},
				"to":         stringArrayProp("Parsed To header values."),
				"from":       stringProp("From header value (display name allowed)."),
				"subject":    stringProp("Subject header value."),
				"headers":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Extra headers to match against."},
			}, []string{"recipients"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a testRouteArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "test_inbound_route", err)
				}
				if len(a.Recipients) == 0 {
					return nil, invalidParams("test_inbound_route needs at least one recipient")
				}
				payload := map[string]any{"recipients": a.Recipients}
				if len(a.To) > 0 {
					payload["to"] = a.To
				}
				if a.From != "" {
					payload["from"] = a.From
				}
				if a.Subject != "" {
					payload["subject"] = a.Subject
				}
				if len(a.Headers) > 0 {
					payload["headers"] = a.Headers
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/inbound-routes/test", nil, body, nil), nil
			},
		},
		{
			name:        "create_domain",
			description: "Register a sending/receiving domain (POST /v1/domains).",
			schema: objectSchema(map[string]any{
				"name":           stringProp("Domain name, e.g. mail.acme.test."),
				"provider":       stringProp("Provider type (ses, smtp, direct, ...); must match the instance/provider row."),
				"provider_id":    stringProp("Provider row id from GET /v1/providers."),
				"provider_chain": stringArrayProp("Ordered failover chain of provider row ids (max 5)."),
				"region":         stringProp("Region hint, e.g. eu-west-1."),
			}, []string{"name"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a createDomainArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "create_domain", err)
				}
				if strings.TrimSpace(a.Name) == "" {
					return nil, invalidParams("create_domain needs a non-empty name")
				}
				payload := map[string]any{"name": a.Name}
				if a.Provider != "" {
					payload["provider"] = a.Provider
				}
				if a.ProviderID != "" {
					payload["provider_id"] = a.ProviderID
				}
				if len(a.ProviderChain) > 0 {
					payload["provider_chain"] = a.ProviderChain
				}
				if a.Region != "" {
					payload["region"] = a.Region
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/domains", nil, body, nil), nil
			},
		},
		{
			name:        "get_domain_records",
			description: "Get the DNS records a domain requires (GET /v1/domains/{id}/records).",
			schema:      objectSchema(map[string]any{"id": stringProp("The domain id (dom_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_domain_records", http.MethodGet, "/v1/domains/", "/records"),
		},
		{
			name:        "verify_domain",
			description: "Run a live DNS check and update the domain's verification state (POST /v1/domains/{id}/verify).",
			schema:      objectSchema(map[string]any{"id": stringProp("The domain id (dom_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("verify_domain", http.MethodPost, "/v1/domains/", "/verify"),
		},
		{
			name:        "get_domain_health_history",
			description: "List recent daily domain health checks: DNS drift and blocklist state (GET /v1/domains/{id}/health-history).",
			schema: objectSchema(map[string]any{
				"id":     stringProp("The domain id (dom_...)."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, []string{"id"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a idPagingArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_domain_health_history", err)
				}
				if strings.TrimSpace(a.ID) == "" {
					return nil, invalidParams("get_domain_health_history needs a non-empty id")
				}
				if err := checkLimit("get_domain_health_history", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/domains/"+url.PathEscape(a.ID)+"/health-history", q, nil, nil), nil
			},
		},
		{
			name:        "add_suppression",
			description: "Add a suppression entry (POST /v1/suppressions). Needs a reason and an address or a domain.",
			schema: objectSchema(map[string]any{
				"type":    enumProp(suppressionTypeEnum, "Suppression type. Omit for manual."),
				"address": stringProp("Email address to suppress (normalized server-side)."),
				"domain":  stringProp("Exact recipient domain to suppress instead of an address."),
				"reason":  stringProp("Why this entry exists (required)."),
				"notes":   stringProp("Free-form notes."),
			}, []string{"reason"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a suppressionCreateArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "add_suppression", err)
				}
				if strings.TrimSpace(a.Reason) == "" {
					return nil, invalidParams("add_suppression needs a non-empty reason")
				}
				if a.Address == "" && a.Domain == "" {
					return nil, invalidParams("add_suppression needs an address or a domain")
				}
				payload := map[string]any{"reason": a.Reason}
				if a.Type != "" {
					payload["type"] = a.Type
				}
				if a.Address != "" {
					payload["address"] = a.Address
				}
				if a.Domain != "" {
					payload["domain"] = a.Domain
				}
				if a.Notes != "" {
					payload["notes"] = a.Notes
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/suppressions", nil, body, nil), nil
			},
		},
		{
			name:        "remove_suppression",
			description: "Delete a suppression entry by id (DELETE /v1/suppressions/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("The suppression id.")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("remove_suppression", http.MethodDelete, "/v1/suppressions/", ""),
		},
		{
			name:        "list_webhooks",
			description: "List webhook endpoints (GET /v1/webhook-endpoints).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/webhook-endpoints"),
		},
		{
			name:        "list_webhook_deliveries",
			description: "List deliveries for one webhook endpoint, newest first (GET /v1/webhook-endpoints/{id}/deliveries).",
			schema: objectSchema(map[string]any{
				"id":     stringProp("The webhook endpoint id (we_...)."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, []string{"id"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a idPagingArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_webhook_deliveries", err)
				}
				if strings.TrimSpace(a.ID) == "" {
					return nil, invalidParams("list_webhook_deliveries needs a non-empty id")
				}
				if err := checkLimit("list_webhook_deliveries", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/webhook-endpoints/"+url.PathEscape(a.ID)+"/deliveries", q, nil, nil), nil
			},
		},
		{
			name:        "replay_webhook_delivery",
			description: "Re-queue one webhook delivery (POST /v1/webhook-deliveries/{id}/replay).",
			schema:      objectSchema(map[string]any{"id": stringProp("The delivery id (wd_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("replay_webhook_delivery", http.MethodPost, "/v1/webhook-deliveries/", "/replay"),
		},
		{
			name:        "list_templates",
			description: "List templates (GET /v1/templates).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/templates"),
		},
		{
			name:        "preview_template",
			description: "Render a template with variables without sending (POST /v1/templates/{id}/preview).",
			schema: objectSchema(map[string]any{
				"id":        stringProp("The template id."),
				"variables": map[string]any{"type": "object", "description": "Variables to render with."},
				"version":   map[string]any{"type": "integer", "minimum": 1, "description": "Version to render. Omit for current."},
			}, []string{"id"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a previewArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "preview_template", err)
				}
				if strings.TrimSpace(a.ID) == "" {
					return nil, invalidParams("preview_template needs a non-empty id")
				}
				payload := map[string]any{}
				if len(a.Variables) > 0 {
					payload["variables"] = a.Variables
				}
				if a.Version != nil {
					payload["version"] = *a.Version
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/templates/"+url.PathEscape(a.ID)+"/preview", nil, body, nil), nil
			},
		},
		{
			name:        "list_contacts",
			description: "List audience contacts, newest first (GET /v1/contacts).",
			schema: objectSchema(map[string]any{
				"q":      stringProp("Substring match on the contact email address."),
				"limit":  limitProp(),
				"cursor": cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a listArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_contacts", err)
				}
				if err := checkLimit("list_contacts", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "q", a.Q)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/contacts", q, nil, nil), nil
			},
		},
		{
			name:        "list_broadcasts",
			description: "List broadcasts (GET /v1/broadcasts).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/broadcasts"),
		},
		{
			name:        "get_instance_posture",
			description: "Inspect self-hosted sovereignty posture and external service dependencies without exposing secrets (GET /v1/instance/posture).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/instance/posture"),
		},
		{
			name:        "get_stats",
			description: "Delivery/receive totals, buckets and thresholds for a range (GET /v1/stats).",
			schema: objectSchema(map[string]any{
				"range":    enumProp([]string{"24h", "7d", "30d"}, "Time range (default 24h)."),
				"domain":   stringProp("Exact sender domain filter."),
				"tag":      stringProp("Exact tag pair as key=value."),
				"group_by": enumProp([]string{"domain", "tag", "provider", "template", "topic"}, "Per-key grouping for the totals."),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a statsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_stats", err)
				}
				q := url.Values{}
				setStr(q, "range", a.Range)
				setStr(q, "domain", a.Domain)
				setStr(q, "tag", a.Tag)
				setStr(q, "group_by", a.GroupBy)
				return s.callAPI(ctx, http.MethodGet, "/v1/stats", q, nil, nil), nil
			},
		},
		{
			name:        "get_audit_log",
			description: "List the events-backed audit log, newest first (GET /v1/audit-log). Requires the admin scope server-side.",
			schema: objectSchema(map[string]any{
				"type":       stringProp("Only audit entries of this event type."),
				"actor_type": stringProp("Only entries by this actor type (api_key, user, system)."),
				"actor_id":   stringProp("Only entries by this actor id."),
				"from":       stringProp("Only entries at or after this RFC3339 time."),
				"to":         stringProp("Only entries at or before this RFC3339 time."),
				"limit":      limitProp(),
				"cursor":     cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a auditArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_audit_log", err)
				}
				if err := checkLimit("get_audit_log", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "type", a.Type)
				setStr(q, "actor_type", a.ActorType)
				setStr(q, "actor_id", a.ActorID)
				setStr(q, "from", a.From)
				setStr(q, "to", a.To)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/audit-log", q, nil, nil), nil
			},
		},
		{
			name:        "search",
			description: "Search emails, inbound, suppressions and domains in one query (GET /v1/search).",
			schema: objectSchema(map[string]any{
				"q": stringProp("Search text (required, non-blank)."),
			}, []string{"q"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a searchArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "search", err)
				}
				if strings.TrimSpace(a.Q) == "" {
					return nil, invalidParams("search needs a non-empty q")
				}
				q := url.Values{}
				q.Set("q", a.Q)
				return s.callAPI(ctx, http.MethodGet, "/v1/search", q, nil, nil), nil
			},
		},
		{
			name:        "list_sms",
			description: "List outbound SMS messages, newest first (GET /v1/sms/messages).",
			schema: objectSchema(map[string]any{
				"status":    stringProp("Exact SMS status."),
				"sender_id": stringProp("Only messages via this sender."),
				"to":        stringProp("Only messages to this number."),
				"limit":     limitProp(),
				"cursor":    cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a smsListArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_sms", err)
				}
				if err := checkLimit("list_sms", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "sender_id", a.SenderID)
				setStr(q, "to", a.To)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/sms/messages", q, nil, nil), nil
			},
		},
		{
			name:        "send_sms",
			description: "Queue an SMS (POST /v1/sms/messages). Needs body plus a recipient (to, or in_reply_to naming an inbound SMS).",
			schema: objectSchema(map[string]any{
				"to":               stringProp("Recipient number (E.164). Required unless in_reply_to is set."),
				"body":             stringProp("Message text (1-1600 chars)."),
				"sender_id":        stringProp("Explicit sender; defaults to the oldest enabled sender."),
				"in_reply_to":      stringProp("Inbound SMS id (smsin_...) this send replies to."),
				"media_urls":       stringArrayProp("MMS attachment http(s) URLs (max 10)."),
				"metadata":         map[string]any{"type": "object", "description": "Free-form metadata stored with the message."},
				"idempotency_key":  stringProp("Idempotency-Key header value. Omit to send none."),
				"scheduled_at":     stringProp("Future RFC 3339 time to schedule the send."),
				"template_id":      stringProp("SMS template id; send instead of body."),
				"template_version": map[string]any{"type": "integer", "minimum": 1, "description": "Optional pinned template version."},
				"variables":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Template variable values."},
			}, nil),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a sendSMSArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "send_sms", err)
				}
				if strings.TrimSpace(a.Body) == "" && a.TemplateID == "" {
					return nil, invalidParams("send_sms needs a non-empty body or template_id")
				}
				if a.To == "" && a.InReplyTo == "" {
					return nil, invalidParams("send_sms needs to (or in_reply_to)")
				}
				payload := map[string]any{}
				if a.Body != "" {
					payload["body"] = a.Body
				}
				if a.TemplateID != "" {
					payload["template_id"] = a.TemplateID
				}
				if a.TemplateVersion != nil {
					payload["template_version"] = *a.TemplateVersion
				}
				if len(a.Variables) > 0 {
					payload["variables"] = a.Variables
				}
				if a.ScheduledAt != "" {
					payload["scheduled_at"] = a.ScheduledAt
				}
				if a.To != "" {
					payload["to"] = a.To
				}
				if a.SenderID != "" {
					payload["sender_id"] = a.SenderID
				}
				if a.InReplyTo != "" {
					payload["in_reply_to"] = a.InReplyTo
				}
				if len(a.MediaURLs) > 0 {
					payload["media_urls"] = a.MediaURLs
				}
				if len(a.Metadata) > 0 {
					payload["metadata"] = a.Metadata
				}
				body, _ := json.Marshal(payload)
				var extra map[string]string
				if a.IdempotencyKey != "" {
					extra = map[string]string{"Idempotency-Key": a.IdempotencyKey}
				}
				return s.callAPI(ctx, http.MethodPost, "/v1/sms/messages", nil, body, extra), nil
			},
		},
		{
			name:        "list_sms_inbound",
			description: "List inbound SMS messages (GET /v1/sms/inbound). Supports optional long-poll wait (0..30s).",
			schema: objectSchema(map[string]any{
				"sender_id":   stringProp("Only messages on this sender."),
				"from_number": stringProp("Only messages from this number."),
				"action":      stringProp("Only messages with this routed action."),
				"wait":        map[string]any{"type": "integer", "minimum": 0, "maximum": 30, "description": "Optional long-poll hold in seconds (0..30) when empty."},
				"limit":       limitProp(),
				"cursor":      cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a smsInboundArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_sms_inbound", err)
				}
				if err := checkLimit("list_sms_inbound", a.Limit); err != nil {
					return nil, err
				}
				if a.Wait != nil && (*a.Wait < 0 || *a.Wait > 30) {
					return nil, invalidParams("list_sms_inbound wait must be between 0 and 30")
				}
				q := url.Values{}
				setStr(q, "sender_id", a.SenderID)
				setStr(q, "from_number", a.FromNumber)
				setStr(q, "action", a.Action)
				if a.Wait != nil {
					q.Set("wait", fmt.Sprint(*a.Wait))
				}
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/sms/inbound", q, nil, nil), nil
			},
		},
		{
			name:        "get_sms",
			description: "Get one outbound SMS message (GET /v1/sms/messages/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS message id (sms_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_sms", http.MethodGet, "/v1/sms/messages/", ""),
		},
		{
			name:        "cancel_sms",
			description: "Cancel a queued SMS message (POST /v1/sms/messages/{id}/cancel).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS message id (sms_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("cancel_sms", http.MethodPost, "/v1/sms/messages/", "/cancel"),
		},
		{
			name:        "resend_sms",
			description: "Resend a finished SMS message as a new message (POST /v1/sms/messages/{id}/resend).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS message id (sms_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("resend_sms", http.MethodPost, "/v1/sms/messages/", "/resend"),
		},
		{
			name:        "list_sms_senders",
			description: "List configured SMS senders (GET /v1/sms/senders).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/sms/senders"),
		},
		{
			name:        "list_sms_conversations",
			description: "List two-way SMS conversations grouped by peer phone number (GET /v1/sms/conversations).",
			schema: objectSchema(map[string]any{
				"q":         stringProp("Substring filter on peer phone number or latest body."),
				"sender_id": stringProp("Only conversations touching this sender."),
				"limit":     limitProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a smsConversationsArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_sms_conversations", err)
				}
				if err := checkLimit("list_sms_conversations", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "q", a.Q)
				setStr(q, "sender_id", a.SenderID)
				setLimit(q, a.Limit)
				return s.callAPI(ctx, http.MethodGet, "/v1/sms/conversations", q, nil, nil), nil
			},
		},
		{
			name:        "get_sms_conversation",
			description: "Get chronological two-way SMS history for one peer phone number (GET /v1/sms/conversations/{number}).",
			schema: objectSchema(map[string]any{
				"number": stringProp("Peer phone number (E.164 or raw originator)."),
				"limit":  limitProp(),
			}, []string{"number"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a smsConversationArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "get_sms_conversation", err)
				}
				if strings.TrimSpace(a.Number) == "" {
					return nil, invalidParams("get_sms_conversation needs a non-empty number")
				}
				if err := checkLimit("get_sms_conversation", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setLimit(q, a.Limit)
				return s.callAPI(ctx, http.MethodGet, "/v1/sms/conversations/"+url.PathEscape(a.Number), q, nil, nil), nil
			},
		},
		{
			name:        "list_sms_templates",
			description: "List versioned SMS templates (GET /v1/sms/templates).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/sms/templates"),
		},
		{
			name:        "get_sms_template",
			description: "Get one SMS template (GET /v1/sms/templates/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS template id (smst_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_sms_template", http.MethodGet, "/v1/sms/templates/", ""),
		},
		{
			name:        "create_sms_template",
			description: "Create a versioned SMS template (POST /v1/sms/templates).",
			schema: objectSchema(map[string]any{
				"name": stringProp("Template name (1-120 chars)."),
				"body": stringProp("SMS body with {{variable}} placeholders (1-1600 chars)."),
			}, []string{"name", "body"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a createSMSTemplateArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "create_sms_template", err)
				}
				body, _ := json.Marshal(map[string]any{"name": a.Name, "body": a.Body})
				return s.callAPI(ctx, http.MethodPost, "/v1/sms/templates", nil, body, nil), nil
			},
		},
		{
			name:        "update_sms_template",
			description: "Update an SMS template; a changed body creates a new version (PATCH /v1/sms/templates/{id}).",
			schema: objectSchema(map[string]any{
				"id":   stringProp("SMS template id."),
				"name": stringProp("Optional new name."),
				"body": stringProp("Optional new body."),
			}, []string{"id"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a updateSMSTemplateArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "update_sms_template", err)
				}
				payload := map[string]any{}
				if a.Name != nil {
					payload["name"] = *a.Name
				}
				if a.Body != nil {
					payload["body"] = *a.Body
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPatch, "/v1/sms/templates/"+url.PathEscape(a.ID), nil, body, nil), nil
			},
		},
		{
			name:        "delete_sms_template",
			description: "Delete an SMS template (DELETE /v1/sms/templates/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS template id.")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("delete_sms_template", http.MethodDelete, "/v1/sms/templates/", ""),
		},
		{
			name:        "preview_sms_template",
			description: "Render an SMS template without sending (POST /v1/sms/templates/{id}/preview).",
			schema: objectSchema(map[string]any{
				"id":        stringProp("SMS template id."),
				"variables": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"version":   map[string]any{"type": "integer", "minimum": 1},
			}, []string{"id"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a previewSMSTemplateArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "preview_sms_template", err)
				}
				payload := map[string]any{"variables": a.Variables}
				if a.Version != nil {
					payload["version"] = *a.Version
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/sms/templates/"+url.PathEscape(a.ID)+"/preview", nil, body, nil), nil
			},
		},
		{
			name:        "send_sms_batch",
			description: "Queue up to 100 SMS messages in one call (POST /v1/sms/batch).",
			schema: objectSchema(map[string]any{
				"messages": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": map[string]any{"type": "object"}, "description": "Message objects like send_sms (to, body or template_id, variables, sender_id, media_urls, metadata, scheduled_at, idempotency_key)."},
			}, []string{"messages"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a map[string]any
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "send_sms_batch", err)
				}
				body, _ := json.Marshal(a)
				return s.callAPI(ctx, http.MethodPost, "/v1/sms/batch", nil, body, nil), nil
			},
		},
		{
			name:        "lookup_sms_number",
			description: "Validate an E.164 number and optionally look up its carrier through a twilio/telnyx sender (POST /v1/sms/lookup).",
			schema: objectSchema(map[string]any{
				"number":    stringProp("Number to validate or look up."),
				"sender_id": stringProp("Optional twilio/telnyx sender id for carrier lookup."),
			}, []string{"number"}),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a lookupSMSArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "lookup_sms_number", err)
				}
				payload := map[string]any{"number": a.Number}
				if a.SenderID != "" {
					payload["sender_id"] = a.SenderID
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/sms/lookup", nil, body, nil), nil
			},
		},
		{
			name:        "list_sms_broadcasts",
			description: "List SMS broadcasts/campaigns (GET /v1/sms/broadcasts).",
			schema:      objectSchema(map[string]any{}, nil),
			readOnly:    true,
			call:        noArgsCall(http.MethodGet, "/v1/sms/broadcasts"),
		},
		{
			name:        "get_sms_broadcast",
			description: "Get one SMS broadcast with recipient statuses (GET /v1/sms/broadcasts/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS broadcast id (smsbc_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_sms_broadcast", http.MethodGet, "/v1/sms/broadcasts/", ""),
		},
		{
			name:        "create_sms_broadcast",
			description: "Create a draft or scheduled SMS broadcast (POST /v1/sms/broadcasts).",
			schema: objectSchema(map[string]any{
				"name":             stringProp("Broadcast name."),
				"body":             stringProp("Body, or omit with template_id."),
				"template_id":      stringProp("Optional SMS template id."),
				"template_version": map[string]any{"type": "integer", "minimum": 1},
				"variables":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"sender_id":        stringProp("Optional SMS sender id."),
				"recipients":       stringArrayProp("E.164 recipients (1-1000)."),
				"scheduled_at":     stringProp("Optional future RFC 3339 time."),
			}, []string{"name", "recipients"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a createSMSBroadcastArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "create_sms_broadcast", err)
				}
				payload := map[string]any{"name": a.Name, "recipients": a.Recipients}
				if a.Body != "" {
					payload["body"] = a.Body
				}
				if a.TemplateID != "" {
					payload["template_id"] = a.TemplateID
				}
				if a.TemplateVersion != nil {
					payload["template_version"] = *a.TemplateVersion
				}
				if len(a.Variables) > 0 {
					payload["variables"] = a.Variables
				}
				if a.SenderID != "" {
					payload["sender_id"] = a.SenderID
				}
				if a.ScheduledAt != "" {
					payload["scheduled_at"] = a.ScheduledAt
				}
				body, _ := json.Marshal(payload)
				return s.callAPI(ctx, http.MethodPost, "/v1/sms/broadcasts", nil, body, nil), nil
			},
		},
		{
			name:        "send_sms_broadcast",
			description: "Queue a draft or scheduled SMS broadcast (POST /v1/sms/broadcasts/{id}/send).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS broadcast id.")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("send_sms_broadcast", http.MethodPost, "/v1/sms/broadcasts/", "/send"),
		},
		{
			name:        "cancel_sms_broadcast",
			description: "Cancel a draft or scheduled SMS broadcast (POST /v1/sms/broadcasts/{id}/cancel).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS broadcast id.")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("cancel_sms_broadcast", http.MethodPost, "/v1/sms/broadcasts/", "/cancel"),
		},
		{
			name:        "delete_sms_broadcast",
			description: "Delete an SMS draft, scheduled, or canceled broadcast (DELETE /v1/sms/broadcasts/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("SMS broadcast id.")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("delete_sms_broadcast", http.MethodDelete, "/v1/sms/broadcasts/", ""),
		},
		{
			name:        "list_push_messages",
			description: "List push messages, newest first (GET /v1/push/messages).",
			schema: objectSchema(map[string]any{
				"status":          stringProp("Exact push message status."),
				"subscription_id": stringProp("Only messages to this subscription."),
				"sender_id":       stringProp("Only messages via this sender."),
				"limit":           limitProp(),
				"cursor":          cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a pushListArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "list_push_messages", err)
				}
				if err := checkLimit("list_push_messages", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "subscription_id", a.SubscriptionID)
				setStr(q, "sender_id", a.SenderID)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/push/messages", q, nil, nil), nil
			},
		},
		{
			name:        "send_push",
			description: "Queue a web-push message (POST /v1/push/messages).",
			schema: objectSchema(map[string]any{
				"subscription_id": stringProp("Push subscription id (required)."),
				"sender_id":       stringProp("Optional; must equal the subscription's bound sender."),
				"title":           stringProp("Notification title (required, max 200)."),
				"body":            stringProp("Notification body (required, max 2000)."),
				"url":             stringProp("URL opened on click (http(s) URL or absolute path)."),
				"metadata":        map[string]any{"type": "object", "description": "Free-form metadata stored with the message."},
				"idempotency_key": stringProp("Idempotency-Key header value. Omit to send none."),
			}, []string{"subscription_id", "title", "body"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a sendPushArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("%s: %v", "send_push", err)
				}
				if a.SubscriptionID == "" || a.Title == "" || a.Body == "" {
					return nil, invalidParams("send_push needs subscription_id, title and body")
				}
				payload := map[string]any{"subscription_id": a.SubscriptionID, "title": a.Title, "body": a.Body}
				if a.SenderID != "" {
					payload["sender_id"] = a.SenderID
				}
				if a.URL != "" {
					payload["url"] = a.URL
				}
				if len(a.Metadata) > 0 {
					payload["metadata"] = a.Metadata
				}
				body, _ := json.Marshal(payload)
				var extra map[string]string
				if a.IdempotencyKey != "" {
					extra = map[string]string{"Idempotency-Key": a.IdempotencyKey}
				}
				return s.callAPI(ctx, http.MethodPost, "/v1/push/messages", nil, body, extra), nil
			},
		},
		{
			name:        "list_verifications",
			description: "List cross-channel OTP verification challenges in the caller key's mode (GET /v1/verifications).",
			schema: objectSchema(map[string]any{
				"status":  enumProp([]string{"pending", "verified", "failed", "expired", "canceled"}, "Filter by verification status."),
				"channel": enumProp([]string{"email", "sms", "voice"}, "Filter by delivery channel."),
				"to":      stringProp("Filter by exact recipient address or E.164 phone number."),
				"limit":   limitProp(),
				"cursor":  cursorProp(),
			}, nil),
			readOnly: true,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a verificationListArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("list_verifications: %v", err)
				}
				if err := checkLimit("list_verifications", a.Limit); err != nil {
					return nil, err
				}
				q := url.Values{}
				setStr(q, "status", a.Status)
				setStr(q, "channel", a.Channel)
				setStr(q, "to", a.To)
				setLimit(q, a.Limit)
				setStr(q, "cursor", a.Cursor)
				return s.callAPI(ctx, http.MethodGet, "/v1/verifications", q, nil, nil), nil
			},
		},
		{
			name:        "get_verification",
			description: "Get one OTP verification challenge without exposing its code or hash (GET /v1/verifications/{id}).",
			schema:      objectSchema(map[string]any{"id": stringProp("The verification id (ver_...).")}, []string{"id"}),
			readOnly:    true,
			call:        idOnly("get_verification", http.MethodGet, "/v1/verifications/", ""),
		},
		{
			name:        "create_verification",
			description: "Generate and send a numeric OTP verification over email, sms, or voice (POST /v1/verifications). Test-mode keys return test_code without sending SMS/voice.",
			schema: objectSchema(map[string]any{
				"channel":         enumProp([]string{"email", "sms", "voice"}, "Delivery channel."),
				"to":              stringProp("Recipient email address or E.164 phone number."),
				"from":            stringProp("Sender address (required for email)."),
				"sender_id":       stringProp("Optional SMS/voice sender id."),
				"template_id":     stringProp("Optional email template id."),
				"code_length":     map[string]any{"type": "integer", "minimum": 4, "maximum": 8, "description": "OTP length (default 6)."},
				"ttl_seconds":     map[string]any{"type": "integer", "minimum": 60, "maximum": 3600, "description": "Expiry in seconds (default 600)."},
				"max_attempts":    map[string]any{"type": "integer", "minimum": 1, "maximum": 10, "description": "Max wrong guesses before lockout (default 5)."},
				"subject":         stringProp("Optional email subject."),
				"brand_name":      stringProp("Optional brand label shown in the message."),
				"metadata":        map[string]any{"type": "object", "description": "Free-form metadata stored with the challenge."},
				"idempotency_key": stringProp("Optional Idempotency-Key header for this request (never forwarded into the internal verification dispatch)."),
			}, []string{"channel", "to"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a createVerificationArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("create_verification: %v", err)
				}
				if a.Channel == "" || a.To == "" {
					return nil, invalidParams("create_verification needs channel and to")
				}
				payload := map[string]any{"channel": a.Channel, "to": a.To}
				if a.From != "" {
					payload["from"] = a.From
				}
				if a.SenderID != "" {
					payload["sender_id"] = a.SenderID
				}
				if a.TemplateID != "" {
					payload["template_id"] = a.TemplateID
				}
				if a.CodeLength != nil {
					payload["code_length"] = *a.CodeLength
				}
				if a.TTLSeconds != nil {
					payload["ttl_seconds"] = *a.TTLSeconds
				}
				if a.MaxAttempts != nil {
					payload["max_attempts"] = *a.MaxAttempts
				}
				if a.Subject != "" {
					payload["subject"] = a.Subject
				}
				if a.BrandName != "" {
					payload["brand_name"] = a.BrandName
				}
				if len(a.Metadata) > 0 {
					payload["metadata"] = a.Metadata
				}
				body, _ := json.Marshal(payload)
				var extra map[string]string
				if a.IdempotencyKey != "" {
					extra = map[string]string{"Idempotency-Key": a.IdempotencyKey}
				}
				return s.callAPI(ctx, http.MethodPost, "/v1/verifications", nil, body, extra), nil
			},
		},
		{
			name:        "check_verification",
			description: "Check a user-submitted OTP code against a verification challenge (POST /v1/verifications/{id}/check).",
			schema: objectSchema(map[string]any{
				"id":   stringProp("The verification id (ver_...)."),
				"code": stringProp("Candidate OTP code (4-12 chars)."),
			}, []string{"id", "code"}),
			readOnly: false,
			call: func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
				var a checkVerificationArgs
				if err := decodeArguments(raw, &a); err != nil {
					return nil, invalidParams("check_verification: %v", err)
				}
				if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.Code) == "" {
					return nil, invalidParams("check_verification needs id and code")
				}
				body, _ := json.Marshal(map[string]any{"code": a.Code})
				return s.callAPI(ctx, http.MethodPost, "/v1/verifications/"+url.PathEscape(a.ID)+"/check", nil, body, nil), nil
			},
		},
		{
			name:        "cancel_verification",
			description: "Cancel a pending OTP verification challenge (POST /v1/verifications/{id}/cancel).",
			schema:      objectSchema(map[string]any{"id": stringProp("The verification id (ver_...).")}, []string{"id"}),
			readOnly:    false,
			call:        idOnly("cancel_verification", http.MethodPost, "/v1/verifications/", "/cancel"),
		},
	}
	toolRegistry = append(toolRegistry, voiceToolDefs()...)
}

// idOnly builds a handler for a tool whose only argument is an id path
// segment: method prefix+{id}suffix.
func idOnly(tool, method, prefix, suffix string) func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	return func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
		var a idArgs
		if err := decodeArguments(raw, &a); err != nil {
			return nil, invalidParams("%s: %v", tool, err)
		}
		if strings.TrimSpace(a.ID) == "" {
			return nil, invalidParams("%s needs a non-empty id", tool)
		}
		return s.callAPI(ctx, method, prefix+url.PathEscape(a.ID)+suffix, nil, nil, nil), nil
	}
}

func noArgsCall(method, path string) func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	return func(s *server, ctx context.Context, raw json.RawMessage) (any, *rpcError) {
		return s.callAPI(ctx, method, path, nil, nil, nil), nil
	}
}

// callAPIRaw handles message/rfc822 responses (GET /v1/inbound/{id}/raw):
// valid UTF-8 is returned as text, anything else as base64, so the model
// always sees a JSON-safe payload.
func (s *server) callAPIRaw(ctx context.Context, path string) any {
	status, body, err := s.client.doRaw(ctx, http.MethodGet, path, nil, nil, nil)
	if err != nil {
		return toolErrorResult(err.Error())
	}
	if status < 200 || status >= 300 {
		return toolErrorResult(apiErrorText(status, body))
	}
	if utf8.Valid(body) {
		text := string(body)
		return map[string]any{
			"content":           []any{map[string]any{"type": "text", "text": text}},
			"structuredContent": map[string]any{"encoding": "utf-8", "raw": text},
			"isError":           false,
		}
	}
	enc := base64.StdEncoding.EncodeToString(body)
	return map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": fmt.Sprintf("raw message (%d bytes, not UTF-8) base64 in structuredContent", len(body))}},
		"structuredContent": map[string]any{"encoding": "base64", "raw_base64": enc},
		"isError":           false,
	}
}

type listArgs struct {
	Status string `json:"status"`
	Q      string `json:"q"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
	Wait   *int   `json:"wait"`
}

type idArgs struct {
	ID string `json:"id"`
}

type idPagingArgs struct {
	ID     string `json:"id"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
}

type eventsArgs struct {
	Type      string `json:"type"`
	SubjectID string `json:"subject_id"`
	Limit     *int   `json:"limit"`
	Cursor    string `json:"cursor"`
}

type suppressionsArgs struct {
	Type   string `json:"type"`
	Q      string `json:"q"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
}

type sendArgs struct {
	From            string            `json:"from"`
	To              []string          `json:"to"`
	Subject         string            `json:"subject"`
	HTML            string            `json:"html"`
	Text            string            `json:"text"`
	CC              []string          `json:"cc"`
	BCC             []string          `json:"bcc"`
	ReplyTo         string            `json:"reply_to"`
	TemplateID      string            `json:"template_id"`
	TemplateVersion *int              `json:"template_version"`
	Variables       map[string]any    `json:"variables"`
	ScheduledAt     string            `json:"scheduled_at"`
	Tags            map[string]string `json:"tags"`
	Headers         map[string]string `json:"headers"`
	TopicID         string            `json:"topic_id"`
	IdempotencyKey  string            `json:"idempotency_key"`
}

type testRouteArgs struct {
	Recipients []string          `json:"recipients"`
	To         []string          `json:"to"`
	From       string            `json:"from"`
	Subject    string            `json:"subject"`
	Headers    map[string]string `json:"headers"`
}

type createInboundAddressArgs struct {
	Address   string `json:"address"`
	Domain    string `json:"domain"`
	ExpiresIn *int   `json:"expires_in"`
	ExpiresAt string `json:"expires_at"`
}

type createDomainArgs struct {
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	ProviderID    string   `json:"provider_id"`
	ProviderChain []string `json:"provider_chain"`
	Region        string   `json:"region"`
}

type suppressionCreateArgs struct {
	Type    string `json:"type"`
	Address string `json:"address"`
	Domain  string `json:"domain"`
	Reason  string `json:"reason"`
	Notes   string `json:"notes"`
}

type previewArgs struct {
	ID        string         `json:"id"`
	Variables map[string]any `json:"variables"`
	Version   *int           `json:"version"`
}

type statsArgs struct {
	Range   string `json:"range"`
	Domain  string `json:"domain"`
	Tag     string `json:"tag"`
	GroupBy string `json:"group_by"`
}

type auditArgs struct {
	Type      string `json:"type"`
	ActorType string `json:"actor_type"`
	ActorID   string `json:"actor_id"`
	From      string `json:"from"`
	To        string `json:"to"`
	Limit     *int   `json:"limit"`
	Cursor    string `json:"cursor"`
}

type searchArgs struct {
	Q string `json:"q"`
}

type smsListArgs struct {
	Status   string `json:"status"`
	SenderID string `json:"sender_id"`
	To       string `json:"to"`
	Limit    *int   `json:"limit"`
	Cursor   string `json:"cursor"`
}

type smsInboundArgs struct {
	SenderID   string `json:"sender_id"`
	FromNumber string `json:"from_number"`
	Action     string `json:"action"`
	Wait       *int   `json:"wait"`
	Limit      *int   `json:"limit"`
	Cursor     string `json:"cursor"`
}

type smsConversationsArgs struct {
	Q        string `json:"q"`
	SenderID string `json:"sender_id"`
	Limit    *int   `json:"limit"`
}

type smsConversationArgs struct {
	Number string `json:"number"`
	Limit  *int   `json:"limit"`
}

type pushListArgs struct {
	Status         string `json:"status"`
	SubscriptionID string `json:"subscription_id"`
	SenderID       string `json:"sender_id"`
	Limit          *int   `json:"limit"`
	Cursor         string `json:"cursor"`
}

type sendSMSArgs struct {
	To              string            `json:"to"`
	Body            string            `json:"body"`
	SenderID        string            `json:"sender_id"`
	InReplyTo       string            `json:"in_reply_to"`
	MediaURLs       []string          `json:"media_urls"`
	Metadata        map[string]any    `json:"metadata"`
	IdempotencyKey  string            `json:"idempotency_key"`
	ScheduledAt     string            `json:"scheduled_at"`
	TemplateID      string            `json:"template_id"`
	TemplateVersion *int              `json:"template_version"`
	Variables       map[string]string `json:"variables"`
}

type createSMSTemplateArgs struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

type updateSMSTemplateArgs struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
	Body *string `json:"body"`
}

type previewSMSTemplateArgs struct {
	ID        string            `json:"id"`
	Variables map[string]string `json:"variables"`
	Version   *int              `json:"version"`
}

type sendSMSBatchArgs struct {
	Messages []sendSMSArgs `json:"messages"`
}

type lookupSMSArgs struct {
	Number   string `json:"number"`
	SenderID string `json:"sender_id"`
}

type createSMSBroadcastArgs struct {
	Name            string            `json:"name"`
	Body            string            `json:"body"`
	TemplateID      string            `json:"template_id"`
	TemplateVersion *int              `json:"template_version"`
	Variables       map[string]string `json:"variables"`
	SenderID        string            `json:"sender_id"`
	Recipients      []string          `json:"recipients"`
	ScheduledAt     string            `json:"scheduled_at"`
}

type sendPushArgs struct {
	SubscriptionID string         `json:"subscription_id"`
	SenderID       string         `json:"sender_id"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	URL            string         `json:"url"`
	Metadata       map[string]any `json:"metadata"`
	IdempotencyKey string         `json:"idempotency_key"`
}

type verificationListArgs struct {
	Status  string `json:"status"`
	Channel string `json:"channel"`
	To      string `json:"to"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
}

type createVerificationArgs struct {
	Channel        string         `json:"channel"`
	To             string         `json:"to"`
	From           string         `json:"from"`
	SenderID       string         `json:"sender_id"`
	TemplateID     string         `json:"template_id"`
	CodeLength     *int           `json:"code_length"`
	TTLSeconds     *int           `json:"ttl_seconds"`
	MaxAttempts    *int           `json:"max_attempts"`
	Subject        string         `json:"subject"`
	BrandName      string         `json:"brand_name"`
	Metadata       map[string]any `json:"metadata"`
	IdempotencyKey string         `json:"idempotency_key"`
}

type checkVerificationArgs struct {
	ID   string `json:"id"`
	Code string `json:"code"`
}

func setStr(q url.Values, name, value string) {
	if value != "" {
		q.Set(name, value)
	}
}

func setLimit(q url.Values, limit *int) {
	if limit != nil {
		q.Set("limit", fmt.Sprint(*limit))
	}
}

// checkLimit enforces the API's limit range (1..200, api/openapi.yaml
// #/components/parameters/Limit) locally, so a bad page size is a clear
// client error instead of a 400 round trip.
func checkLimit(tool string, limit *int) *rpcError {
	if limit != nil && (*limit < 1 || *limit > 200) {
		return invalidParams("%s limit must be between 1 and 200", tool)
	}
	return nil
}

func objectSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func stringArrayProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func enumProp(values []string, desc string) map[string]any {
	enum := make([]any, len(values))
	for i, v := range values {
		enum[i] = v
	}
	return map[string]any{"type": "string", "enum": enum, "description": desc}
}

func limitProp() map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "Page size (server default 50, max 200)."}
}

func cursorProp() map[string]any {
	return map[string]any{"type": "string", "description": "The next_cursor from a previous page."}
}
