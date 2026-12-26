package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func parseJSONFlag(raw, name string) (any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, fmt.Errorf("--%s must be valid JSON: %w", name, err)
	}
	return v, nil
}

func boolFlag(f map[string]string, name string) (bool, bool, error) {
	raw := strings.TrimSpace(f[name])
	if raw == "" {
		return false, false, nil
	}
	switch strings.ToLower(raw) {
	case "true", "1", "yes":
		return true, true, nil
	case "false", "0", "no":
		return false, true, nil
	default:
		return false, false, fmt.Errorf("--%s must be true or false", name)
	}
}

func voiceCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"voice"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald voice calls list|get <id>|create --to N [--from A] [--sender-id ID] [--tts-text T] [--tts-voice V] [--tts-language L] [--audio-url U] [--record true|false] [--scheduled-at RFC3339] [--metadata JSON] [--idempotency-key K]|cancel <id> | senders list|get <id>|create --kind twilio|telnyx|plivo|http --name N --from-number +E164 [--enabled true|false] [--config JSON] [--credentials JSON]|update <id> [fields]|delete <id> | inbound list [--sender-id ID] [--from-number N]|get <id> [--project slug] [--json]"
	if len(args) < 2 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	group, sub := args[0], args[1]
	rest := args[2:]
	switch group {
	case "calls":
		switch sub {
		case "list":
			f, err := parseFlags(rest)
			if err != nil {
				return err
			}
			q := flagQuery(f, [2]string{"status", "status"}, [2]string{"sender-id", "sender_id"}, [2]string{"to", "to"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"})
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/voice/calls", q, nil, nil, `{"data":[]}`)
		case "get":
			if len(rest) != 1 || strings.HasPrefix(rest[0], "--") {
				return errors.New(use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/voice/calls/"+url.PathEscape(rest[0]), nil, nil, nil, "")
		case "create":
			f, err := parseFlags(rest)
			if err != nil {
				return err
			}
			if strings.TrimSpace(f["to"]) == "" {
				return errors.New("voice calls create needs --to\n" + use)
			}
			if strings.TrimSpace(f["tts-text"]) == "" && strings.TrimSpace(f["audio-url"]) == "" {
				return errors.New("voice calls create needs --tts-text or --audio-url\n" + use)
			}
			payload := map[string]any{"to": f["to"]}
			for flag, field := range map[string]string{
				"from": "from", "sender-id": "sender_id", "tts-text": "tts_text",
				"tts-voice": "tts_voice", "tts-language": "tts_language", "audio-url": "audio_url",
				"scheduled-at": "scheduled_at",
			} {
				if v := strings.TrimSpace(f[flag]); v != "" {
					payload[field] = v
				}
			}
			if record, ok, err := boolFlag(f, "record"); err != nil {
				return err
			} else if ok {
				payload["record"] = record
			}
			if meta, err := parseJSONFlag(f["metadata"], "metadata"); err != nil {
				return err
			} else if meta != nil {
				payload["metadata"] = meta
			}
			var extra map[string]string
			if k := strings.TrimSpace(f["idempotency-key"]); k != "" {
				extra = map[string]string{"Idempotency-Key": k}
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/voice/calls", nil, payload, extra, "")
		case "cancel":
			if len(rest) != 1 || strings.HasPrefix(rest[0], "--") {
				return errors.New(use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/voice/calls/"+url.PathEscape(rest[0])+"/cancel", nil, nil, nil, "")
		default:
			return fmt.Errorf("unknown voice calls command %q\n%s", sub, use)
		}
	case "senders":
		switch sub {
		case "list":
			if len(rest) != 0 {
				return errors.New(use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/voice/senders", nil, nil, nil, `{"data":[]}`)
		case "get":
			if len(rest) != 1 || strings.HasPrefix(rest[0], "--") {
				return errors.New(use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/voice/senders/"+url.PathEscape(rest[0]), nil, nil, nil, "")
		case "create":
			f, err := parseFlags(rest)
			if err != nil {
				return err
			}
			if strings.TrimSpace(f["kind"]) == "" || strings.TrimSpace(f["name"]) == "" || strings.TrimSpace(f["from-number"]) == "" {
				return errors.New("voice senders create needs --kind, --name and --from-number\n" + use)
			}
			payload := map[string]any{
				"kind":        f["kind"],
				"name":        f["name"],
				"from_number": f["from-number"],
			}
			if enabled, ok, err := boolFlag(f, "enabled"); err != nil {
				return err
			} else if ok {
				payload["enabled"] = enabled
			}
			if cfg, err := parseJSONFlag(f["config"], "config"); err != nil {
				return err
			} else if cfg != nil {
				payload["config"] = cfg
			}
			if creds, err := parseJSONFlag(f["credentials"], "credentials"); err != nil {
				return err
			} else if creds != nil {
				payload["credentials"] = creds
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/voice/senders", nil, payload, nil, "")
		case "update":
			if len(rest) < 1 || strings.HasPrefix(rest[0], "--") {
				return errors.New(use)
			}
			f, err := parseFlags(rest[1:])
			if err != nil {
				return err
			}
			payload := map[string]any{}
			if v := strings.TrimSpace(f["name"]); v != "" {
				payload["name"] = v
			}
			if v := strings.TrimSpace(f["from-number"]); v != "" {
				payload["from_number"] = v
			}
			if enabled, ok, err := boolFlag(f, "enabled"); err != nil {
				return err
			} else if ok {
				payload["enabled"] = enabled
			}
			if cfg, err := parseJSONFlag(f["config"], "config"); err != nil {
				return err
			} else if cfg != nil {
				payload["config"] = cfg
			}
			if creds, err := parseJSONFlag(f["credentials"], "credentials"); err != nil {
				return err
			} else if creds != nil {
				payload["credentials"] = creds
			}
			if len(payload) == 0 {
				return errors.New("voice senders update needs at least one field to change\n" + use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodPatch, "/v1/voice/senders/"+url.PathEscape(rest[0]), nil, payload, nil, "")
		case "delete":
			if len(rest) != 1 || strings.HasPrefix(rest[0], "--") {
				return errors.New(use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodDelete, "/v1/voice/senders/"+url.PathEscape(rest[0]), nil, nil, nil, "deleted "+rest[0])
		default:
			return fmt.Errorf("unknown voice senders command %q\n%s", sub, use)
		}
	case "inbound":
		switch sub {
		case "list":
			f, err := parseFlags(rest)
			if err != nil {
				return err
			}
			q := flagQuery(f, [2]string{"sender-id", "sender_id"}, [2]string{"from-number", "from_number"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"})
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/voice/inbound", q, nil, nil, `{"data":[]}`)
		case "get":
			if len(rest) != 1 || strings.HasPrefix(rest[0], "--") {
				return errors.New(use)
			}
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/voice/inbound/"+url.PathEscape(rest[0]), nil, nil, nil, "")
		default:
			return fmt.Errorf("unknown voice inbound command %q\n%s", sub, use)
		}
	default:
		return fmt.Errorf("unknown voice command %q\n%s", group, use)
	}
}
