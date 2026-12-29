package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/store"
)

func postmarkBaseURL(p store.Provider) string {
	if p.Host != nil {
		return strings.TrimSpace(*p.Host)
	}
	return ""
}

// providerTransport builds the outbound transport for a stored row the
// same way the outbox worker does (internal/outbox buildProvider).
// httpClient and guard must be netguard-guarded so tenant-supplied base URL
// overrides, SMTP hosts, and MX records cannot reach internal or link-local endpoints.
func providerTransport(p store.Provider, creds store.ProviderCredentials, httpClient *http.Client, guard *netguard.Guard) (provider.Tester, error) {
	if guard == nil {
		guard = netguard.NewDefault()
	}
	switch p.Type {
	case "ses":
		region := ""
		if p.Region != nil {
			region = *p.Region
		}
		return provider.NewSES(region, creds.AccessKeyID, creds.SecretAccessKey)
	case "sesv2":
		region := ""
		if p.Region != nil {
			region = *p.Region
		}
		return provider.NewSESv2(provider.SESv2Config{
			Region: region, AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "smtp":
		host := ""
		if p.Host != nil {
			host = *p.Host
		}
		port := 587
		if p.Port != nil {
			port = *p.Port
		}
		security := "starttls"
		if p.Security != nil && *p.Security != "" {
			security = *p.Security
		}
		helo := "localhost"
		if p.HELO != nil && *p.HELO != "" {
			helo = *p.HELO
		}
		return provider.NewSMTP("smtp", provider.SMTPConfig{
			Host: host, Port: port, Username: creds.Username, Password: creds.Password, Security: security, HELO: helo,
			DialContext: guard.DialContext,
		})
	case "postmark":
		return provider.NewPostmark(provider.PostmarkConfig{
			ServerToken: creds.ServerToken, MessageStream: creds.MessageStream, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "mailgun":
		return provider.NewMailgun(provider.MailgunConfig{
			APIKey: creds.APIKey, Domain: creds.Domain, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "brevo":
		return provider.NewBrevo(provider.BrevoConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "mailjet":
		return provider.NewMailjet(provider.MailjetConfig{
			APIKey: creds.APIKey, SecretKey: creds.SigningKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "scaleway":
		return provider.NewScaleway(provider.ScalewayConfig{
			APIKey: creds.APIKey, ProjectID: creds.ProjectID, Region: strPtrValue(p.Region), BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "direct":
		helo := "localhost"
		if p.HELO != nil && *p.HELO != "" {
			helo = *p.HELO
		}
		return provider.NewDirect(provider.DirectConfig{HELO: helo, Guard: guard})
	case "cloudflare":
		return provider.NewCloudflare(provider.CloudflareConfig{
			APIToken: creds.APIToken, AccountID: creds.AccountID, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "resend":
		return provider.NewResend(provider.ResendConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "sendgrid":
		return provider.NewSendGrid(provider.SendGridConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "sparkpost":
		return provider.NewSparkPost(provider.SparkPostConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "gmail":
		return provider.NewGmail(provider.GmailConfig{
			AccessToken: creds.AccessToken, User: creds.UserID, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "msgraph":
		return provider.NewMSGraph(provider.MSGraphConfig{
			AccessToken: creds.AccessToken, User: creds.UserID, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "mailersend":
		return provider.NewMailerSend(provider.MailerSendConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p), HTTPClient: httpClient,
		})
	case "acs":
		// The ACS adapter deliberately has no Tester: the data-plane key
		// has no free probe endpoint, so a connection test would be fake.
		return nil, fmt.Errorf("acs has no connection-test endpoint; the key is proven at first send")
	default:
		return nil, fmt.Errorf("unknown provider type %q", p.Type)
	}
}

func (h *handlers) testProviderConnection(c *gin.Context) {
	start := time.Now()
	p, err := h.store.GetProvider(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
		return
	}
	// A failed probe is a normal 200 result (ok:false), like domain
	// verification; only routing errors above use the error envelope.
	result := func(ok bool, detail string) {
		body := gin.H{"provider_id": p.ID, "ok": ok, "latency_ms": time.Since(start).Milliseconds()}
		if detail != "" {
			runes := []rune(detail)
			if len(runes) > 512 {
				detail = string(runes[:512])
			}
			body["detail"] = detail
		}
		c.JSON(http.StatusOK, body)
	}
	creds, err := h.openCredentials(p)
	if err != nil {
		result(false, "Provider credentials cannot be read with this instance key.")
		return
	}
	transport, err := providerTransport(p, creds, h.webhookGuard.HTTPClient(30*time.Second), h.webhookGuard)
	if err != nil {
		result(false, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
	defer cancel()
	if err := transport.TestConnection(ctx); err != nil {
		result(false, err.Error())
		return
	}
	result(true, "")
}
