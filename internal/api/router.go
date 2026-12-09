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
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/migrations"
)

type Deps struct {
	Log   *slog.Logger
	DB    *pgxpool.Pool
	Store *store.Store
}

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

	// The public API. Each feature registers its routes here as it ships,
	// for example: v1.POST("/emails", need(apikey.Send), h.sendEmail)
	v1 := r.Group("/v1", authenticate(d.Log, d.Store))
	_ = v1 // no /v1 operation has shipped yet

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
