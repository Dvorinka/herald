package main

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/Dvorinka/herald/internal/surface"
)

func helpFlagRequested(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// trailingHelpRequested recognizes `<noun> help` / `<noun> <verb> help`
// without treating a flag value such as `--subject help` as a help request.
func trailingHelpRequested(args []string) bool {
	if len(args) < 2 || !strings.EqualFold(args[len(args)-1], "help") {
		return false
	}
	return !strings.HasPrefix(args[len(args)-2], "-")
}

var legacyHelpText = map[string]string{
	"version":         "usage: herald version",
	"schema":          "usage: herald schema [noun] [verb] [--output json|yaml|table]",
	"status":          "usage: herald status [--project SLUG] [--output json|yaml|table]",
	"setup":           "usage: herald setup --url URL [--profile NAME] [--project SLUG] [--key-stdin] [--non-interactive] [--json]",
	"webhooks listen": "usage: herald webhooks listen --forward <local-url> [--secret S] [--type T] [--once] [--allow-remote] [--project SLUG]",
	"login":           "usage: herald login [--url URL] [--profile NAME] [--project SLUG] [--json]  (token from HERALD_API_KEY or stdin)",
	"profiles":        "usage: herald profiles list | use <name> | remove <name> [--yes] [--json]",
	"profiles list":   "usage: herald profiles list [--json]",
	"profiles use":    "usage: herald profiles use <name> [--json]",
	"profiles remove": "usage: herald profiles remove <name> [--yes] [--json]",
	"completion":      "usage: herald completion bash|zsh|fish",
	"mcp":             "usage: herald mcp install <claude|codex|cursor|opencode|vscode> [--path FILE] [--base-url URL] [--profile NAME] [--project SLUG] [--dry-run] [--json] | herald mcp serve",
	"mcp install":     "usage: herald mcp install <claude|codex|cursor|opencode|vscode> [--path FILE] [--base-url URL] [--profile NAME] [--project SLUG] [--dry-run] [--json]",
	"mcp serve":       "usage: herald mcp serve",
	"doctor":          "usage: herald doctor [--json] | herald doctor direct [--json] [--offline] [--domain D] [--helo H] [--ip IP] | herald doctor mx [--json] [--domain D] [--mx-host H] [--addr host:port]",
	"doctor direct":   "usage: herald doctor direct [--json] [--offline] [--domain D] [--helo H] [--ip IP]",
	"doctor mx":       "usage: herald doctor mx [--json] [--domain D] [--mx-host H] [--addr host:port] [--timeout 5s]",
	"config":          "usage: herald config check",
	"config check":    "usage: herald config check",
	"send":            "usage: herald send --from A --to B --subject S --text T [--html H] [--cc C] [--reply-to R] [--message-id ID] [--idempotency-key K] [--project P] [--yes] [--dry-run] [--json]",
	"replay":          "usage: herald replay <delivery-id> [--dry-run] [--yes] [--json]",
	"events":          "usage: herald events tail [--subject ID] [--type T] [--once] [--interval 2s] [--json] | herald events list [--subject ID] [--type T] [--limit N] [--cursor C] [--json]",
	"events tail":     "usage: herald events tail [--subject ID] [--type T] [--once] [--interval 2s] [--json]",
	"keys":            "usage: herald keys list | create --name N [--scopes read,...] | revoke <id>",
	"keys list":       "usage: herald keys list",
	"keys create":     "usage: herald keys create --name N [--scopes read,...]",
	"keys revoke":     "usage: herald keys revoke <id>",
	"webhooks":        "usage: herald webhooks replay <endpoint-id> [--status failed|delivered|retrying|pending] [--after RFC3339] [--before RFC3339] [--dry-run] [--project P] | herald webhooks <verb> ...",
	"webhooks replay": "usage: herald webhooks replay <endpoint-id> [--status failed|delivered|retrying|pending] [--after RFC3339] [--before RFC3339] [--dry-run] [--project P]",
	"serve":           "usage: herald serve [--no-worker]",
	"worker":          "usage: herald worker",
	"migrate":         "usage: herald migrate up|down|status",
	"init":            "usage: herald init [slug] [name]",
	"storage-migrate": "usage: herald storage-migrate [dry-run] [--yes] | reverse [dry-run] [--yes] | forward [dry-run] [--yes]",
	"storage-gc":      "usage: herald storage-gc [dry-run] [--yes] [--grace 24h]",
	"import":          "usage: herald import resend <slug> [--dry-run]",
	"import resend":   "usage: herald import resend <slug> [--dry-run]",
	"backup":          "usage: herald backup verify [--json] [--sample N]",
	"backup verify":   "usage: herald backup verify [--json] [--sample N]",
	"secrets":         "usage: herald secrets rotate [--dry-run]",
	"secrets rotate":  "usage: herald secrets rotate [--dry-run]",
}

func printCLIHelp(args []string, stdout io.Writer) error {
	if len(args) > 0 && strings.EqualFold(args[0], "help") {
		args = args[1:]
	}
	cleaned := make([]string, 0, len(args))
	for _, a := range args {
		if a == "-h" || a == "--help" {
			continue
		}
		cleaned = append(cleaned, a)
	}
	if len(cleaned) > 1 && strings.EqualFold(cleaned[len(cleaned)-1], "help") {
		cleaned = cleaned[:len(cleaned)-1]
	}
	if len(cleaned) == 0 {
		fmt.Fprintln(stdout, usage)
		return nil
	}
	if stripped, _, err := extractProfileFlag(cleaned); err == nil {
		cleaned = stripped
	}
	if len(cleaned) == 0 {
		fmt.Fprintln(stdout, usage)
		return nil
	}
	spec, _ := surface.Load()
	cov, _ := surface.Coverage()
	if spec != nil && cov != nil {
		idx := surface.BuildCommands(spec, cov)
		if cmd, _, ok := idx.Match(cleaned); ok && cmd.Op != nil {
			printCommandHelp(stdout, cmd, &parsedFlags{})
			return nil
		}
		prefix := nonFlagPrefix(cleaned)
		if len(prefix) > 0 {
			var matches []surface.Command
			want := strings.ToLower(strings.Join(prefix, " "))
			for _, cmd := range idx.Commands {
				if strings.HasPrefix(cmd.Text, want+" ") {
					matches = append(matches, cmd)
				}
			}
			if len(matches) > 0 {
				sort.Slice(matches, func(i, j int) bool { return matches[i].Text < matches[j].Text })
				fmt.Fprintf(stdout, "usage: herald %s <verb> [flags]\n", want)
				for _, cmd := range matches {
					summary := ""
					if cmd.Op != nil {
						summary = cmd.Op.Summary
					}
					fmt.Fprintf(stdout, "  herald %s  - %s\n", cmd.Text, summary)
				}
				fmt.Fprintln(stdout, "Run `herald <noun> <verb> --help` for flags and types.")
				return nil
			}
		}
	}
	prefix := nonFlagPrefix(cleaned)
	for n := len(prefix); n > 0; n-- {
		key := strings.ToLower(strings.Join(prefix[:n], " "))
		if text, ok := legacyHelpText[key]; ok {
			fmt.Fprintln(stdout, text)
			return nil
		}
	}
	fmt.Fprintln(stdout, usage)
	return nil
}

func nonFlagPrefix(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		out = append(out, a)
	}
	return out
}
