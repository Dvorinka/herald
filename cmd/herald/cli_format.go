package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

type outputOptions struct {
	format   string // "" | "json" | "jsonl" | "table" | "yaml"
	fields   []string
	quiet    bool
	all      bool
	maxPages int
}

func validOutputFormat(f string) bool {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "", "json", "jsonl", "table", "yaml":
		return true
	}
	return false
}

func parseFieldsCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func lookupDotPath(v any, path string) (any, bool) {
	cur := v
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[seg]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func projectFields(v any, fields []string) any {
	if len(fields) == 0 {
		return v
	}
	projectOne := func(item any) any {
		m, ok := item.(map[string]any)
		if !ok {
			return item
		}
		out := make(map[string]any, len(fields))
		for _, f := range fields {
			if val, exists := lookupDotPath(m, f); exists {
				out[f] = val
			}
		}
		return out
	}
	switch t := v.(type) {
	case map[string]any:
		if data, ok := t["data"].([]any); ok {
			out := make(map[string]any, len(t))
			for k, val := range t {
				if k == "data" {
					items := make([]any, 0, len(data))
					for _, el := range data {
						items = append(items, projectOne(el))
					}
					out[k] = items
				} else {
					out[k] = val
				}
			}
			return out
		}
		return projectOne(t)
	case []any:
		items := make([]any, 0, len(t))
		for _, el := range t {
			items = append(items, projectOne(el))
		}
		return items
	default:
		return v
	}
}

func writeFormattedOutput(stdout io.Writer, v any, opts outputOptions) error {
	if opts.quiet {
		return writeQuietIDs(stdout, v)
	}
	projected := projectFields(v, opts.fields)
	switch strings.ToLower(opts.format) {
	case "json":
		raw, err := json.Marshal(projected)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	case "jsonl":
		items := extractItems(projected)
		for _, item := range items {
			raw, err := json.Marshal(item)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintln(stdout, string(raw)); err != nil {
				return err
			}
		}
		return nil
	case "yaml":
		_, err := io.WriteString(stdout, renderYAML(projected, 0))
		return err
	case "table":
		return writeTable(stdout, projected, opts.fields)
	default:
		raw, err := json.MarshalIndent(projected, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
}

func extractItems(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case map[string]any:
		if data, ok := t["data"].([]any); ok {
			return data
		}
	}
	return []any{v}
}

func writeQuietIDs(stdout io.Writer, v any) error {
	for _, item := range extractItems(v) {
		if m, ok := item.(map[string]any); ok {
			for _, k := range []string{"id", "client_id", "slug", "key"} {
				if val, exists := m[k]; exists && val != nil && fmt.Sprint(val) != "" {
					if _, err := fmt.Fprintln(stdout, fmt.Sprint(val)); err != nil {
						return err
					}
					break
				}
			}
		}
	}
	return nil
}

func writeTable(stdout io.Writer, v any, preferred []string) error {
	items := extractItems(v)
	if len(items) == 0 {
		_, err := fmt.Fprintln(stdout, "(no items)")
		return err
	}
	cols := append([]string(nil), preferred...)
	if len(cols) == 0 {
		first, ok := items[0].(map[string]any)
		if !ok {
			for _, item := range items {
				if _, err := fmt.Fprintln(stdout, fmt.Sprint(item)); err != nil {
					return err
				}
			}
			return nil
		}
		for _, k := range []string{"id", "type", "name", "slug", "status", "email", "domain", "subject", "created_at"} {
			if _, ok := first[k]; ok {
				cols = append(cols, k)
			}
		}
		if len(cols) == 0 {
			for k := range first {
				cols = append(cols, k)
			}
			sort.Strings(cols)
		}
	}
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = len(c)
	}
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		row := make([]string, len(cols))
		for i, c := range cols {
			if val, ok := lookupDotPath(item, c); ok && val != nil {
				s := compactCell(val)
				row[i] = s
				if len(s) > widths[i] {
					widths[i] = len(s)
				}
			}
		}
		rows = append(rows, row)
	}
	printRow := func(vals []string) error {
		parts := make([]string, len(vals))
		for i, s := range vals {
			if i == len(vals)-1 {
				parts[i] = s
			} else {
				parts[i] = s + strings.Repeat(" ", widths[i]-len(s))
			}
		}
		_, err := fmt.Fprintln(stdout, strings.Join(parts, "  "))
		return err
	}
	if err := printRow(cols); err != nil {
		return err
	}
	for _, r := range rows {
		if err := printRow(r); err != nil {
			return err
		}
	}
	return nil
}

func compactCell(v any) string {
	switch t := v.(type) {
	case string:
		return strings.ReplaceAll(strings.ReplaceAll(t, "\n", " "), "\r", "")
	case []any, map[string]any:
		raw, _ := json.Marshal(t)
		return string(raw)
	default:
		return fmt.Sprint(t)
	}
}

func renderYAML(v any, indent int) string {
	pad := strings.Repeat(" ", indent)
	switch t := v.(type) {
	case nil:
		return "null\n"
	case bool:
		return strconv.FormatBool(t) + "\n"
	case json.Number:
		return t.String() + "\n"
	case float64, int, int64:
		return fmt.Sprint(t) + "\n"
	case string:
		if t == "" || strings.ContainsAny(t, ":\n\r\"'[]{}#&*!|>%@`") || strings.TrimSpace(t) != t {
			raw, _ := json.Marshal(t)
			return string(raw) + "\n"
		}
		return t + "\n"
	case []any:
		if len(t) == 0 {
			return "[]\n"
		}
		var b strings.Builder
		for _, item := range t {
			switch item.(type) {
			case map[string]any, []any:
				b.WriteString(pad + "-\n")
				sub := renderYAML(item, indent+2)
				if indent == 0 {
					for _, line := range strings.Split(strings.TrimSuffix(sub, "\n"), "\n") {
						b.WriteString(line + "\n")
					}
				} else {
					b.WriteString(sub)
				}
			default:
				b.WriteString(pad + "- " + renderYAML(item, indent+2))
			}
		}
		return b.String()
	case map[string]any:
		if len(t) == 0 {
			return "{}\n"
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, k := range keys {
			val := t[k]
			switch val.(type) {
			case map[string]any:
				if len(val.(map[string]any)) == 0 {
					b.WriteString(pad + k + ": {}\n")
				} else {
					b.WriteString(pad + k + ":\n" + renderYAML(val, indent+2))
				}
			case []any:
				if len(val.([]any)) == 0 {
					b.WriteString(pad + k + ": []\n")
				} else {
					b.WriteString(pad + k + ":\n" + renderYAML(val, indent+2))
				}
			default:
				b.WriteString(pad + k + ": " + renderYAML(val, indent+2))
			}
		}
		return b.String()
	default:
		raw, _ := json.Marshal(t)
		return string(raw) + "\n"
	}
}
