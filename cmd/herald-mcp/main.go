// Command herald-mcp is the stdio Model Context Protocol (MCP) server for
// herald. It exposes the task-shaped tools implemented by internal/mcp and
// calls the public REST API over HTTP under the API key's scopes. The same
// tool registry is served over streamable HTTP at POST /mcp by the herald
// server itself.
//
// Environment:
//
//	HERALD_BASE_URL       base URL of a running herald API (HERALD_API_URL fallback),
//	                      default http://127.0.0.1:8080
//	HERALD_API_KEY        API key sent as Authorization: Bearer (required)
//	HERALD_PROJECT        optional project slug sent as Herald-Project
//	HERALD_UI_URL         optional dashboard base URL for result links (default base URL)
//	HERALD_MCP_MAX_RAW_BYTES optional raw MIME cap in bytes (default 40 MiB)
//
// stdout carries only JSON-RPC; diagnostics go to stderr. The key is never logged.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/Dvorinka/herald/internal/mcp"
)

var version = "dev"

type config struct {
	baseURL     string
	apiKey      string
	project     string
	uiBaseURL   string
	maxRawBytes int64
}

func loadConfig(getenv func(string) string) (config, error) {
	base := strings.TrimRight(strings.TrimSpace(getenv("HERALD_BASE_URL")), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(getenv("HERALD_API_URL")), "/")
	}
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return config{}, fmt.Errorf("HERALD_BASE_URL %q must be an http(s) base URL like http://127.0.0.1:8080", base)
	}
	key := strings.TrimSpace(getenv("HERALD_API_KEY"))
	if key == "" {
		return config{}, errors.New("HERALD_API_KEY is not set; herald-mcp needs an API key (Authorization: Bearer hk_...), create one with `herald init` or the Connect page")
	}
	maxRaw := int64(mcp.DefaultMaxRawBytes)
	if raw := strings.TrimSpace(getenv("HERALD_MCP_MAX_RAW_BYTES")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return config{}, fmt.Errorf("HERALD_MCP_MAX_RAW_BYTES %q must be a positive integer byte count", raw)
		}
		maxRaw = n
	}
	ui := strings.TrimRight(strings.TrimSpace(getenv("HERALD_UI_URL")), "/")
	return config{baseURL: base, apiKey: key, project: strings.TrimSpace(getenv("HERALD_PROJECT")), uiBaseURL: ui, maxRawBytes: maxRaw}, nil
}

func run(ctx context.Context, getenv func(string) string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "herald-mcp: serving %d herald tools over stdio (api %s)\n", mcp.CountTools(), cfg.baseURL)
	client := mcp.NewClient(mcp.Config{
		BaseURL: cfg.baseURL, APIKey: cfg.apiKey, Project: cfg.project,
		MaxRawBytes: cfg.maxRawBytes, UIBaseURL: cfg.uiBaseURL, ClientName: "herald-mcp/stdio",
	})
	s := &mcp.Server{Client: client, Version: version}
	return s.ServeStdio(ctx, stdin, stdout)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "herald-mcp:", err)
		os.Exit(1)
	}
}
