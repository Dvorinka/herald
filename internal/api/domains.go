package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/domainname"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type createDomainRequest struct {
	Name          string   `json:"name"`
	Provider      *string  `json:"provider"`
	ProviderID    *string  `json:"provider_id"`
	ProviderChain []string `json:"provider_chain"`
	Region        *string  `json:"region"`
	Sending       *bool    `json:"sending"`
	Receiving     *bool    `json:"receiving"`
}

// updateDomainRequest is decoded from a raw field probe (see updateDomain):
// provider_id distinguishes omitted (keep), null (clear) and a value;
// Sending/Receiving are nil when omitted (keep). ProviderChain is the raw
// failover chain when HasChain is set (null decodes to an empty clear).
type updateDomainRequest struct {
	HasProvider bool
	Clear       bool
	ProviderID  string
	HasChain    bool
	Chain       []string
	Sending     *bool
	Receiving   *bool
	MtaStsMode  *string
}

// resolveProviderChain validates a failover chain against the project:
// raw length is capped first, then ids are trimmed, empties rejected,
// duplicates dropped with order preserved, and every id must name a
// provider row in this project. It returns the cleaned chain and the rows
// by id (the caller needs the primary's type/region).
func (h *handlers) resolveProviderChain(ctx context.Context, projectID string, raw []string) ([]string, map[string]store.Provider, *requestError) {
	if len(raw) > store.MaxProviderChainLength {
		return nil, nil, &requestError{status: http.StatusBadRequest, code: "invalid_provider_chain", msg: "provider_chain must list at most five providers."}
	}
	chain := []string{}
	rows := map[string]store.Provider{}
	seen := map[string]bool{}
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, nil, &requestError{status: http.StatusBadRequest, code: "invalid_provider_chain", msg: "provider_chain must list providers in this project."}
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		p, err := h.store.GetProvider(ctx, projectID, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, &requestError{status: http.StatusBadRequest, code: "invalid_provider_chain", msg: "provider_chain must list providers in this project."}
		}
		if err != nil {
			return nil, nil, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the providers. Try again shortly."}
		}
		chain = append(chain, id)
		rows[id] = p
	}
	return chain, rows, nil
}

var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// dkimSelector is the stored selector only when herald holds the signing
// key; SES-managed domains store the same default but sign in AWS.
func dkimSelector(d store.Domain) *string {
	if d.Provider != nil && (strings.EqualFold(strings.TrimSpace(*d.Provider), "ses") || strings.EqualFold(strings.TrimSpace(*d.Provider), "postmark") || strings.EqualFold(strings.TrimSpace(*d.Provider), "mailgun") || strings.EqualFold(strings.TrimSpace(*d.Provider), "brevo") || strings.EqualFold(strings.TrimSpace(*d.Provider), "scaleway") || strings.EqualFold(strings.TrimSpace(*d.Provider), "sesv2") || strings.EqualFold(strings.TrimSpace(*d.Provider), "cloudflare") || strings.EqualFold(strings.TrimSpace(*d.Provider), "resend") || strings.EqualFold(strings.TrimSpace(*d.Provider), "sendgrid") || strings.EqualFold(strings.TrimSpace(*d.Provider), "mailjet") || strings.EqualFold(strings.TrimSpace(*d.Provider), "sparkpost") || strings.EqualFold(strings.TrimSpace(*d.Provider), "gmail") || strings.EqualFold(strings.TrimSpace(*d.Provider), "msgraph") || strings.EqualFold(strings.TrimSpace(*d.Provider), "acs") || strings.EqualFold(strings.TrimSpace(*d.Provider), "mailersend")) {
		return nil
	}
	if strings.TrimSpace(d.DKIMSelector) == "" {
		return nil
	}
	return &d.DKIMSelector
}

func domainProvider(d store.Domain, instanceProvider string) string {
	return dnscheck.Provider(d, instanceProvider)
}

func requiredRecordCount(records []gin.H) int {
	count := 0
	for _, r := range records {
		if required, _ := r["required"].(bool); required {
			count++
		}
	}
	return count
}

func (h *handlers) mxHost() string {
	if !h.posture.MXEnabled {
		return ""
	}
	return dnscheck.NormalizeMXHost(h.posture.MXDomain)
}

func (h *handlers) domainJSON(d store.Domain, found int) gin.H {
	mtaStsMode := d.MtaStsMode
	if mtaStsMode == "" {
		mtaStsMode = "off"
	}
	chain := d.ProviderChain
	if chain == nil {
		chain = []string{}
	}
	blocklisted := d.Blocklisted
	if blocklisted == nil {
		blocklisted = []string{}
	}
	return gin.H{"id": d.ID, "name": d.Name, "status": d.Status, "sending": d.Sending, "receiving": d.Receiving,
		"provider": d.Provider, "provider_id": d.ProviderID, "provider_chain": chain, "region": d.Region, "records_required": requiredRecordCount(dnsRecordsWithMX(d, h.outboundProvider, h.mxHost())), "records_found": found,
		"dkim_selector": dkimSelector(d), "dkim_public_key": d.DKIMPublicKey,
		"checked_at": d.CheckedAt, "dns_drift": d.DNSDrift, "dns_checked_at": d.DNSCheckedAt, "blocklisted": blocklisted, "blocklist_checked_at": d.BlocklistCheckedAt, "mta_sts_mode": mtaStsMode, "created_at": d.CreatedAt}
}

