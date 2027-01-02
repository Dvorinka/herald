// Package api is herald's HTTP surface (Gin).
//
// api/openapi.yaml is the contract: every /v1 route registered here must be
// an operation there (TestRoutesAreInTheSpec), and works end to end before it
// is registered. Each feature keeps its handlers in its own file and adds its
// routes in New, guarded by need(scope).
package api

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/trace"

	openapi "github.com/Dvorinka/herald/api"
	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/oidc"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/migrations"
	"github.com/Dvorinka/herald/web"
)

type Deps struct {
	Log             *slog.Logger
	DB              *pgxpool.Pool
	Store           *store.Store
	SecretKey       secret.Key
	SecretKeyring   *secret.Keyring
	InboundMaxBytes int64
	WebhookGuard    *netguard.Guard
	// AttachmentGuard guards caller-supplied attachment URLs; nil falls back
	// to WebhookGuard, so one operator allowlist covers both fetches.
	AttachmentGuard  *netguard.Guard
	OutboundProvider string
	LookupTXT        func(context.Context, string) ([]string, error)
	// LookupMX resolves MX records for receiving-domain verification;
	// nil uses the default resolver. Tests inject a fake.
	LookupMX func(context.Context, string) ([]*net.MX, error)
	// LookupCNAME resolves a custom tracking domain's CNAME target;
	// nil uses the default resolver. Tests inject a fake.
	LookupCNAME func(context.Context, string) (string, error)
	// LookupCAA resolves a tracking domain's CAA records for verification
	// visibility; nil uses the default resolver.
	LookupCAA func(context.Context, string) ([]string, error)
	// WebFS is the dashboard asset tree (its index.html at the root);
	// nil embeds web/dist from the production build (web/webui.go).
	WebFS               fs.FS
	SESTopicARN         string
	SoftBounceThreshold int
	BounceDomain        string
	// FeedbackHTTPClient overrides the SSRF-guarded client used for SNS
	// certificate fetches and subscription confirmation; tests inject a fake.
	FeedbackHTTPClient *http.Client
	// SESS3Endpoint overrides the AWS S3 endpoint a ses inbound source
	// reads receipt objects from (path-style addressing against it);
	// empty means AWS S3 virtual-hosted style derived from the source's
	// region. Tests point it at a fake S3 server.
	SESS3Endpoint string
	// PublicURL is the instance base URL for public pages (double opt-in
	// confirmation, preference center, one-click unsubscribe links).
	// Empty disables link-building features.
	PublicURL string
	// RateLimitKeyPerMinute and RateLimitProjectPerMinute size the token
	// buckets in requests per minute; zero disables that bucket.
	RateLimitKeyPerMinute     int
	RateLimitProjectPerMinute int
	// CallbackRateLimitPerMinute caps unauthenticated provider
	// callback POSTs per client IP (feedback webhooks, provider
	// inbound, SMS inbound/status, token push); zero disables.
	CallbackRateLimitPerMinute int
	// SecureCookies marks dashboard cookies Secure even when the plain-HTTP
	// listener sits behind a reverse proxy whose public URL is HTTPS.
	SecureCookies bool
	// Version and the worker counts describe this process for
	// GET /v1/instance/health; cmd/herald fills them from its build version
	// and the background loops it started. Zero values report "dev" and
	// no workers.
	Version        string
	WorkersRunning int
	WorkersTotal   int
	// TrustedProxies lists reverse-proxy IPs/CIDRs whose forwarded-client
	// headers are trusted. Nil trusts none; unlike gin's default, herald
	// never trusts every peer because that makes client IPs spoofable.
	TrustedProxies []string
	// TracerProvider, when non-nil, adds a server span per /v1 request
	// (see trace.go). Nil — the default and the disabled-tracing case —
	// registers no tracing middleware at all.
	TracerProvider trace.TracerProvider
	// OIDC is the instance SSO configuration (issuer, client id/secret,
	// redirect URI) from the environment via cmd/herald. The zero value
	// disables SSO: the config route answers enabled:false and the login
	// and callback routes answer 404. The secret is never returned by
	// any route.
	OIDC oidc.Config
	// VAPID is the instance WebPush keypair/subject from env. Zero value
	// disables push sends (subscriptions/reads still work).
	VAPID pushprovider.Config
	// PushHTTPClient overrides the client FCM/APNs sender probes use;
	// tests inject a fake. Nil means the adapters' default client.
	PushHTTPClient *http.Client
	// Metrics, when non-nil, is the registry behind /metrics; cmd/herald
	// shares one with the outbox worker's provider observer so attempts
	// made outside HTTP still appear. Nil builds a fresh registry.
	Metrics *Metrics
	// Posture carries non-secret deployment metadata for GET /v1/instance/posture.
	Posture PostureConfig
	// AllowedDestinationPrefixes restricts outbound SMS/voice/OTP numbers to
	// the listed E.164 prefixes; empty allows every valid E.164 number.
	AllowedDestinationPrefixes []string
	// SMSDailyCap and VoiceDailyCap cap live SMS messages and voice calls a
	// project may create/queue per UTC day; zero disables the cap.
	SMSDailyCap   int
	VoiceDailyCap int
	// StrictCallbackAuth fails closed (401 callback_auth_required) on any
	// provider webhook/inbound/SMS callback whose row has no signing key,
	// public key, Basic Auth pair, or callback secret configured.
	StrictCallbackAuth bool
	// WebhookPQKeys lists active (first) and previous ML-DSA-65 signing keys
	// published by /.well-known/herald-webhook-keys.json and /v1/webhook-endpoints/public-keys.
	WebhookPQKeys []*pqc.MLDSAKeypair
	// AuditPQKey optionally signs audit chain checkpoints with ML-DSA-65.
	AuditPQKey *pqc.MLDSAKeypair
	// EncryptBodiesAtRestDefault reflects HERALD_ENCRYPT_BODIES_AT_REST.
	EncryptBodiesAtRestDefault bool
	// EnvFilePath is HERALD_ENV_FILE for atomic managed ENV file writeback.
	EnvFilePath string
	// InstanceEnvLookup reads bootstrap/process env for settings resolution (defaults to os.Getenv).
	InstanceEnvLookup func(string) string
	// CloudflareAPIBase overrides https://api.cloudflare.com/client/v4 for tests.
	CloudflareAPIBase string
	// MailboxOAuthAuthURL and MailboxOAuthTokenURL override Google/Microsoft OAuth endpoints for tests.
	MailboxOAuthAuthURL  string
	MailboxOAuthTokenURL string
}

