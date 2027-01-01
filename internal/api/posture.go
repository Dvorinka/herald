package api

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/domainhealth"
	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/store"
)

// PostureConfig holds non-secret deployment posture metadata supplied by
// cmd/herald so GET /v1/instance/posture reports external dependencies
// accurately without ever inspecting or returning credentials.
// SecurityControls reports non-secret booleans for active instance controls.
type SecurityControls struct {
	StrictCallbackAuth           bool   `json:"strict_callback_auth"`
	SecureCookies                bool   `json:"secure_cookies"`
	TrustedProxiesConfigured     bool   `json:"trusted_proxies_configured"`
	RateLimitsEnabled            bool   `json:"rate_limits_enabled"`
	CallbackRateLimitEnabled     bool   `json:"callback_rate_limit_enabled"`
	OIDCEnabled                  bool   `json:"oidc_enabled"`
	KeyRotationConfigured        bool   `json:"key_rotation_configured"`
	OperatorAuditTokenConfigured bool   `json:"operator_audit_token_configured"`
	PQTLSMode                    string `json:"pq_tls_mode,omitempty"`
	PQHandshakesTotal            int64  `json:"pq_handshakes_total"`
	ClassicalHandshakesTotal     int64  `json:"classical_handshakes_total"`
	WebhookPQSigningConfigured   bool   `json:"webhook_pq_signing_configured"`
	AuditPQSigningConfigured     bool   `json:"audit_pq_signing_configured"`
	EncryptBodiesAtRestDefault   bool   `json:"encrypt_bodies_at_rest_default"`
}

type PostureConfig struct {
	StorageBackend   string // "postgres" | "s3"
	S3EndpointHost   string // sanitized hostname only; empty means AWS S3
	OIDCIssuerHost   string // sanitized hostname only; empty means local auth only
	OTLPEndpointHost string // sanitized hostname only; empty means disabled
	MXEnabled        bool
	MXDomain         string // configured HERALD_SMTP_MX_DOMAIN when MXEnabled is true
	MXTLSMode        string // "none" | "file" | "acme"
	MXVerifyAuth     bool
	MXACME           bool
	MXRspamdHost     string   // sanitized hostname only; empty means disabled
	DNSBLDomainZones []string // nil = defaults, empty non-nil = disabled
	DNSBLIPZones     []string // nil = defaults, empty non-nil = disabled
	VAPIDEnabled     bool
	Airgap           bool              // HERALD_AIRGAP=true: DNSBL off, doctor direct offline
	SecurityWarnings []string          // non-secret warnings from CheckExtendedSecurityPosture
	SecurityControls *SecurityControls // non-secret toggles summarizing active security controls
}

type postureSubsystem struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Status           string   `json:"status"`
	Active           []string `json:"active"`
	ExternalServices []string `json:"external_services"`
	SelfHostedOption string   `json:"self_hosted_option"`
	ManagePath       string   `json:"manage_path"`
}

type postureSummary struct {
	SelfHosted     int `json:"self_hosted"`
	External       int `json:"external"`
	Hybrid         int `json:"hybrid"`
	Disabled       int `json:"disabled"`
	TotalActive    int `json:"total_active"`
	SovereigntyPct int `json:"sovereignty_pct"`
}

func isPrivateOrLocalHost(raw string) bool {
	h := strings.TrimSpace(strings.ToLower(raw))
	if h == "" {
		return false
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil {
			h = strings.ToLower(u.Hostname())
		}
	} else if ap, err := netip.ParseAddrPort(h); err == nil {
		h = ap.Addr().String()
	}
	if idx := strings.LastIndex(h, ":"); idx > 0 && !strings.Contains(h[idx+1:], "]") {
		h = h[:idx]
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") || !strings.Contains(h, ".") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
	}
	return false
}

func addUniqueLabel(dst []string, val string) []string {
	if val == "" || slices.Contains(dst, val) {
		return dst
	}
	return append(dst, val)
}

func classify(hasSelf, hasExt bool) string {
	switch {
	case hasSelf && hasExt:
		return "hybrid"
	case hasExt:
		return "external"
	case hasSelf:
		return "self_hosted"
	default:
		return "disabled"
	}
}

func sanitizeHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	if !strings.Contains(s, "://") {
		if u, err := url.Parse("https://" + s); err == nil && u.Hostname() != "" {
			return strings.ToLower(u.Hostname())
		}
	}
	return ""
}