func (h *handlers) domainFoundCount(d store.Domain) int {
	if d.Status == "verified" {
		return requiredRecordCount(dnsRecordsWithMX(d, h.outboundProvider, h.mxHost()))
	}
	return 0
}

func dnsRecords(d store.Domain, instanceProvider string) []gin.H {
	return dnsRecordsWithMX(d, instanceProvider, "")
}

func dnsRecordsWithMX(d store.Domain, instanceProvider, mxHost string) []gin.H {
	records := []gin.H{}
	for _, r := range dnscheck.RecordsWithOptions(d, dnscheck.Options{InstanceProvider: instanceProvider, MXHost: mxHost}) {
		records = append(records, gin.H{"purpose": r.Purpose, "type": r.Type, "host": r.Host, "value": r.Value, "required": r.Required})
	}
	return records
}

func (h *handlers) domainInstructions(d store.Domain) []string {
	var out []string
	if d.Sending || !d.Receiving {
		out = append(out, domainInstructionsFor(d, h.outboundProvider)...)
	}
	mx := h.mxHost()
	if d.Receiving && mx != "" {
		out = append(out, fmt.Sprintf("Point %s to Herald's SMTP MX listener by publishing MX 10 %s and ensuring %s resolves to this host with TCP port 25 reachable.", d.Name, mx, mx))
		if h.posture.MXTLSMode == "none" || h.posture.MXTLSMode == "" {
			out = append(out, "STARTTLS is currently disabled on the MX listener; configure HERALD_SMTP_MX_TLS_CERT_FILE and HERALD_SMTP_MX_TLS_KEY_FILE (hot-reloaded on renewal) or HERALD_SMTP_MX_ACME=true for encrypted inbound transport.")
		}
	} else if !d.Sending && d.Receiving {
		out = append(out, fmt.Sprintf("Configure an inbound source (HTTPS Push, SES S3+SNS, Mailgun, Postmark, SendGrid, IMAP, or JMAP) for %s, or enable Herald's built-in MX listener by setting HERALD_SMTP_MX_ADDR and HERALD_SMTP_MX_DOMAIN.", d.Name))
	}
	if out == nil {
		return []string{}
	}
	return out
}

