// Command herald-voice-bridge is a minimal reference HTTP voice gateway
// that translates herald's generic HTTP voice contract into Asterisk ARI
// channel originations. It is optional; herald's built-in direct providers
// (twilio/telnyx/plivo) need no bridge, and a self-hosted FreeSWITCH/Asterisk
// deployment can replace this with its own HTTP adapter.
//
// Environment:
//
//	BRIDGE_LISTEN              listen address (default ":8090")
//	ARI_URL                    Asterisk ARI base URL, e.g. http://asterisk:8088
//	ARI_USERNAME/ARI_PASSWORD  ARI credentials
//	ARI_ENDPOINT_TEMPLATE      channel endpoint template (default "PJSIP/{to}@trunk")
//	BRIDGE_APP                 Stasis application name (default "herald-voice")
//	BRIDGE_AUTH_TOKEN          optional Bearer token required on /calls
//	BRIDGE_CALLBACK_SECRET     HMAC-SHA256 secret used to sign status callbacks
//	                           (must match herald's sender callback_secret)
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type config struct {
	listen         string
	ariURL         string
	ariUser        string
	ariPass        string
	app            string
	authToken      string
	callbackSecret string
	prefix         string
}

func loadConfig(getenv func(string) string) config {
	cfg := config{
		listen:         strings.TrimSpace(getenv("BRIDGE_LISTEN")),
		ariURL:         strings.TrimRight(strings.TrimSpace(getenv("ARI_URL")), "/"),
		ariUser:        strings.TrimSpace(getenv("ARI_USERNAME")),
		ariPass:        getenv("ARI_PASSWORD"),
		app:            strings.TrimSpace(getenv("BRIDGE_APP")),
		authToken:      strings.TrimSpace(getenv("BRIDGE_AUTH_TOKEN")),
		callbackSecret: getenv("BRIDGE_CALLBACK_SECRET"),
		prefix:         strings.TrimSpace(getenv("ARI_ENDPOINT_PREFIX")),
	}
	if cfg.listen == "" {
		cfg.listen = ":8090"
	}
	if cfg.app == "" {
		cfg.app = "herald-voice"
	}
	if cfg.prefix == "" {
		cfg.prefix = "PJSIP"
	}
	return cfg
}

type dialRequest struct {
	ID                string `json:"id"`
	From              string `json:"from"`
	To                string `json:"to"`
	TTSText           string `json:"tts_text"`
	TTSVoice          string `json:"tts_voice"`
	TTSLanguage       string `json:"tts_language"`
	AudioURL          string `json:"audio_url"`
	Record            bool   `json:"record"`
	StatusCallbackURL string `json:"status_callback_url"`
}

type dialResponse struct {
	ProviderCallID string `json:"provider_call_id"`
	Status         string `json:"status"`
}

type bridge struct {
	cfg    config
	log    *slog.Logger
	client *http.Client
	mu     sync.Mutex
	tracks map[string]*track
}

type track struct {
	id         string
	from       string
	to         string
	callback   string
	started    time.Time
	lastStatus string
	answered   time.Time
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	b := &bridge{cfg: loadConfig(os.Getenv), log: log, client: &http.Client{Timeout: 10 * time.Second}, tracks: map[string]*track{}}
	srv := &http.Server{Addr: b.cfg.listen, Handler: b.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("voice bridge listening", "addr", b.cfg.listen, "ari", b.cfg.ariURL)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("voice bridge stopped", "error", err)
		os.Exit(1)
	}
}

func (b *bridge) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("POST /calls", b.handleDial)
	return mux
}

