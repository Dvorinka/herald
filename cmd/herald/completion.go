package main

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

func allKnownCommandNames() []string {
	set := map[string]bool{}
	add := func(s string) {
		s = strings.Join(strings.Fields(strings.ToLower(s)), " ")
		if s != "" {
			set[s] = true
		}
	}
	if idx, _ := surfaceCommands(); idx != nil {
		for _, cmd := range idx.Commands {
			add(cmd.Text)
		}
	}
	for _, s := range []string{
		"version", "login", "profiles list", "profiles use", "profiles remove",
		"completion bash", "completion zsh", "completion fish",
		"mcp install", "mcp serve", "doctor", "doctor direct",
		"config check", "send", "events tail", "events list", "replay",
		"keys list", "keys create", "keys revoke",
		"serve", "worker", "migrate up", "migrate down", "migrate status",
		"init", "storage-migrate", "storage-gc", "import resend",
		"backup verify", "secrets rotate", "schema", "status", "setup", "webhooks listen",
	} {
		add(s)
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func completionTokens() []string {
	set := map[string]bool{}
	for _, cmd := range allKnownCommandNames() {
		for _, w := range strings.Fields(cmd) {
			set[w] = true
		}
	}
	for _, flag := range []string{"--help", "-h", "--version", "-V", "--json", "--output", "-o", "--fields", "--quiet", "-q", "--all", "--max-pages", "--project", "--profile", "--yes", "--dry-run", "--url"} {
		set[flag] = true
	}
	out := make([]string, 0, len(set))
	for w := range set {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

func completionCLI(args []string, stdout io.Writer) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"completion"}, args...), stdout)
	}
	args, _ = stripJSONFlag(args)
	if len(args) != 1 {
		return exitErr(exitUsage, errors.New("usage: herald completion bash|zsh|fish"))
	}
	shell := strings.ToLower(args[0])
	words := strings.Join(completionTokens(), " ")
	commands := strings.Join(allKnownCommandNames(), "\n")
	switch shell {
	case "bash":
		fmt.Fprintf(stdout, `# herald bash completion
_herald_commands="%s"
_herald_complete() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  local words="%s"
  COMPREPLY=( $(compgen -W "$words" -- "$cur") )
}
complete -F _herald_complete herald
`, strings.ReplaceAll(commands, "\n", " "), words)
		return nil
	case "zsh":
		fmt.Fprintf(stdout, `#compdef herald
# herald zsh completion
_herald() {
  local -a words
  words=( %s )
  compadd -a words
}
compdef _herald herald
`, words)
		return nil
	case "fish":
		fmt.Fprintf(stdout, "# herald fish completion\ncomplete -c herald -f -a '%s'\n", words)
		return nil
	default:
		return exitErr(exitUsage, fmt.Errorf("completion supports bash, zsh or fish, not %q", args[0]))
	}
}