func domainInstructionsFor(d store.Domain, instanceProvider string) []string {
	if domainProvider(d, instanceProvider) == "scaleway" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Scaleway TEM and publish the SPF and DKIM records Scaleway shows for it. herald cannot know Scaleway's DKIM selectors through the send API, so it stores no DKIM key for Scaleway domains.", d.Name),
			"Scaleway signs accepted mail with the domain's Scaleway DKIM; herald does not add a DKIM signature for Scaleway.",
		}
	}
	if domainProvider(d, instanceProvider) == "sparkpost" {
		return []string{
			fmt.Sprintf("Verify the %s sending domain in SparkPost and publish the SPF and DKIM records SparkPost shows for it. herald cannot know SparkPost's DKIM selectors through the send API, so it stores no DKIM key for SparkPost domains.", d.Name),
			"SparkPost signs accepted mail with the domain's SparkPost DKIM; herald does not add a DKIM signature for SparkPost.",
		}
	}
	if domainProvider(d, instanceProvider) == "gmail" {
		return []string{
			fmt.Sprintf("Authorize the Gmail API for the sending user and publish the SPF record shown here. Google signs outbound Gmail API mail with its own DKIM; herald does not add a DKIM signature for Gmail, and the sending address must be an alias the authorized user may send as."),
			"Set user_id only for delegated (domain-wide) sends; empty sends as the authorized user.",
		}
	}
	if domainProvider(d, instanceProvider) == "msgraph" {
		return []string{
			fmt.Sprintf("Publish the SPF record shown here and make sure the %s domain is accepted by the Microsoft 365 tenant. Microsoft 365 signs Graph sendMail mail with its own DKIM; herald does not add a DKIM signature for msgraph.", d.Name),
			"user_id is the mailbox (id or UPN) Graph sends as; empty sends as the token's user.",
		}
	}
	if domainProvider(d, instanceProvider) == "acs" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Azure Communication Services and publish the SPF and DKIM records Azure shows for it. ACS signs accepted mail with the verified domain's DKIM; herald does not add a DKIM signature for ACS.", d.Name),
		}
	}
	if domainProvider(d, instanceProvider) == "mailersend" {
		return []string{
			fmt.Sprintf("Verify the %s sending domain in MailerSend and publish the SPF and DKIM records MailerSend shows for it. MailerSend signs accepted mail with the domain's MailerSend DKIM; herald does not add a DKIM signature for MailerSend.", d.Name),
		}
	}
	if domainProvider(d, instanceProvider) == "brevo" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Brevo and publish the SPF and DKIM records Brevo shows for it. herald cannot know Brevo's DKIM selectors through the send API, so it stores no DKIM key for Brevo domains.", d.Name),
			"Brevo signs accepted mail with the domain's Brevo DKIM; herald does not add a DKIM signature for Brevo.",
		}
	}
	if domainProvider(d, instanceProvider) == "mailgun" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Mailgun and publish the SPF and DKIM records Mailgun shows for it. herald cannot know Mailgun's DKIM selectors through the send API, so it stores no DKIM key for Mailgun domains.", d.Name),
			"Mailgun signs accepted mail with the domain's Mailgun DKIM; herald does not add a DKIM signature for Mailgun.",
		}
	}
	if domainProvider(d, instanceProvider) == "cloudflare" {
		return []string{
			fmt.Sprintf("Onboard the %s sending domain in Cloudflare Email Service and publish the MX, SPF and DKIM records Cloudflare shows for it (all on the cf-bounce return-path subdomain and selector). herald cannot know Cloudflare's DKIM record through the send API, so it stores no DKIM key for Cloudflare domains.", d.Name),
			"Cloudflare signs accepted mail with the domain's Cloudflare DKIM; herald does not add a DKIM signature for Cloudflare.",
		}
	}
	if domainProvider(d, instanceProvider) == "resend" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Resend and publish the SPF and DKIM records Resend shows for it. herald cannot know Resend's DKIM records through the send API, so it stores no DKIM key for Resend domains.", d.Name),
			"Resend signs accepted mail with the domain's Resend DKIM; herald does not add a DKIM signature for Resend.",
		}
	}
	if domainProvider(d, instanceProvider) == "sendgrid" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in SendGrid (domain authentication) and publish the SPF and DKIM records SendGrid shows for it. herald cannot know SendGrid's DKIM selectors through the send API, so it stores no DKIM key for SendGrid domains.", d.Name),
			"SendGrid signs accepted mail with the domain's SendGrid DKIM; herald does not add a DKIM signature for SendGrid.",
		}
	}
	if domainProvider(d, instanceProvider) == "mailjet" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Mailjet and publish the SPF and DKIM records Mailjet shows for it. herald cannot know Mailjet's DKIM selectors through the send API, so it stores no DKIM key for Mailjet domains.", d.Name),
			"Mailjet signs accepted mail with the domain's Mailjet DKIM; herald does not add a DKIM signature for Mailjet.",
		}
	}
	if domainProvider(d, instanceProvider) == "postmark" {
		return []string{
			fmt.Sprintf("Verify the %s sender domain in Postmark and publish the SPF and DKIM records Postmark shows for it. herald cannot know Postmark's DKIM selectors or tokens through the send API, so it stores no DKIM key for Postmark domains.", d.Name),
			"Postmark signs accepted mail with the domain's Postmark DKIM; herald does not add a DKIM signature for Postmark.",
		}
	}
	if domainProvider(d, instanceProvider) != "ses" && domainProvider(d, instanceProvider) != "sesv2" {
		return []string{}
	}
	region := ""
	if d.Region != nil && *d.Region != "" {
		region = " in the " + *d.Region + " region"
	}
	return []string{
		fmt.Sprintf("Create or open the %s domain identity in Amazon SES%s with Easy DKIM, then publish the three CNAME records SES shows. herald cannot know their tokens or hosted zone because it uses the SES SMTP interface and does not call the AWS control plane.", d.Name, region),
		"SES verifies the domain when it detects those CNAME records and signs accepted mail itself; herald does not add a DKIM signature for SES.",
	}
}

func lookupTXTs(ctx context.Context, host string) ([]string, error) {
	return dnscheck.LookupTXT(ctx, host)
}

func lookupMXs(ctx context.Context, host string) ([]*net.MX, error) {
	return dnscheck.LookupMX(ctx, host)
}