func (b *bridge) handleDial(w http.ResponseWriter, r *http.Request) {
	if b.cfg.authToken != "" && r.Header.Get("Authorization") != "Bearer "+b.cfg.authToken {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	var req dialRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.To) == "" {
		http.Error(w, `{"error":"to is required"}`, http.StatusBadRequest)
		return
	}
	if b.cfg.ariURL == "" {
		http.Error(w, `{"error":"ARI_URL is not configured"}`, http.StatusServiceUnavailable)
		return
	}
	callID, err := b.originate(r.Context(), req)
	if err != nil {
		b.log.Warn("originate failed", "call_id", req.ID, "error", err)
		http.Error(w, `{"error":"could not originate channel"}`, http.StatusBadGateway)
		return
	}
	tr := &track{id: callID, from: req.From, to: req.To, callback: req.StatusCallbackURL, started: time.Now(), lastStatus: "dialing"}
	b.mu.Lock()
	b.tracks[callID] = tr
	b.mu.Unlock()
	go b.watch(context.Background(), tr, req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(dialResponse{ProviderCallID: callID, Status: "dialing"})
}

func (b *bridge) originate(ctx context.Context, req dialRequest) (string, error) {
	form := url.Values{}
	form.Set("endpoint", b.cfg.prefix+"/"+strings.TrimPrefix(req.To, "+"))
	form.Set("app", b.cfg.app)
	form.Set("callerId", req.From)
	form.Set("timeout", "30")
	variables := map[string]string{
		"HERALD_CALL_ID":  req.ID,
		"HERALD_TTS":      req.TTSText,
		"HERALD_VOICE":    req.TTSVoice,
		"HERALD_LANG":     req.TTSLanguage,
		"HERALD_AUDIO":    req.AudioURL,
		"HERALD_CALLBACK": req.StatusCallbackURL,
	}
	if req.Record {
		variables["HERALD_RECORD"] = "true"
	}
	for k, v := range variables {
		if v != "" {
			form.Set("variables["+k+"]", v)
		}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, b.cfg.ariURL+"/ari/channels", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.SetBasicAuth(b.cfg.ariUser, b.cfg.ariPass)
	resp, err := b.client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("ARI HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == "" {
		return "", errors.New("ARI response carried no channel id")
	}
	return out.ID, nil
}

func (b *bridge) watch(ctx context.Context, tr *track, req dialRequest) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	timeout := time.After(10 * time.Minute)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timeout:
			b.emitStatus(ctx, tr, "no_answer", int(time.Since(tr.started).Seconds()))
			return
		case <-ticker.C:
			state, ok, err := b.channelState(ctx, tr.id)
			if err != nil {
				continue
			}
			if !ok {
				duration := 0
				if !tr.answered.IsZero() {
					duration = int(time.Since(tr.answered).Seconds())
				}
				b.emitStatus(ctx, tr, "completed", duration)
				return
			}
			status := ""
			switch strings.ToLower(state) {
			case "ring", "ringing":
				status = "ringing"
			case "up":
				if tr.answered.IsZero() {
					tr.answered = time.Now()
				}
				status = "in_progress"
			}
			if status != "" && status != tr.lastStatus {
				tr.lastStatus = status
				b.emitStatus(ctx, tr, status, 0)
			}
		}
	}
}

func (b *bridge) channelState(ctx context.Context, id string) (string, bool, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, b.cfg.ariURL+"/ari/channels/"+url.PathEscape(id), nil)
	if err != nil {
		return "", false, err
	}
	httpReq.SetBasicAuth(b.cfg.ariUser, b.cfg.ariPass)
	resp, err := b.client.Do(httpReq)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", false, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("ARI HTTP %d", resp.StatusCode)
	}
	var out struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", false, err
	}
	return out.State, true, nil
}

func (b *bridge) emitStatus(ctx context.Context, tr *track, status string, duration int) {
	if tr.callback == "" {
		return
	}
	payload := map[string]any{
		"provider_call_id": tr.id,
		"direction":        "outbound",
		"from":             tr.from,
		"to":               tr.to,
		"status":           status,
		"duration_seconds": duration,
	}
	raw, _ := json.Marshal(payload)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tr.callback, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.callbackSecret != "" {
		mac := hmac.New(sha256.New, []byte(b.cfg.callbackSecret))
		mac.Write(raw)
		req.Header.Set("X-Herald-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := b.client.Do(req)
	if err != nil {
		b.log.Warn("callback failed", "call_id", tr.id, "status", status, "error", err)
		return
	}
	resp.Body.Close()
}
