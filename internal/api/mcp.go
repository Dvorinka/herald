package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/id"
	agentmcp "github.com/Dvorinka/herald/internal/mcp"
)

// routerMCPClient executes MCP tool calls through the same Gin engine with
// the caller's original credentials and project header. The internal request
// passes through authenticate/need and the agent audit middleware exactly
// once, so scopes, tenant isolation and auditing are identical to any other
// API client.
type routerMCPClient struct {
	engine      http.Handler
	headers     http.Header
	remoteAddr  string
	uiBase      string
	clientName  string
	maxRawBytes int64
}

func (c *routerMCPClient) UIBase() string { return c.uiBase }

func (c *routerMCPClient) Do(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	return c.do(ctx, method, path, query, body, extra, agentmcp.MaxResponseBytesForLimit())
}

func (c *routerMCPClient) DoRaw(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	limit := c.maxRawBytes
	if limit <= 0 {
		limit = agentmcp.DefaultMaxRawBytes
	}
	return c.do(ctx, method, path, query, body, extra, limit)
}

func (c *routerMCPClient) do(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string, limit int64) (int, []byte, error) {
	target := "http://herald.internal" + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.RemoteAddr = c.remoteAddr
	for _, h := range []string{"Authorization", "Herald-Project", "Cookie", "X-Herald-CSRF"} {
		if v := c.headers.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	req.Header.Set("X-Herald-Client", c.clientName)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	rec := &memoryResponseWriter{header: http.Header{}}
	c.engine.ServeHTTP(rec, req)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	out := rec.buf.Bytes()
	if int64(len(out)) > limit {
		return status, out, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return status, out, nil
}

// memoryResponseWriter captures one in-process Gin response.
type memoryResponseWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func (w *memoryResponseWriter) Header() http.Header { return w.header }
func (w *memoryResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *memoryResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(p)
}
func (w *memoryResponseWriter) Flush() {}

// registerMCPRoutes mounts the streamable HTTP MCP endpoint at /mcp behind
// the same authenticate middleware as /v1. POST carries JSON-RPC messages
// (single JSON response), notifications answer 202, DELETE ends a session,
// GET is 405 because this server offers no server-initiated SSE stream.
func (h *handlers) registerMCPRoutes(r *gin.Engine, authMW gin.HandlerFunc) {
	post := func(c *gin.Context) {
		if key := keyOf(c); key.ID != "" {
			if err := h.store.TouchAPIKeyMCP(c.Request.Context(), key.ID); err != nil {
				h.log.WarnContext(c.Request.Context(), "touch mcp key", "error", err, "request_id", c.GetString(ctxRequestID))
			}
		}
		if ct := c.GetHeader("Content-Type"); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
			c.Header("Content-Type", "application/json")
			c.JSON(http.StatusUnsupportedMediaType, map[string]any{
				"jsonrpc": "2.0", "id": nil,
				"error": map[string]any{"code": -32600, "message": "invalid request: Content-Type must be application/json"},
			})
			return
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, 2<<20))
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid_request", "Could not read the MCP request body.")
			return
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			c.Header("Content-Type", "application/json")
			c.JSON(http.StatusBadRequest, map[string]any{
				"jsonrpc": "2.0", "id": nil,
				"error": map[string]any{"code": -32600, "message": "invalid request: empty body"},
			})
			return
		}
		var msg struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		rawLimit := h.inboundMaxBytes
		if rawLimit <= 0 {
			rawLimit = defaultInboundMaxBytes
		}
		client := &routerMCPClient{
			engine:      r,
			headers:     c.Request.Header.Clone(),
			remoteAddr:  c.Request.RemoteAddr,
			uiBase:      h.mcpUIBase(c),
			clientName:  "herald-mcp/http",
			maxRawBytes: rawLimit,
		}
		s := &agentmcp.Server{Client: client, Version: h.version}
		resp, ok := s.HandleBytes(c.Request.Context(), body)
		if !ok {
			c.Status(http.StatusAccepted)
			return
		}
		out, err := json.Marshal(resp)
		if err != nil {
			fail(c, http.StatusInternalServerError, "internal_error", "Could not encode the MCP response.")
			return
		}
		if msg.Method == "initialize" && resp.Error == nil {
			c.Header("Mcp-Session-Id", id.New("mcps"))
		}
		c.Header("Content-Type", "application/json")
		c.Data(http.StatusOK, "application/json", out)
	}
	r.POST("/mcp", authMW, post)
	r.GET("/mcp", authMW, func(c *gin.Context) {
		c.Header("Allow", "POST, DELETE, OPTIONS")
		fail(c, http.StatusMethodNotAllowed, "method_not_allowed", "This MCP server uses POST for JSON-RPC requests; GET server streams are not offered.")
	})
	r.DELETE("/mcp", authMW, func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	r.OPTIONS("/mcp", func(c *gin.Context) {
		c.Header("Allow", "POST, DELETE, OPTIONS")
		c.Status(http.StatusNoContent)
	})
}

func (h *handlers) mcpUIBase(c *gin.Context) string {
	if base := strings.TrimRight(strings.TrimSpace(h.publicURL), "/"); base != "" {
		return base
	}
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := c.Request.Host
	if host == "" {
		host = "localhost:8080"
	}
	return scheme + "://" + host
}
