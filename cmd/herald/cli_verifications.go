package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

func verificationsCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"verifications"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald verifications list [--status s] [--channel c] [--to dest] | send --channel email|sms|voice --to DEST [--from A] [--sender-id ID] [--brand-name B] [--idempotency-key k] | check <id> --code CODE | cancel <id> [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		q := flagQuery(f, [2]string{"status", "status"}, [2]string{"channel", "channel"}, [2]string{"to", "to"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"})
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/verifications", q, nil, nil, `{"data":[]}`)
	case "send":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["channel"] == "" || f["to"] == "" {
			return errors.New("verifications send needs --channel and --to\n" + use)
		}
		payload := map[string]any{"channel": f["channel"], "to": f["to"]}
		if f["from"] != "" {
			payload["from"] = f["from"]
		}
		if f["sender-id"] != "" {
			payload["sender_id"] = f["sender-id"]
		}
		if f["brand-name"] != "" {
			payload["brand_name"] = f["brand-name"]
		}
		var extra map[string]string
		if f["idempotency-key"] != "" {
			extra = map[string]string{"Idempotency-Key": f["idempotency-key"]}
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/verifications", nil, payload, extra, "")
	case "check":
		if len(args) < 2 {
			return errors.New("verifications check needs an id\n" + use)
		}
		f, err := parseFlags(args[2:])
		if err != nil {
			return err
		}
		if f["code"] == "" {
			return errors.New("verifications check needs --code\n" + use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/verifications/"+url.PathEscape(args[1])+"/check", nil, map[string]any{"code": f["code"]}, nil, "")
	case "cancel":
		if len(args) < 2 {
			return errors.New("verifications cancel needs an id\n" + use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/verifications/"+url.PathEscape(args[1])+"/cancel", nil, nil, nil, "")
	default:
		return fmt.Errorf("unknown verifications command %q\n%s", args[0], use)
	}
}