// checkRecords runs live DNS checks per record (MX via lookupMX, TXT via
// lookupTXT). A not-found answer is "missing"; any other lookup failure
// (resolver down, timeout, SERVFAIL) is "error" - an instance problem
// (ui.md 3.1), never evidence a record is absent. The third result reports
// whether a required record could not be looked up at all, so verify never
// marks status from a failed lookup.
func checkRecords(ctx context.Context, d store.Domain, instanceProvider, mxHost string, lookupTXT func(context.Context, string) ([]string, error), lookupMX func(context.Context, string) ([]*net.MX, error)) ([]gin.H, int, bool) {
	if lookupMX == nil {
		lookupMX = lookupMXs
	}
	records := dnsRecordsWithMX(d, instanceProvider, mxHost)
	foundCount := 0
	lookupFailed := false
	for i, r := range records {
		typ, _ := r["type"].(string)
		host, _ := r["host"].(string)
		want, _ := r["value"].(string)
		state := "missing"
		var found any
		if typ == "MX" {
			mxs, err := lookupMX(ctx, host)
			if err != nil {
				var dnsErr *net.DNSError
				if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
					state = "error"
					if required, _ := r["required"].(bool); required {
						lookupFailed = true
					}
				}
			} else if matched, mismatch := dnscheck.MatchMX(want, mxs); matched {
				state = "found"
				if required, _ := r["required"].(bool); required {
					foundCount++
				}
			} else if mismatch != "" {
				state = "mismatch"
				found = mismatch
			}
		} else {
			values, err := lookupTXT(ctx, host)
			if err != nil {
				var dnsErr *net.DNSError
				if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
					state = "error"
					if required, _ := r["required"].(bool); required {
						lookupFailed = true
					}
				}
			} else if matched, mismatch := dnscheck.MatchValues(want, values); matched {
				state = "found"
				if required, _ := r["required"].(bool); required {
					foundCount++
				}
			} else if mismatch != "" {
				state = "mismatch"
				found = mismatch
			}
		}
		r["state"] = state
		r["found"] = found
		records[i] = r
	}
	return records, foundCount, lookupFailed
}

func generateDKIM(key secret.Key) ([]byte, string, error) {
	return generateDKIMWith(nil, key)
}

func generateDKIMWith(kr *secret.Keyring, key secret.Key) ([]byte, string, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", err
	}
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, "", err
	}
	sealed, err := secret.SealWith(kr, key, privPEM)
	if err != nil {
		return nil, "", err
	}
	return sealed, base64.StdEncoding.EncodeToString(pubDER), nil
}

// insertDomain is the shared create path: DKIM material for non-SES
// providers, then the store insert. name must already be normalized and
// validated by the caller's own rules; providerName is the resolved provider
// and providerID its selected provider row, if any (nil for instance sends).
func (h *handlers) insertDomain(ctx context.Context, projectID, name, providerName string, providerID *string, region *string, actor store.EventActor) (store.Domain, *requestError) {
	return h.insertDomainWithFlags(ctx, projectID, name, true, true, providerName, providerID, region, actor)
}

