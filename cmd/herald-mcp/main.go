// Command herald-mcp is a Model Context Protocol (MCP) server for herald.
//
// It speaks newline-delimited JSON-RPC 2.0 over stdio (the MCP stdio
// transport) and exposes read-only herald tools plus a send tool, backed by
// the public REST API over HTTP. It adds no HTTP routes of its own: the API
// key's scopes are enforced by the herald server on every call, exactly as
// they would be for any other API client.
//
// Configuration comes from the environment:
//
//	HERALD_BASE_URL  base URL of a running herald API, default
//	                 http://127.0.0.1:8080 (HERALD_API_URL is accepted as a
//	                 fallback, matching `herald send`)
//	HERALD_API_KEY   API key sent as Authorization: Bearer; required, and a
//	                 missing key is fatal before any stdin is read
//	HERALD_PROJECT          optional project slug sent as Herald-Project; without
//	                        it the key's own project is used, server-side
//	HERALD_MCP_MAX_RAW_BYTES optional raw MIME download cap in bytes
//	                        (default 41943040 / 40 MiB, matching Herald's
//	                        HERALD_INBOUND_MAX_BYTES default)
//
// stdout carries only protocol messages; diagnostics go to stderr.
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
)

// version is stamped at release time via -ldflags "-X main.version=<tag>".
var version = "dev"

type config struct {
	baseURL     string // HERALD_BASE_URL (fallback HERALD_API_URL), default http://127.0.0.1:8080
	apiKey      string // HERALD_API_KEY, required; never logged
	project     string // HERALD_PROJECT, optional Herald-Project header value
	maxRawBytes int64  // HERALD_MCP_MAX_RAW_BYTES, default defaultMaxRawBytes (40 MiB)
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
		return config{}, errors.New("HERALD_API_KEY is not set; herald-mcp needs an API key (Authorization: Bearer hk_...), create one with `herald init` or the API keys screen")
	}
	maxRawBytes := int64(defaultMaxRawBytes)
	if rawCap := strings.TrimSpace(getenv("HERALD_MCP_MAX_RAW_BYTES")); rawCap != "" {
		n, err := strconv.ParseInt(rawCap, 10, 64)
		if err != nil || n <= 0 {
			return config{}, fmt.Errorf("HERALD_MCP_MAX_RAW_BYTES %q must be a positive integer byte count", rawCap)
		}
		maxRawBytes = n
	}
	return config{
		baseURL:     base,
		apiKey:      key,
		project:     strings.TrimSpace(getenv("HERALD_PROJECT")),
		maxRawBytes: maxRawBytes,
	}, nil
}

// run validates config first — a missing or invalid key fails startup before
// a single protocol byte is read — then serves requests until stdin closes
// or ctx is cancelled.
func run(ctx context.Context, getenv func(string) string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
	cfg, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "herald-mcp: serving herald tools over stdio (api %s)\n", cfg.baseURL)
	s := &server{client: newHeraldClient(cfg), stdin: stdin, stdout: stdout}
	return s.serve(ctx)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "herald-mcp:", err)
		os.Exit(1)
	}
}