type handlers struct {
	log                  *slog.Logger
	store                *store.Store
	secretKey            secret.Key
	secretKeyring        *secret.Keyring
	inboundMaxBytes      int64
	webhookGuard         *netguard.Guard
	attachmentGuard      *netguard.Guard
	outboundProvider     string
	lookupTXT            func(context.Context, string) ([]string, error)
	lookupMX             func(context.Context, string) ([]*net.MX, error)
	lookupCNAME          func(context.Context, string) (string, error)
	lookupCAA            func(context.Context, string) ([]string, error)
	sesTopicARN          string
	softBounceThreshold  int
	bounceDomain         string
	feedbackClient       *http.Client
	sesS3Endpoint        string
	secureCookies        bool
	version              string
	workersRunning       int
	workersTotal         int
	publicURL            string
	oidcCfg              oidc.Config
	oidcClient           *oidc.Client
	vapid                pushprovider.Config
	pushHTTPClient       *http.Client
	posture              PostureConfig
	allowedDestPrefixes  []string
	smsDailyCap          int
	voiceDailyCap        int
	strictCallbackAuth   bool
	webhookPQKeys        []*pqc.MLDSAKeypair
	auditPQKey           *pqc.MLDSAKeypair
	encryptBodiesDefault bool
	envFilePath          string
	envLookup            func(string) string
	sessionLimit         store.RateLimit
	cloudflareAPIBase    string
	mailboxOAuthAuthURL  string
	mailboxOAuthTokenURL string
	metrics              *Metrics
}

const defaultInboundMaxBytes int64 = 40 << 20 // 40 MiB