func (h *handlers) insertDomainWithFlags(ctx context.Context, projectID, name string, sending, receiving bool, providerName string, providerID *string, region *string, actor store.EventActor) (store.Domain, *requestError) {
	if sending && providerName == "" {
		return store.Domain{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "The instance outbound provider is not configured."}
	}
	var providerPtr *string
	if providerName != "" {
		providerPtr = &providerName
	}
	var sealed []byte
	var publicKey *string
	if sending && providerName != "ses" && providerName != "postmark" && providerName != "mailgun" && providerName != "brevo" && providerName != "scaleway" && providerName != "sesv2" && providerName != "cloudflare" && providerName != "resend" && providerName != "sendgrid" && providerName != "mailjet" && providerName != "sparkpost" && providerName != "gmail" && providerName != "msgraph" && providerName != "acs" && providerName != "mailersend" {
		generated, public, err := generateDKIMWith(h.secretKeyring, h.secretKey)
		if err != nil {
			return store.Domain{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Domain keys cannot be generated with this configuration."}
		}
		sealed = generated
		publicKey = &public
	}
	d, err := h.store.CreateDomainWithFlags(ctx, projectID, name, sending, receiving, providerPtr, providerID, region, sealed, publicKey, actor)
	if errors.Is(err, store.ErrExists) {
		return store.Domain{}, &requestError{status: http.StatusConflict, code: "domain_exists", msg: "That domain is already registered."}
	}
	if err != nil {
		return store.Domain{}, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not create the domain. Try again shortly."}
	}
	return d, nil
}

func (h *handlers) createDomain(c *gin.Context) {
	var req createDomainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return
	}
	normalized, ok := domainname.Normalize(req.Name)
	if !ok {
		fail(c, http.StatusBadRequest, "invalid_domain", "name must be a valid DNS domain such as example.com.")
		return
	}
	req.Name = normalized
	sending := true
	if req.Sending != nil {
		sending = *req.Sending
	}
	receiving := true
	if req.Receiving != nil {
		receiving = *req.Receiving
	}
	if !sending && !receiving {
		fail(c, http.StatusBadRequest, "invalid_domain_switches", "A domain must send or receive mail: turn at least one of sending and receiving on.")
		return
	}
	projectID := keyOf(c).ProjectID
	var selected *store.Provider
	var chain []string
	if req.ProviderChain != nil {
		resolved, rows, rerr := h.resolveProviderChain(c.Request.Context(), projectID, req.ProviderChain)
		if rerr != nil {
			fail(c, rerr.status, rerr.code, rerr.msg)
			return
		}
		chain = resolved
		if len(chain) > 0 {
			p := rows[chain[0]]
			selected = &p
		}
	}
	if req.ProviderID != nil && strings.TrimSpace(*req.ProviderID) != "" {
		p, err := h.store.GetProvider(c.Request.Context(), projectID, strings.TrimSpace(*req.ProviderID))
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id does not name a provider in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
			return
		}
		if len(chain) > 0 && chain[0] != p.ID {
			fail(c, http.StatusBadRequest, "invalid_provider_chain", "provider_id must name the first entry of provider_chain.")
			return
		}
		selected = &p
	}
	providerName := h.outboundProvider
	if !sending && selected == nil && req.Provider == nil {
		providerName = ""
	}
	if selected != nil {
		providerName = selected.Type
	}
	if req.Provider != nil {
		requested := strings.ToLower(strings.TrimSpace(*req.Provider))
		if requested != "ses" && requested != "smtp" && requested != "postmark" && requested != "mailgun" && requested != "brevo" && requested != "scaleway" && requested != "sesv2" && requested != "cloudflare" && requested != "resend" && requested != "sendgrid" && requested != "mailjet" && requested != "sparkpost" && requested != "gmail" && requested != "msgraph" && requested != "acs" && requested != "mailersend" {
			fail(c, http.StatusBadRequest, "invalid_provider", "provider must be ses, sesv2, smtp, postmark, mailgun, brevo, scaleway, resend, cloudflare, sendgrid, mailjet, sparkpost, gmail, msgraph, acs or mailersend.")
			return
		}
		if selected != nil {
			if requested != selected.Type {
				fail(c, http.StatusUnprocessableEntity, "provider_mismatch", "provider does not match the selected provider's type "+selected.Type+".")
				return
			}
		} else if providerName == "" {
			fail(c, http.StatusServiceUnavailable, "unavailable", "The instance outbound provider is not configured.")
			return
		} else if requested != providerName {
			fail(c, http.StatusUnprocessableEntity, "provider_mismatch", "This instance sends through "+providerName+"; select a provider row with provider_id to send through "+requested+".")
			return
		}
		providerName = requested
	}
	if sending && providerName == "" {
		fail(c, http.StatusServiceUnavailable, "unavailable", "No outbound provider is configured for this domain.")
		return
	}
	region := req.Region
	if region == nil && selected != nil {
		region = selected.Region
	}
	if region != nil {
		trimmed := strings.ToLower(strings.TrimSpace(*region))
		if trimmed == "" || len(trimmed) > 64 {
			fail(c, http.StatusBadRequest, "invalid_region", "region must be a non-empty value of at most 64 characters.")
			return
		}
		region = &trimmed
	}

	var selectedID *string
	if selected != nil {
		selectedID = &selected.ID
	}
	d, rerr := h.insertDomainWithFlags(c.Request.Context(), projectID, req.Name, sending, receiving, providerName, selectedID, region, actorOf(c))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	if len(chain) > 0 {
		updated, err := h.store.SetDomainProviderChain(c.Request.Context(), projectID, d.ID, chain, actorOf(c))
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save the domain's provider chain. Try again shortly.")
			return
		}
		d = updated
	}
	c.JSON(http.StatusCreated, h.domainJSON(d, 0))
}