func providerExternalLabel(p store.Provider) string {
	switch p.Type {
	case "direct":
		return ""
	case "smtp":
		if p.Host != nil && !isPrivateOrLocalHost(*p.Host) {
			return sanitizeHost(*p.Host)
		}
		return ""
	case "ses", "sesv2":
		return "AWS SES"
	case "cloudflare":
		return "api.cloudflare.com"
	case "resend":
		return "api.resend.com"
	case "postmark":
		return "api.postmarkapp.com"
	case "mailgun":
		return "api.mailgun.net"
	case "sendgrid":
		return "api.sendgrid.com"
	case "brevo":
		return "api.brevo.com"
	case "scaleway":
		return "api.scaleway.com"
	case "sparkpost":
		return "api.sparkpost.com"
	case "mailjet":
		return "api.mailjet.com"
	case "mailersend":
		return "api.mailersend.com"
	case "acs":
		if p.Host != nil && sanitizeHost(*p.Host) != "" {
			return sanitizeHost(*p.Host)
		}
		return "Azure Communication Services"
	case "msgraph":
		return "graph.microsoft.com"
	case "gmail":
		return "gmail.googleapis.com"
	default:
		return p.Type
	}
}

func inboundExternalLabel(src store.InboundSource) string {
	switch src.Type {
	case "push", "smtp", "webhook":
		return ""
	case "ses":
		return "AWS SES / S3 / SNS"
	case "mailgun":
		return "Mailgun Routes"
	case "postmark":
		return "Postmark Inbound"
	case "sendgrid":
		return "SendGrid Inbound Parse"
	case "gmail":
		return "gmail.googleapis.com"
	case "graph":
		return "graph.microsoft.com"
	case "imap", "jmap":
		if src.Host != nil && !isPrivateOrLocalHost(*src.Host) {
			return sanitizeHost(*src.Host)
		}
		return ""
	default:
		if src.Host != nil && !isPrivateOrLocalHost(*src.Host) {
			return sanitizeHost(*src.Host)
		}
		return ""
	}
}

func smsExternalLabel(s store.SMSSender) string {
	switch s.Kind {
	case "android":
		return ""
	case "twilio":
		return "api.twilio.com"
	case "telnyx":
		return "api.telnyx.com"
	case "plivo":
		return "api.plivo.com"
	case "vonage":
		return "rest.nexmo.com"
	case "sns":
		return "AWS SNS"
	case "http":
		var cfg map[string]any
		if json.Unmarshal(s.ConfigJSON, &cfg) == nil {
			if ep, ok := cfg["endpoint"].(string); ok {
				if isPrivateOrLocalHost(ep) {
					return ""
				}
				if h := sanitizeHost(ep); h != "" {
					return h
				}
			}
		}
		return "External HTTP SMS gateway"
	default:
		return s.Kind
	}
}

func pushExternalLabel(s store.PushSender) string {
	switch s.Kind {
	case "fcm":
		return "Firebase Cloud Messaging"
	case "apns":
		return "Apple Push Notification service"
	case "gotify":
		var cfg map[string]any
		if json.Unmarshal(s.ConfigJSON, &cfg) == nil {
			if srv, ok := cfg["server_url"].(string); ok && !isPrivateOrLocalHost(srv) {
				if h := sanitizeHost(srv); h != "" {
					return h
				}
			}
		}
		return ""
	case "ntfy":
		var cfg map[string]any
		if json.Unmarshal(s.ConfigJSON, &cfg) == nil {
			if srv, ok := cfg["server_url"].(string); ok {
				h := sanitizeHost(srv)
				if h != "" && h != "ntfy.sh" && isPrivateOrLocalHost(srv) {
					return ""
				}
				if h != "" {
					return h
				}
			}
		}
		return "ntfy.sh"
	default:
		return s.Kind
	}
}

