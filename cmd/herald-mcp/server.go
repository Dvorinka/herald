package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// Minimal hand-rolled MCP server (no third-party MCP library is vendored):
// newline-delimited JSON-RPC 2.0 over stdio, one message per line. Supported
// methods: initialize, ping, tools/list, tools/call, and notifications/*
// (accepted and ignored). Requests are answered in arrival order; stdin EOF
// or context cancellation ends the loop.
//
// Error split, by where the failure lives:
//   - JSON-RPC errors for protocol problems: malformed JSON (-32700),
//     invalid request (-32600), unknown method (-32601) and unknown tool or
//     malformed tool arguments (-32602).
//   - Tool results with isError=true for failures inside a well-formed call:
//     herald API non-2xx responses (with the API's code and message) and
//     transport failures (herald unreachable). The MCP client sees a normal
//     tool result it can show the model, and the server stays up.
const (
	latestProtocolVersion = "2025-06-18"

	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

var supportedProtocolVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// negotiateProtocolVersion echoes a client version we speak; for anything
// else (including no version at all) it advertises our latest, and the
// client decides whether to proceed — the MCP negotiation rule.
func negotiateProtocolVersion(clientVersion string) string {
	for _, v := range supportedProtocolVersions {
		if clientVersion == v {
			return clientVersion
		}
	}
	return latestProtocolVersion
}

type server struct {
	client heraldClient
	stdin  io.Reader
	stdout io.Writer
}

// serve reads one JSON-RPC message per line until EOF. A final line without
// a trailing newline is still handled. stdout is written unbuffered (one
// Encode per response) so an interactive client never waits on a flush.
func (s *server) serve(ctx context.Context) error {
	r := bufio.NewReader(s.stdin)
	enc := json.NewEncoder(s.stdout)
	for {
		if ctx.Err() != nil {
			return nil
		}
		line, err := r.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			if resp, ok := s.handleLine(ctx, trimmed); ok {
				if encErr := enc.Encode(resp); encErr != nil {
					return encErr
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func errorResponse(id json.RawMessage, code int, message string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

func resultResponse(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

// handleLine parses and dispatches one line. The second return value is
// false for notifications and blank input, where no response is sent.
func (s *server) handleLine(ctx context.Context, line string) (*rpcResponse, bool) {
	if strings.HasPrefix(line, "[") {
		// MCP forbids JSON-RPC batches over stdio; reject, don't guess.
		return errorResponse(nil, codeInvalidRequest, "invalid request: batch requests are not supported"), true
	}
	var msg rpcMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return errorResponse(nil, codeParseError, "parse error: "+err.Error()), true
	}
	isNotification := len(msg.ID) == 0
	if msg.Method == "" {
		if isNotification {
			return nil, false
		}
		return errorResponse(msg.ID, codeInvalidRequest, "invalid request: missing method"), true
	}
	if strings.HasPrefix(msg.Method, "notifications/") {
		// notifications/initialized and friends need no response.
		return nil, false
	}
	switch msg.Method {
	case "initialize":
		if isNotification {
			return nil, false
		}
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(msg.Params, &params) // a missing params just yields our latest version
		return resultResponse(msg.ID, map[string]any{
			"protocolVersion": negotiateProtocolVersion(params.ProtocolVersion),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "herald-mcp", "version": version},
		}), true
	case "ping":
		if isNotification {
			return nil, false
		}
		return resultResponse(msg.ID, map[string]any{}), true
	case "tools/list":
		if isNotification {
			return nil, false
		}
		return resultResponse(msg.ID, map[string]any{"tools": toolList()}), true
	case "tools/call":
		if isNotification {
			return nil, false
		}
		var params toolCallParams
		if err := decodeArguments(msg.Params, &params); err != nil {
			return errorResponse(msg.ID, codeInvalidParams, err.Error()), true
		}
		result, rpcErr := s.callTool(ctx, params)
		if rpcErr != nil {
			return errorResponse(msg.ID, rpcErr.Code, rpcErr.Message), true
		}
		return resultResponse(msg.ID, result), true
	default:
		if isNotification {
			return nil, false
		}
		return errorResponse(msg.ID, codeMethodNotFound, "method not found: "+msg.Method), true
	}
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// decodeArguments unmarshals a JSON value into v, treating absent or null
// arguments as {}. Unknown argument fields are ignored (the advertised
// schemas are the contract); wrong types are reported to the caller.
func decodeArguments(raw json.RawMessage, v any) error {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("invalid params: %w", err)
	}
	return nil
}

func invalidParams(format string, args ...any) *rpcError {
	return &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf(format, args...)}
}

func (s *server) callTool(ctx context.Context, params toolCallParams) (any, *rpcError) {
	def, ok := toolByName(params.Name)
	if !ok {
		return nil, invalidParams("unknown tool %q", params.Name)
	}
	return def.call(s, ctx, params.Arguments)
}

// callAPI performs one herald call and folds the outcome into an MCP tool
// result: success carries the JSON body as structuredContent plus a short
// text summary; any failure (transport or non-2xx) is an isError result.
func (s *server) callAPI(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) any {
	status, respBody, err := s.client.do(ctx, method, path, query, body, extra)
	if err != nil {
		return toolErrorResult(err.Error())
	}
	if status < 200 || status >= 300 {
		return toolErrorResult(apiErrorText(status, respBody))
	}
	return toolSuccessResult(status, respBody)
}

func toolErrorResult(text string) any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": true,
	}
}

func toolSuccessResult(status int, body []byte) any {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return map[string]any{
			"content":           []any{map[string]any{"type": "text", "text": fmt.Sprintf("herald API %d (empty response)", status)}},
			"structuredContent": map[string]any{},
			"isError":           false,
		}
	}
	// UseNumber keeps the API's numbers exact in structuredContent.
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		// A 2xx that is not JSON means whatever answered is not the herald
		// API (a proxy error page, the dashboard SPA, ...). That is an
		// upstream failure, not a result: report it, truncated, as a tool
		// error instead of handing the model a page of HTML.
		return toolErrorResult(fmt.Sprintf("herald API %d: unexpected non-JSON response: %s", status, truncate(string(trimmed), 500)))
	}
	structured := v
	if _, isObject := v.(map[string]any); !isObject {
		structured = map[string]any{"result": v}
	}
	return map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": summarize(status, v)}},
		"structuredContent": structured,
		"isError":           false,
	}
}

// summarize renders the one-line text companion of a tool result: a list
// page reports its count (and next cursor, so pagination is visible without
// decoding the structured content); a single record reports id and status.
func summarize(status int, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Sprintf("herald API %d", status)
	}
	if data, ok := m["data"].([]any); ok {
		text := fmt.Sprintf("%d item(s)", len(data))
		if next, ok := m["next_cursor"].(string); ok && next != "" {
			text += ", next_cursor=" + next
		}
		return text
	}
	id, _ := m["id"].(string)
	st, _ := m["status"].(string)
	switch {
	case id != "" && st != "":
		return id + " " + st
	case id != "":
		return id
	case st != "":
		return "status " + st
	default:
		return fmt.Sprintf("herald API %d", status)
	}
}