// decodeUpdateDomain reads fields raw so omitted (keep), explicit null
// (clear, provider_id / provider_chain only) and a value stay distinct. At
// least one of provider_id, provider_chain, sending, receiving or
// mta_sts_mode must be present.
func decodeUpdateDomain(c *gin.Context) (updateDomainRequest, bool) {
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return updateDomainRequest{}, false
	}
	if len(data) > 1<<20 {
		fail(c, http.StatusRequestEntityTooLarge, "request_too_large", "The request body exceeds the 1 MiB limit.")
		return updateDomainRequest{}, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid domain JSON.")
		return updateDomainRequest{}, false
	}
	var req updateDomainRequest
	if field, present := probe["provider_id"]; present {
		req.HasProvider = true
		if string(field) == "null" {
			req.Clear = true
		} else {
			var id string
			if err := json.Unmarshal(field, &id); err != nil || strings.TrimSpace(id) == "" {
				fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id must be a provider id or null.")
				return updateDomainRequest{}, false
			}
			req.ProviderID = strings.TrimSpace(id)
		}
	}
	if field, present := probe["provider_chain"]; present {
		req.HasChain = true
		if string(field) == "null" {
			req.Chain = []string{}
		} else if err := json.Unmarshal(field, &req.Chain); err != nil {
			fail(c, http.StatusBadRequest, "invalid_provider_chain", "provider_chain must be an array of provider ids or null.")
			return updateDomainRequest{}, false
		}
	}
	for _, tc := range []struct {
		name string
		set  func(*bool)
	}{
		{"sending", func(b *bool) { req.Sending = b }},
		{"receiving", func(b *bool) { req.Receiving = b }},
	} {
		field, present := probe[tc.name]
		if !present {
			continue
		}
		var v bool
		if err := json.Unmarshal(field, &v); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", tc.name+" must be a boolean.")
			return updateDomainRequest{}, false
		}
		tc.set(&v)
	}
	if field, present := probe["mta_sts_mode"]; present {
		var mode string
		if err := json.Unmarshal(field, &mode); err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "mta_sts_mode must be a string.")
			return updateDomainRequest{}, false
		}
		mode = strings.ToLower(strings.TrimSpace(mode))
		if !store.ValidMtaStsMode(mode) {
			fail(c, http.StatusBadRequest, "invalid_mta_sts_mode", "mta_sts_mode must be off, testing or enforce.")
			return updateDomainRequest{}, false
		}
		req.MtaStsMode = &mode
	}
	if !req.HasProvider && !req.HasChain && req.Sending == nil && req.Receiving == nil && req.MtaStsMode == nil {
		fail(c, http.StatusBadRequest, "invalid_request", "Send at least one of provider_id, provider_chain, sending, receiving or mta_sts_mode.")
		return updateDomainRequest{}, false
	}
	return req, true
}

func (h *handlers) updateDomain(c *gin.Context) {
	req, ok := decodeUpdateDomain(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	projectID, domainID := keyOf(c).ProjectID, c.Param("id")
	d, err := h.store.GetDomain(ctx, projectID, domainID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	updated := d
	if req.HasProvider || req.HasChain {
		// Validate the chain first: every entry must name a provider in
		// this project regardless of which path below stores it.
		var chain []string
		var chainRows map[string]store.Provider
		if req.HasChain {
			resolved, rows, rerr := h.resolveProviderChain(ctx, projectID, req.Chain)
			if rerr != nil {
				fail(c, rerr.status, rerr.code, rerr.msg)
				return
			}
			chain, chainRows = resolved, rows
		}
		// Both fields together must agree: a clearing provider_id cannot
		// coexist with a selecting chain, and a selecting provider_id
		// must be the chain's primary.
		if req.HasProvider && req.HasChain {
			if req.Clear && len(chain) > 0 {
				fail(c, http.StatusBadRequest, "invalid_provider_chain", "provider_id clears the selection while provider_chain selects a provider; send one or the other.")
				return
			}
			if !req.Clear && len(chain) > 0 && chain[0] != req.ProviderID {
				fail(c, http.StatusBadRequest, "invalid_provider_chain", "provider_id must name the first entry of provider_chain.")
				return
			}
		}
		// The full provider-setting path (pending reset, DKIM generation)
		// runs for an explicit provider_id change and for a chain whose
		// primary differs from the current selection. A chain edit that
		// keeps the primary only rewrites the chain column.
		viaSetProvider := req.HasProvider
		if req.HasChain && len(chain) > 0 && !viaSetProvider {
			viaSetProvider = d.ProviderID == nil || *d.ProviderID != chain[0]
		}
		if viaSetProvider {
			var providerID, providerType, region *string
			region = d.Region
			effectiveChain := []string{}
			switch {
			case req.HasChain && len(chain) > 0:
				p := chainRows[chain[0]]
				providerID = &p.ID
				providerType = &p.Type
				if p.Type == "ses" || p.Type == "sesv2" {
					region = p.Region
				}
				effectiveChain = chain
			case !req.Clear:
				p, err := h.store.GetProvider(ctx, projectID, req.ProviderID)
				if errors.Is(err, store.ErrNotFound) {
					fail(c, http.StatusBadRequest, "invalid_provider_id", "provider_id does not name a provider in this project.")
					return
				}
				if err != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
					return
				}
				providerID = &p.ID
				providerType = &p.Type
				if p.Type == "ses" || p.Type == "sesv2" {
					region = p.Region
				}
			case h.outboundProvider != "":
				// Clearing the selection falls back to the instance provider.
				providerType = &h.outboundProvider
			}
			var sealed []byte
			var publicKey *string
			if (providerType == nil || (*providerType != "ses" && *providerType != "postmark" && *providerType != "mailgun" && *providerType != "brevo" && *providerType != "scaleway" && *providerType != "sesv2" && *providerType != "cloudflare" && *providerType != "resend" && *providerType != "sendgrid" && *providerType != "mailjet" && *providerType != "sparkpost" && *providerType != "gmail" && *providerType != "msgraph" && *providerType != "acs" && *providerType != "mailersend")) && d.DKIMPrivateEncrypted == nil {
				generated, public, err := generateDKIMWith(h.secretKeyring, h.secretKey)
				if err != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Domain keys cannot be generated with this configuration.")
					return
				}
				sealed = generated
				publicKey = &public
			}
			updated, err = h.store.SetDomainProvider(ctx, projectID, domainID, providerID, providerType, region, sealed, publicKey, effectiveChain, actorOf(c))
		} else {
			updated, err = h.store.SetDomainProviderChain(ctx, projectID, domainID, chain, actorOf(c))
		}
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
			return
		}
	}
	if req.Sending != nil || req.Receiving != nil {
		sending, receiving := updated.Sending, updated.Receiving
		if req.Sending != nil {
			sending = *req.Sending
		}
		if req.Receiving != nil {
			receiving = *req.Receiving
		}
		if !sending && !receiving {
			fail(c, http.StatusBadRequest, "invalid_domain_switches", "A domain must send or receive mail: turn at least one of sending and receiving on.")
			return
		}
		enablingSending := sending && !updated.Sending
		updated, err = h.store.UpdateDomainFlags(ctx, projectID, domainID, sending, receiving, actorOf(c))
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
			return
		}
		if enablingSending && updated.Provider == nil && h.outboundProvider != "" {
			providerType := h.outboundProvider
			var sealed []byte
			var publicKey *string
			if (providerType == "smtp" || providerType == "direct") && updated.DKIMPrivateEncrypted == nil {
				generated, public, gerr := generateDKIMWith(h.secretKeyring, h.secretKey)
				if gerr != nil {
					fail(c, http.StatusServiceUnavailable, "unavailable", "Domain keys cannot be generated with this configuration.")
					return
				}
				sealed = generated
				publicKey = &public
			}
			updated, err = h.store.SetDomainProvider(ctx, projectID, domainID, nil, &providerType, updated.Region, sealed, publicKey, updated.ProviderChain, actorOf(c))
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain provider. Try again shortly.")
				return
			}
		}
	}
	if req.MtaStsMode != nil {
		updated, err = h.store.SetDomainMtaStsMode(ctx, projectID, domainID, *req.MtaStsMode, actorOf(c))
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
			return
		}
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the domain. Try again shortly.")
			return
		}
	}
	c.JSON(http.StatusOK, h.domainJSON(updated, 0))
}

