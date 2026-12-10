package api

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	ctxRequestID = "herald.request_id"
	ctxKey       = "herald.key"
)

// fail writes the error shape from api/openapi.yaml (#/components/schemas/Error)
// and stops the chain. Messages say what happened and what to do; they never
// carry secrets or internal details.
func fail(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"code":       code,
		"message":    message,
		"request_id": c.GetString(ctxRequestID),
	}})
}

var callerID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// requestID keeps a sane X-Request-Id from the caller or makes one, and
// echoes it so a report can be matched to a log line.
func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := c.GetHeader("X-Request-Id")
		if !callerID.MatchString(rid) {
			rid = id.New("req")
		}
		c.Set(ctxRequestID, rid)
		c.Header("X-Request-Id", rid)
		c.Next()
	}
}

// accessLog writes one line per request. It never logs headers or bodies:
// those carry keys and mail.
func accessLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		level := slog.LevelInfo
		if route == "/healthz" || route == "/readyz" {
			level = slog.LevelDebug // probes would drown everything else
		}
		attrs := []slog.Attr{
			slog.String("method", c.Request.Method),
			slog.String("route", route),
			slog.Int("status", c.Writer.Status()),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
			slog.String("request_id", c.GetString(ctxRequestID)),
		}
		if k, ok := c.Get(ctxKey); ok {
			if key, ok := k.(store.APIKey); ok {
				attrs = append(attrs, slog.String("project_id", key.ProjectID), slog.String("key_id", key.ID))
			}
		}
		log.LogAttrs(c.Request.Context(), level, "request", attrs...)
	}
}

// recovery turns a panic into a logged 500 in herald's error shape.
func recovery(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v) // the client went away; let net/http handle it
			}
			log.ErrorContext(c.Request.Context(), "panic",
				"error", fmt.Sprint(v), "stack", string(debug.Stack()), "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusInternalServerError, "internal_error", "Something went wrong on our side. Quote the request id if you report it.")
		}()
		c.Next()
	}
}

// authenticate resolves `Authorization: Bearer hk_...` to a project. The
// Herald-Project header, if sent, must name the key's own project. A key
// that passes auth then spends one token from each enabled rate-limit
// bucket; an empty bucket is a 429 with Retry-After, and consumes nothing.
func authenticate(log *slog.Logger, st *store.Store, lim store.RateLimit) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || !apikey.Plausible(token) {
			c.Header("WWW-Authenticate", `Bearer realm="herald"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "Send an API key as `Authorization: Bearer hk_...`.")
			return
		}
		key, err := st.Authenticate(c.Request.Context(), apikey.Hash(token))
		if errors.Is(err, store.ErrNotFound) {
			c.Header("WWW-Authenticate", `Bearer realm="herald", error="invalid_token"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "That API key is not valid, or it was revoked.")
			return
		}
		if err != nil {
			log.ErrorContext(c.Request.Context(), "authenticate", "error", err, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the API key. Try again shortly.")
			return
		}
		if p := c.GetHeader("Herald-Project"); p != "" && p != key.ProjectSlug {
			fail(c, http.StatusForbidden, "project_mismatch", "This API key belongs to project "+key.ProjectSlug+", not the one in Herald-Project.")
			return
		}
		c.Set(ctxKey, key)
		if lim.Enabled() {
			allowed, wait, err := st.AllowRate(c.Request.Context(), key.ProjectID, key.ID, lim)
			if err != nil {
				log.ErrorContext(c.Request.Context(), "rate limit", "error", err, "request_id", c.GetString(ctxRequestID))
				fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the rate limit. Try again shortly.")
				return
			}
			if !allowed {
				secs := int64(math.Ceil(wait.Seconds()))
				if secs < 1 {
					secs = 1
				}
				c.Header("Retry-After", strconv.FormatInt(secs, 10))
				fail(c, http.StatusTooManyRequests, "rate_limited", "Rate limit exceeded. Wait for the interval in the Retry-After header, then retry.")
				return
			}
		}
		c.Next()
	}
}

// need stops requests whose key lacks scope s. Use it on every /v1 route.
func need(s apikey.Scope) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !apikey.Allows(keyOf(c).Scopes, s) {
			fail(c, http.StatusForbidden, "forbidden", "This API key does not have the "+string(s)+" scope.")
			return
		}
		c.Next()
	}
}

// keyOf is the authenticated key: its ProjectID scopes every query.
func keyOf(c *gin.Context) store.APIKey {
	k, _ := c.Get(ctxKey)
	key, _ := k.(store.APIKey)
	return key
}