func New(d Deps) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	if err := r.SetTrustedProxies(d.TrustedProxies); err != nil {
		panic(err) // cmd validates operator config; an invalid Deps value is a programmer error
	}
	r.HandleMethodNotAllowed = true
	m := d.Metrics
	if m == nil {
		m = newMetrics()
	}
	m.setStore(d.Store)
	mw := []gin.HandlerFunc{requestID(), securityHeaders(d.SecureCookies)}
	if d.TracerProvider != nil {
		mw = append(mw, traceMiddleware(d.TracerProvider))
	}
	mw = append(mw, accessLog(d.Log), recovery(d.Log), m.middleware(), gzipMiddleware())
	r.Use(mw...)
	var webHandler gin.HandlerFunc
	if d.WebFS == nil {
		sub, err := fs.Sub(webui.FS, "dist")
		if err != nil {
			panic(err) // web/dist is embedded; Sub only fails on a bad pattern
		}
		webHandler = dashboardHandlerWithAssets(sub, embeddedDashboardAssets())
	} else {
		webHandler = dashboardHandler(d.WebFS)
	}
	r.NoRoute(webHandler)
	r.NoMethod(func(c *gin.Context) {
		fail(c, http.StatusMethodNotAllowed, "method_not_allowed", "This route does not take "+c.Request.Method+".")
	})

	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/readyz", ready(d))
	r.GET("/openapi.json", serveOpenAPI)
	r.HEAD("/openapi.json", serveOpenAPI)
	// Prometheus scrape surface (unauthenticated, like /healthz; keep it on
	// a private network or behind your scraper's own controls).
	r.GET("/metrics", m.handler())

	// The public API. Every route here is in api/openapi.yaml and backed by
	// the store; TestRoutesAreInTheSpec keeps the contract honest.
	secFlag := ""
	if d.SecureCookies {
		secFlag = "secure"
	}
	authMW := authenticateWithMetrics(d.Log, d.Store, store.RateLimit{
		KeyPerMinute:     d.RateLimitKeyPerMinute,
		ProjectPerMinute: d.RateLimitProjectPerMinute,
	}, fail, true, m, d.PublicURL, secFlag)
	inboundMaxBytes := d.InboundMaxBytes
	if inboundMaxBytes <= 0 {
		inboundMaxBytes = defaultInboundMaxBytes
	}
	largeBodyCap := max(inboundMaxBytes, int64(50<<20))
	v1 := r.Group("/v1", noStore(), bodySizeLimit(2<<20, largeBodyCap), authMW, agentAuditWrites(d.Log, d.Store))
	webhookGuard := d.WebhookGuard
	if webhookGuard == nil {
		webhookGuard = netguard.NewDefault()
	}
	lookupTXT := d.LookupTXT
	if lookupTXT == nil {
		lookupTXT = lookupTXTs
	}
	lookupMX := d.LookupMX
	if lookupMX == nil {
		lookupMX = lookupMXs
	}
	lookupCNAME := d.LookupCNAME
	if lookupCNAME == nil {
		lookupCNAME = lookupCNAMEs
	}
	lookupCAA := d.LookupCAA
	if lookupCAA == nil {
		lookupCAA = dnscheck.LookupCAA
	}
	attachmentGuard := d.AttachmentGuard
	if attachmentGuard == nil {
		attachmentGuard = webhookGuard
	}
	h := &handlers{log: d.Log, store: d.Store, secretKey: d.SecretKey, secretKeyring: d.SecretKeyring, inboundMaxBytes: inboundMaxBytes, webhookGuard: webhookGuard, attachmentGuard: attachmentGuard, outboundProvider: strings.ToLower(d.OutboundProvider), lookupTXT: lookupTXT, lookupMX: lookupMX, lookupCNAME: lookupCNAME, lookupCAA: lookupCAA, sesTopicARN: d.SESTopicARN, softBounceThreshold: d.SoftBounceThreshold, bounceDomain: d.BounceDomain, feedbackClient: d.FeedbackHTTPClient, sesS3Endpoint: d.SESS3Endpoint, secureCookies: d.SecureCookies, version: d.Version, workersRunning: d.WorkersRunning, workersTotal: d.WorkersTotal, publicURL: d.PublicURL, oidcCfg: d.OIDC, vapid: d.VAPID, pushHTTPClient: d.PushHTTPClient, posture: d.Posture, allowedDestPrefixes: d.AllowedDestinationPrefixes, smsDailyCap: d.SMSDailyCap, voiceDailyCap: d.VoiceDailyCap, strictCallbackAuth: d.StrictCallbackAuth, webhookPQKeys: d.WebhookPQKeys, auditPQKey: d.AuditPQKey, encryptBodiesDefault: d.EncryptBodiesAtRestDefault, envFilePath: d.EnvFilePath, envLookup: d.InstanceEnvLookup, cloudflareAPIBase: d.CloudflareAPIBase, mailboxOAuthAuthURL: d.MailboxOAuthAuthURL, mailboxOAuthTokenURL: d.MailboxOAuthTokenURL, sessionLimit: store.RateLimit{KeyPerMinute: d.RateLimitKeyPerMinute}, metrics: m}
	if d.OIDC.Enabled() {
		h.oidcClient = oidc.New(d.OIDC)
	}
	h.registerPublicRoutes(r)
	h.registerWellKnownWebhookKeysRoute(r)
	h.registerEmailRoutes(v1)
	h.registerInstanceRoutes(v1)
	h.registerEventRoutes(v1)
	h.registerAuditRoutes(v1)
	h.registerOperatorAuditRoutes(r)
	h.registerStatsRoutes(v1)
	h.registerBootstrapRoutes(v1)
	h.registerCostRoutes(v1)
	h.registerDmarcRoutes(v1)
	h.registerTlsrptRoutes(v1)
	h.registerInboundRoutes(v1)
	h.registerSuppressionRoutes(v1)
	h.registerContactRoutes(v1)
	h.registerConsentRoutes(v1)
	h.registerDeliverabilityRoutes(v1)
	h.registerInboundAddressRoutes(v1)
	h.registerInboundRouteRoutes(v1)
	h.registerAudienceRoutes(v1)
	h.registerOptInRoute(v1)
	h.registerBroadcastRoutes(v1)
	h.registerTriggerRoutes(v1)
	h.registerTrackingRoutes(v1)
	h.registerWebhookRoutes(v1)
	h.registerDomainRoutes(v1)
	h.registerSenderRoutes(v1)
	h.registerProviderRoutes(v1)
	h.registerDirectWarmupRoutes(v1)
	h.registerAPIKeyRoutes(v1)
	// Unauthenticated machine callbacks (provider feedback/inbound,
	// SMS inbound/status, token push) share one per-IP limiter.
	cb := r.Group("/", callbackRateLimitWithMetrics(d.Log, d.Store, d.CallbackRateLimitPerMinute, m))
	h.registerInboundSourceRoutes(v1, cb)
	h.registerInboundSourceOAuthRoutes(r)
	h.registerSESInboundRoute(cb)
	h.registerSendGridInboundRoute(cb)
	h.registerProviderInboundRoutes(cb)
	h.registerSMSRoutes(v1)
	h.registerSMSGatewayRoutes(r)
	h.registerSMSTwilioInboundRoute(cb)
	h.registerSMSVonageStatusRoute(cb)
	h.registerSMSProviderWebhookRoutes(cb)
	h.registerPushRoutes(v1)
	h.registerVerificationRoutes(v1)
	h.registerVoiceRoutes(v1, cb)
	h.registerRetentionRoutes(v1)
	h.registerInstanceSettingsRoutes(v1)
	h.registerSecuritySettingsRoutes(v1)
	h.registerThresholdRoutes(v1)
	h.registerCampaignRoutes(v1)
	h.registerUsageLimitRoutes(v1)
	h.registerProjectRoutes(v1)
	h.registerTemplateRoutes(v1)
	h.registerSearchRoutes(v1)
	h.registerProjectRateLimitRoutes(v1)
	h.registerAuthRoutes(r)
	h.registerOIDCRoutes(r)
	h.registerOAuthMCPRoutes(r, cb)
	h.registerMemberRoutes(r, v1)
	h.registerMCPRoutes(r, authMW)

	// Provider feedback arrives signed, not keyed: the SNS signature and the
	// configured topic ARN are the credentials.
	cb.POST("/feedback/ses", h.sesFeedback)

	// Postmark delivery events arrive unsigned (or with the row's
	// optional HTTP Basic Auth pair), not keyed: the provider row id in
	// the path, plus Basic Auth when configured, are the credentials.
	cb.POST("/v1/providers/postmark/webhook/:id", h.postmarkWebhook)

	// Mailgun delivery events arrive signed (HMAC-SHA256 of
	// timestamp+token with the row's signing key when one is stored),
	// not keyed: the provider row id in the path, plus the signature
	// when configured, are the credentials.
	cb.POST("/v1/providers/mailgun/webhook/:id", h.mailgunWebhook)

	// Brevo delivery events arrive the same way Postmark's do: the
	// provider row id in the path, plus the row's optional HTTP Basic
	// Auth pair when set, are the credentials.
	cb.POST("/v1/providers/brevo/webhook/:id", h.brevoWebhook)
	cb.POST("/v1/providers/sparkpost/webhook/:id", h.sparkpostWebhook)

	// SendGrid delivery events arrive signed (ECDSA P-256 over
	// timestamp+body with the row's configured public key when one is
	// stored), not keyed: the provider row id in the path, plus the
	// signature when configured, are the credentials.
	cb.POST("/v1/providers/sendgrid/webhook/:id", h.sendgridWebhook)

	// Resend delivery events arrive Svix-signed (svix-id/svix-timestamp/
	// svix-signature with the row's signing key when one is stored),
	// not keyed: the provider row id in the path, plus the signature
	// when configured, are the credentials.
	cb.POST("/v1/providers/resend/webhook/:id", h.resendWebhook)

	// Cloudflare Email Sending events arrive the same way Brevo's do
	// (Cloudflare publishes them to Queues; a forwarder posts them
	// here): the provider row id in the path, plus the row's optional
	// HTTP Basic Auth pair when set, are the credentials.
	cb.POST("/v1/providers/cloudflare/webhook/:id", h.cloudflareWebhook)

	// Scaleway TEM events arrive the same way: the provider row id in
	// the path, plus the row's optional HTTP Basic Auth pair when set.
	cb.POST("/v1/providers/scaleway/webhook/:id", h.scalewayWebhook)

	// Mailjet delivery events arrive as a JSON array, optionally behind
	// the row's HTTP Basic Auth pair, not keyed.
	cb.POST("/v1/providers/mailjet/webhook/:id", h.mailjetWebhook)

	// The Resend compatibility surface speaks Resend's request/response
	// shapes over the same store paths. Same apiKey auth, same scopes —
	// dashboard sessions are not accepted here.
	resend := r.Group("/resend", noStore(), bodySizeLimit(2<<20, largeBodyCap), authenticateWithMetrics(d.Log, d.Store, store.RateLimit{
		KeyPerMinute:     d.RateLimitKeyPerMinute,
		ProjectPerMinute: d.RateLimitProjectPerMinute,
	}, resendFail, false, m), agentAuditWrites(d.Log, d.Store))
	h.registerResendRoutes(resend)

	return r
}

