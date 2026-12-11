// Package api is herald's HTTP surface (Gin).
//
// api/openapi.yaml is the contract: every /v1 route registered here must be
// an operation there (TestRoutesAreInTheSpec), and works end to end before it
// is registered. Each feature keeps its handlers in its own file and adds its
// routes in New, guarded by need(scope).
package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/migrations"
)

type Deps struct {
	Log             *slog.Logger
	DB              *pgxpool.Pool
	Store           *store.Store
	SecretKey       secret.Key
	InboundMaxBytes int64
	WebhookGuard    *netguard.Guard
	// AttachmentGuard guards caller-supplied attachment URLs; nil falls back
	// to WebhookGuard, so one operator allowlist covers both fetches.
	AttachmentGuard  *netguard.Guard
	OutboundProvider string
	LookupTXT        func(context.Context, string) ([]string, error)
}

type handlers struct {
	log              *slog.Logger
	store            *store.Store
	secretKey        secret.Key
	inboundMaxBytes  int64
	webhookGuard     *netguard.Guard
	attachmentGuard  *netguard.Guard
	outboundProvider string
	lookupTXT        func(context.Context, string) ([]string, error)
}

const defaultInboundMaxBytes int64 = 40 << 20 // 40 MiB

func New(d Deps) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.HandleMethodNotAllowed = true
	r.Use(requestID(), accessLog(d.Log), recovery(d.Log))
	r.NoRoute(func(c *gin.Context) { fail(c, http.StatusNotFound, "not_found", "There is no such route.") })
	r.NoMethod(func(c *gin.Context) {
		fail(c, http.StatusMethodNotAllowed, "method_not_allowed", "This route does not take "+c.Request.Method+".")
	})

	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/readyz", ready(d))

	// The public API. Every route here is in api/openapi.yaml and backed by
	// the store; TestRoutesAreInTheSpec keeps the contract honest.
	v1 := r.Group("/v1", authenticate(d.Log, d.Store))
	inboundMaxBytes := d.InboundMaxBytes
	if inboundMaxBytes <= 0 {
		inboundMaxBytes = defaultInboundMaxBytes
	}
	webhookGuard := d.WebhookGuard
	if webhookGuard == nil {
		webhookGuard = netguard.NewDefault()
	}
	lookupTXT := d.LookupTXT
	if lookupTXT == nil {
		lookupTXT = lookupTXTs
	}
	attachmentGuard := d.AttachmentGuard
	if attachmentGuard == nil {
		attachmentGuard = webhookGuard
	}
	h := &handlers{log: d.Log, store: d.Store, secretKey: d.SecretKey, inboundMaxBytes: inboundMaxBytes, webhookGuard: webhookGuard, attachmentGuard: attachmentGuard, outboundProvider: strings.ToLower(d.OutboundProvider), lookupTXT: lookupTXT}
	h.registerEmailRoutes(v1)
	h.registerEventRoutes(v1)
	h.registerInboundRoutes(v1)
	h.registerSuppressionRoutes(v1)
	h.registerWebhookRoutes(v1)
	h.registerDomainRoutes(v1)
	h.registerAPIKeyRoutes(v1)

	// The Resend compatibility surface speaks Resend's request/response
	// shapes over the same store paths. Same apiKey auth, same scopes —
	// dashboard sessions are not accepted here.
	resend := r.Group("/resend", authenticateWith(d.Log, d.Store, resendFail))
	h.registerResendRoutes(resend)

	return r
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