func (h *handlers) listDomains(c *gin.Context) {
	ds, err := h.store.ListDomains(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list domains. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, d := range ds {
		data = append(data, h.domainJSON(d, h.domainFoundCount(d)))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

// domainWithRecords reads the domain and runs the live DNS check without
// recording it — the read path behind GET /v1/domains/:id/records and
// GET /resend/domains/:id.
func (h *handlers) domainWithRecords(ctx context.Context, projectID, domainID string) (store.Domain, []gin.H, int, bool, *requestError) {
	d, err := h.store.GetDomain(ctx, projectID, domainID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Domain{}, nil, 0, false, &requestError{status: http.StatusNotFound, code: "not_found", msg: "There is no domain with that id in this project."}
	}
	if err != nil {
		return store.Domain{}, nil, 0, false, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the domain. Try again shortly."}
	}
	records, found, lookupFailed := checkRecords(ctx, d, h.outboundProvider, h.mxHost(), h.lookupTXT, h.lookupMX)
	if lookupFailed {
		// The live count is meaningless mid-outage; the stored status
		// stands, so report the found count it implies.
		found = h.domainFoundCount(d)
	}
	return d, records, found, lookupFailed, nil
}

// checkAndMarkDomain is the verify path: live DNS check, then the status is
// persisted with its domain.* event. A failed lookup on a required record
// persists nothing: a resolver outage must neither verify a domain nor
// downgrade a verified one to failing.
func (h *handlers) checkAndMarkDomain(ctx context.Context, projectID, domainID string) (store.Domain, []gin.H, int, *requestError) {
	d, records, found, lookupFailed, rerr := h.domainWithRecords(ctx, projectID, domainID)
	if rerr != nil {
		return store.Domain{}, nil, 0, rerr
	}
	if lookupFailed {
		return d, records, found, nil
	}
	status := "failing"
	if found == requiredRecordCount(records) {
		status = "verified"
	}
	if err := h.store.MarkDomainChecked(ctx, domainID, status); err != nil {
		return store.Domain{}, nil, 0, &requestError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not save the DNS check. Try again shortly."}
	}
	d.Status = status
	now := time.Now()
	d.CheckedAt = &now
	return d, records, found, nil
}

func (h *handlers) domainRecords(c *gin.Context) {
	d, records, found, _, rerr := h.domainWithRecords(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusOK, gin.H{"domain": h.domainJSON(d, found), "records": records, "instructions": h.domainInstructions(d)})
}

func (h *handlers) verifyDomain(c *gin.Context) {
	d, records, found, rerr := h.checkAndMarkDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if rerr != nil {
		fail(c, rerr.status, rerr.code, rerr.msg)
		return
	}
	c.JSON(http.StatusOK, gin.H{"domain": h.domainJSON(d, found), "records": records, "instructions": h.domainInstructions(d)})
}

func (h *handlers) deleteDomain(c *gin.Context) {
	err := h.store.DeleteDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrInUse) {
		fail(c, http.StatusConflict, "domain_in_use", "Mail from this domain is still scheduled, queued or sending. Wait for it to finish or cancel it, then delete the domain.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the domain. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

// mtaStsMaxAgeSeconds is the published policy lifetime: seven days.
const mtaStsMaxAgeSeconds = 604800

// mtaStsPolicy renders the RFC 8461 policy for a domain whose mode is
// testing or enforce. When Herald's built-in MX listener is configured,
// emit its exact hostname unless already matched by *.<domain>.
func mtaStsPolicy(d store.Domain, mxHost string) string {
	mxPattern := "*." + d.Name
	if mx := dnscheck.NormalizeMXHost(mxHost); mx != "" {
		suffix := "." + strings.ToLower(d.Name)
		if !strings.HasSuffix(mx, suffix) || strings.Contains(strings.TrimSuffix(mx, suffix), ".") {
			mxPattern = mx
		}
	}
	return fmt.Sprintf("v=STSv1\nmode: %s\nmx: %s\nmax_age: %d\n", d.MtaStsMode, mxPattern, mtaStsMaxAgeSeconds)
}

// getDomainMtaStsPolicy serves the text a reverse proxy publishes at
// https://mta-sts.<domain>/.well-known/mta-sts.txt. The helper only renders
// the policy for this domain; pointing DNS and the proxy at herald is the
// operator's step (see the operation description in api/openapi.yaml).
func (h *handlers) getDomainMtaStsPolicy(c *gin.Context) {
	d, err := h.store.GetDomain(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	if !d.Receiving {
		fail(c, http.StatusConflict, "domain_not_receiving", "MTA-STS policies are only published for receiving domains; turn receiving on for this domain first.")
		return
	}
	if d.MtaStsMode == "" || d.MtaStsMode == "off" {
		fail(c, http.StatusNotFound, "not_found", "MTA-STS is not enabled for this domain; set mta_sts_mode to testing or enforce first.")
		return
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(mtaStsPolicy(d, h.mxHost())))
}

func domainHealthCheckJSON(c store.DomainHealthCheck) gin.H {
	blocklisted := c.Blocklisted
	if blocklisted == nil {
		blocklisted = []string{}
	}
	return gin.H{"id": c.ID, "domain_id": c.DomainID, "checked_at": c.CheckedAt,
		"dns_drift": c.DNSDrift, "records_found": c.RecordsFound, "records_required": c.RecordsRequired,
		"blocklisted": blocklisted}
}

// listDomainHealthHistory pages one domain's daily health-check snapshots
// newest first. A domain outside this project is a 404, like every other
// domain-scoped read.
func (h *handlers) listDomainHealthHistory(c *gin.Context) {
	ctx := c.Request.Context()
	projectID, domainID := keyOf(c).ProjectID, c.Param("id")
	if _, err := h.store.GetDomain(ctx, projectID, domainID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no domain with that id in this project.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the domain. Try again shortly.")
		return
	}
	checks, next, err := h.store.ListDomainHealthChecks(ctx, projectID, domainID, c.Query("cursor"), pageLimit(c))
	if errors.Is(err, store.ErrInvalidCursor) {
		fail(c, http.StatusBadRequest, "invalid_cursor", "That cursor is unknown or belongs to another domain.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list the domain's health history. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, check := range checks {
		data = append(data, domainHealthCheckJSON(check))
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "next_cursor": nullable(next)})
}

func (h *handlers) registerDomainRoutes(v1 *gin.RouterGroup) {
	v1.POST("/domains", need(apikey.DomainsWrite), h.createDomain)
	v1.PATCH("/domains/:id", need(apikey.DomainsWrite), h.updateDomain)
	v1.GET("/domains", need(apikey.DomainsRead), h.listDomains)
	v1.DELETE("/domains/:id", need(apikey.DomainsWrite), h.deleteDomain)
	v1.GET("/domains/:id/records", need(apikey.DomainsRead), h.domainRecords)
	v1.GET("/domains/:id/health-history", need(apikey.DomainsRead), h.listDomainHealthHistory)
	v1.GET("/domains/:id/mta-sts.txt", need(apikey.DomainsRead), h.getDomainMtaStsPolicy)
	v1.POST("/domains/:id/verify", need(apikey.DomainsWrite), h.verifyDomain)
	v1.POST("/domains/:id/dns-sync/cloudflare", need(apikey.DomainsWrite), h.syncDomainCloudflareDNS)
	h.registerDomainTrackingRoutes(v1)
}