func (h *handlers) getInstancePosture(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID

	providers, err := h.store.ListProviders(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "posture list providers", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not inspect providers. Try again shortly.")
		return
	}
	sources, err := h.store.ListInboundSources(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "posture list inbound sources", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not inspect inbound sources. Try again shortly.")
		return
	}
	smsSenders, err := h.store.ListSMSSenders(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "posture list sms senders", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not inspect SMS senders. Try again shortly.")
		return
	}
	pushSenders, err := h.store.ListPushSenders(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "posture list push senders", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not inspect push senders. Try again shortly.")
		return
	}

	pc := h.posture
	subsystems := make([]postureSubsystem, 0, 10)

	// 1. Database (always Postgres).
	subsystems = append(subsystems, postureSubsystem{
		ID:               "database",
		Name:             "Database & job queue",
		Status:           "self_hosted",
		Active:           []string{"postgres"},
		ExternalServices: []string{},
		SelfHostedOption: "PostgreSQL handles storage, outbox queues, rate limits, sessions, and event streams with zero external brokers.",
		ManagePath:       "settings",
	})

	// 2. Blob storage.
	storageSub := postureSubsystem{
		ID:               "storage",
		Name:             "MIME & attachment storage",
		Active:           []string{"postgres"},
		ExternalServices: []string{},
		SelfHostedOption: "Store raw MIME and attachments inside PostgreSQL bytea or a self-hosted MinIO S3 endpoint.",
		ManagePath:       "settings?tab=retention",
	}
	if strings.EqualFold(pc.StorageBackend, "s3") {
		storageSub.Active = []string{"s3"}
		if pc.S3EndpointHost != "" && isPrivateOrLocalHost(pc.S3EndpointHost) {
			storageSub.Status = "self_hosted"
		} else {
			storageSub.Status = "external"
			if pc.S3EndpointHost != "" {
				storageSub.ExternalServices = []string{pc.S3EndpointHost}
			} else {
				storageSub.ExternalServices = []string{"AWS S3"}
			}
		}
	} else {
		storageSub.Status = "self_hosted"
	}
	subsystems = append(subsystems, storageSub)

	// 3. Auth.
	authSub := postureSubsystem{
		ID:               "auth",
		Name:             "Dashboard authentication",
		Active:           []string{"sessions", "totp"},
		ExternalServices: []string{},
		SelfHostedOption: "Local Argon2id passwords, Postgres-backed sessions, and TOTP 2FA require no external identity provider.",
		ManagePath:       "settings?tab=members",
	}
	if pc.OIDCIssuerHost != "" {
		authSub.Active = append(authSub.Active, "oidc")
		if isPrivateOrLocalHost(pc.OIDCIssuerHost) {
			authSub.Status = "self_hosted"
		} else {
			authSub.Status = "hybrid"
			authSub.ExternalServices = []string{pc.OIDCIssuerHost}
		}
	} else {
		authSub.Status = "self_hosted"
	}
	subsystems = append(subsystems, authSub)

	// 4. Outbound mail.
	outActive, outExt := []string{}, []string{}
	outSelf, outHasExt := false, false
	if h.outboundProvider != "" {
		outActive = addUniqueLabel(outActive, h.outboundProvider)
		switch h.outboundProvider {
		case "direct":
			outSelf = true
		case "ses":
			outHasExt = true
			outExt = addUniqueLabel(outExt, "AWS SES")
		case "smtp":
			outSelf = true
		default:
			outHasExt = true
			outExt = addUniqueLabel(outExt, h.outboundProvider)
		}
	}
	for _, p := range providers {
		outActive = addUniqueLabel(outActive, p.Type)
		if ext := providerExternalLabel(p); ext != "" {
			outHasExt = true
			outExt = addUniqueLabel(outExt, ext)
		} else {
			outSelf = true
		}
	}
	subsystems = append(subsystems, postureSubsystem{
		ID:               "outbound_mail",
		Name:             "Outbound email",
		Status:           classify(outSelf, outHasExt),
		Active:           outActive,
		ExternalServices: outExt,
		SelfHostedOption: "Built-in direct MX delivery (port 25) or a local SMTP relay (Postfix/Stalwart).",
		ManagePath:       "providers",
	})

	// 5. Inbound mail.
	inActive, inExt := []string{}, []string{}
	inSelf, inHasExt := false, false
	if pc.MXEnabled {
		inSelf = true
		inActive = addUniqueLabel(inActive, "mx")
	}
	if pc.MXACME {
		inHasExt = true
		inExt = addUniqueLabel(inExt, "Let's Encrypt ACME")
	}
	if pc.MXRspamdHost != "" && !isPrivateOrLocalHost(pc.MXRspamdHost) {
		inHasExt = true
		inExt = addUniqueLabel(inExt, pc.MXRspamdHost)
	}
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		inActive = addUniqueLabel(inActive, src.Type)
		if ext := inboundExternalLabel(src); ext != "" {
			inHasExt = true
			inExt = addUniqueLabel(inExt, ext)
		} else {
			inSelf = true
		}
	}
	subsystems = append(subsystems, postureSubsystem{
		ID:               "inbound_mail",
		Name:             "Inbound email",
		Status:           classify(inSelf, inHasExt),
		Active:           inActive,
		ExternalServices: inExt,
		SelfHostedOption: "Built-in SMTP MX listener (HERALD_SMTP_MX_ADDR) with self-provided TLS certs, or HTTPS push from your own relay.",
		ManagePath:       "providers?tab=inbound",
	})

	// 6. SMS.
	smsActive, smsExt := []string{}, []string{}
	smsSelf, smsHasExt := false, false
	for _, s := range smsSenders {
		if !s.Enabled {
			continue
		}
		smsActive = addUniqueLabel(smsActive, s.Kind)
		if ext := smsExternalLabel(s); ext != "" {
			smsHasExt = true
			smsExt = addUniqueLabel(smsExt, ext)
		} else {
			smsSelf = true
		}
	}
	subsystems = append(subsystems, postureSubsystem{
		ID:               "sms",
		Name:             "SMS & MMS",
		Status:           classify(smsSelf, smsHasExt),
		Active:           smsActive,
		ExternalServices: smsExt,
		SelfHostedOption: "Built-in Android SMS gateway agent (android/sms-agent) using your own SIM hardware.",
		ManagePath:       "sms/senders",
	})

	// 7. Push.
	pushActive, pushExt := []string{}, []string{}
	pushSelf, pushHasExt := false, false
	if pc.VAPIDEnabled {
		pushHasExt = true
		pushActive = addUniqueLabel(pushActive, "webpush")
		pushExt = addUniqueLabel(pushExt, "Browser push services (VAPID)")
	}
	for _, s := range pushSenders {
		if !s.Enabled {
			continue
		}
		pushActive = addUniqueLabel(pushActive, s.Kind)
		if ext := pushExternalLabel(s); ext != "" {
			pushHasExt = true
			pushExt = addUniqueLabel(pushExt, ext)
		} else {
			pushSelf = true
		}
	}
	subsystems = append(subsystems, postureSubsystem{
		ID:               "push",
		Name:             "Push notifications",
		Status:           classify(pushSelf, pushHasExt),
		Active:           pushActive,
		ExternalServices: pushExt,
		SelfHostedOption: "Self-hosted Gotify or ntfy server on your own infrastructure.",
		ManagePath:       "push/senders",
	})

	// 8. Voice.
	voiceSenders, err := h.store.ListVoiceSenders(ctx, projectID)
	if err != nil {
		h.log.ErrorContext(ctx, "posture list voice senders", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not inspect voice senders. Try again shortly.")
		return
	}
	voiceActive, voiceExt := []string{}, []string{}
	voiceSelf, voiceHasExt := false, false
	for _, s := range voiceSenders {
		if !s.Enabled {
			continue
		}
		voiceActive = addUniqueLabel(voiceActive, s.Kind)
		ext := ""
		switch s.Kind {
		case "twilio":
			ext = "api.twilio.com"
		case "telnyx":
			ext = "api.telnyx.com"
		case "plivo":
			ext = "api.plivo.com"
		case "http":
			var cfg map[string]any
			if json.Unmarshal(s.ConfigJSON, &cfg) == nil {
				if ep, ok := cfg["endpoint"].(string); ok && ep != "" && !isPrivateOrLocalHost(ep) {
					ext = sanitizeHost(ep)
				}
			}
		}
		if ext != "" {
			voiceHasExt = true
			voiceExt = addUniqueLabel(voiceExt, ext)
		} else {
			voiceSelf = true
		}
	}
	subsystems = append(subsystems, postureSubsystem{
		ID:               "voice",
		Name:             "Voice calls",
		Status:           classify(voiceSelf, voiceHasExt),
		Active:           voiceActive,
		ExternalServices: voiceExt,
		SelfHostedOption: "Generic HTTP voice gateway pointing to a self-hosted SIP/Asterisk/FreeSWITCH bridge.",
		ManagePath:       "voice/senders",
	})

	// 9. Observability.
	obsSub := postureSubsystem{
		ID:               "observability",
		Name:             "Observability & metrics",
		Status:           "self_hosted",
		Active:           []string{"slog", "prometheus"},
		ExternalServices: []string{},
		SelfHostedOption: "Structured JSON logs and /metrics Prometheus scraping stay local; point OTLP at a self-hosted collector.",
		ManagePath:       "events",
	}
	if pc.OTLPEndpointHost != "" {
		obsSub.Active = append(obsSub.Active, "otlp")
		if !isPrivateOrLocalHost(pc.OTLPEndpointHost) {
			obsSub.Status = "hybrid"
			obsSub.ExternalServices = []string{pc.OTLPEndpointHost}
		}
	}
	subsystems = append(subsystems, obsSub)

	// 10. Network helpers (DNSBL zones).
	domZones := pc.DNSBLDomainZones
	if domZones == nil {
		domZones = domainhealth.DomainBlocklistZones
	}
	ipZones := pc.DNSBLIPZones
	if ipZones == nil {
		ipZones = domainhealth.IPBlocklistZones
	}
	netActive, netExt := []string{}, []string{}
	for _, z := range domZones {
		netExt = addUniqueLabel(netExt, z)
	}
	for _, z := range ipZones {
		netExt = addUniqueLabel(netExt, z)
	}
	if len(netExt) > 0 {
		netActive = append(netActive, "dnsbl")
	}
	netSelfHosted := "Set HERALD_DNSBL_DOMAIN_ZONES=none and HERALD_DNSBL_IP_ZONES=none (and --ip for doctor direct) to run fully offline."
	if pc.Airgap {
		netSelfHosted = "Air-gap mode is on (HERALD_AIRGAP=true): DNSBL lookups are forced off and `herald doctor direct` skips public-IP discovery; pass --ip for offline checks."
	}
	subsystems = append(subsystems, postureSubsystem{
		ID:               "network_helpers",
		Name:             "DNSBL & preflight helpers",
		Status:           classify(false, len(netExt) > 0),
		Active:           netActive,
		ExternalServices: netExt,
		SelfHostedOption: netSelfHosted,
		ManagePath:       "domains",
	})

	var sum postureSummary
	for _, s := range subsystems {
		switch s.Status {
		case "self_hosted":
			sum.SelfHosted++
		case "external":
			sum.External++
		case "hybrid":
			sum.Hybrid++
		default:
			sum.Disabled++
		}
	}
	sum.TotalActive = sum.SelfHosted + sum.External + sum.Hybrid
	if sum.TotalActive > 0 {
		// Hybrid counts half toward sovereignty so the score moves smoothly
		// when operators mix self-hosted and cloud transports.
		sum.SovereigntyPct = (sum.SelfHosted*100 + sum.Hybrid*50) / sum.TotalActive
	} else {
		sum.SovereigntyPct = 100
	}

	mxTLSMode := pc.MXTLSMode
	if mxTLSMode == "" {
		if pc.MXACME {
			mxTLSMode = "acme"
		} else {
			mxTLSMode = "none"
		}
	}
	warnings := pc.SecurityWarnings
	if warnings == nil {
		warnings = []string{}
	}
	body := gin.H{
		"summary":                 sum,
		"subsystems":              subsystems,
		"airgap":                  pc.Airgap,
		"observed_external_hosts": egress.ForPosture(projectID),
		"mx": gin.H{
			"enabled":        pc.MXEnabled,
			"domain":         pc.MXDomain,
			"tls_mode":       mxTLSMode,
			"verify_auth":    pc.MXVerifyAuth,
			"rspamd_enabled": pc.MXRspamdHost != "",
		},
		"security_warnings": warnings,
	}
	if pc.SecurityControls != nil {
		sc := *pc.SecurityControls
		if sc.PQTLSMode == "" {
			sc.PQTLSMode = string(pqc.DefaultTLSMode())
		}
		pqHS, classicHS := pqc.HandshakeTotals()
		sc.PQHandshakesTotal = pqHS
		sc.ClassicalHandshakesTotal = classicHS
		if len(h.webhookPQKeys) > 0 {
			sc.WebhookPQSigningConfigured = true
		}
		if h.auditPQKey != nil {
			sc.AuditPQSigningConfigured = true
		}
		if h.encryptBodiesDefault {
			sc.EncryptBodiesAtRestDefault = true
		}
		body["security_controls"] = &sc
	}
	c.JSON(http.StatusOK, body)
}