// serveOpenAPI answers /openapi.json with pre-compressed gzip and identity
// variants, per-encoding strong ETags, Vary: Accept-Encoding and HEAD/304
// support (token-wise If-None-Match parsing).
func serveOpenAPI(c *gin.Context) {
	data := openapi.JSONBytes()
	etag := openapi.ETag()
	gzipEncoded := acceptsGzip(c.GetHeader("Accept-Encoding"))
	if gzipEncoded {
		data = openapi.JSONGzip()
		etag = openapi.ETagGzip()
	}
	c.Header("ETag", etag)
	c.Header("Cache-Control", "public, max-age=300")
	c.Header("Vary", "Accept-Encoding")
	if gzipEncoded {
		c.Header("Content-Encoding", "gzip")
	}
	if etagMatches(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	c.Header("Content-Type", "application/json; charset=utf-8")
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Length", strconv.Itoa(len(data)))
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", data)
}

// ready is 200 when the database answers and is fully migrated, so a load
// balancer only sends traffic to an instance that can serve it.
func ready(d Deps) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := d.DB.Ping(ctx); err != nil {
			d.Log.WarnContext(ctx, "not ready", "reason", "database", "error", err)
			fail(c, http.StatusServiceUnavailable, "not_ready", "The database is not reachable.")
			return
		}
		pending, err := migrations.Pending(ctx, d.DB)
		if err != nil {
			d.Log.WarnContext(ctx, "not ready", "reason", "migrations", "error", err)
			fail(c, http.StatusServiceUnavailable, "not_ready", "Could not read the migration state.")
			return
		}
		if pending {
			fail(c, http.StatusServiceUnavailable, "not_ready", "The database needs migrating: run `herald migrate up`.")
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	}
}
