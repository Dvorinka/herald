// docs-build renders the static documentation site into docs-site/dist.
//
// Sources: the home page and recipes in docs/site/, the guides listed in
// the manifest below (existing docs/*.md files, rendered as-is), and an
// API reference generated from api/openapi.yaml. The output is a separate
// static artifact for any static host; it is not embedded in the herald
// binary (web/webui.go embeds only the dashboard).
//
// The build uses only dependencies already in go.mod (goccy/go-yaml parses
// the OpenAPI contract) plus the small markdown renderer in this file, so
// it needs no network and no node_modules. It fails on a spec operation
// without operationId/summary and on any broken internal link it shipped.
package main

import (
	"fmt"
	"html"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/goccy/go-yaml"
)

const repoURL = "https://github.com/Dvorinka/herald"

type pageDef struct {
	Source  string // repo-relative, slash separated
	Out     string // site-relative
	Section string // sidebar group; "" for the home page
}

var manifest = []pageDef{
	{"docs/site/index.md", "index.html", ""},
	{"docs/first-send.md", "first-send.html", "Guides"},
	{"docs/deploy.md", "deploy.html", "Guides"},
	{"docs/transports.md", "transports.html", "Guides"},
	{"docs/dependencies.md", "dependencies.html", "Guides"},
	{"docs/backup.md", "backup.html", "Guides"},
	{"docs/api-stability.md", "api-stability.html", "Guides"},
	{"docs/api.md", "api.html", "Guides"},
	{"docs/architecture.md", "architecture.html", "Guides"},
	{"docs/development.md", "development.html", "Guides"},
	{"docs/local-mta.md", "local-mta.html", "Guides"},
	{"docs/mcp.md", "mcp.html", "Guides"},
	{"docs/cli.md", "cli.html", "Guides"},
	{"docs/api-coverage.md", "api-coverage.html", "Reference"},
	{"docs/packaging.md", "packaging.html", "Guides"},
	{"docs/migrating-from-resend.md", "migrating-from-resend.html", "Guides"},
	{"docs/broadcast-load-proof.md", "broadcast-load-proof.html", "Guides"},
	{"docs/threat-model.md", "threat-model.html", "Guides"},
	{"docs/load-testing.md", "load-testing.html", "Guides"},
	{"docs/design/system.md", "design-system.html", "Guides"},
	{"docs/design/ui.md", "design-ui.html", "Guides"},
	{"docs/site/recipes/send-via-api.md", "recipes/send-via-api.html", "Recipes"},
	{"docs/site/recipes/inbound-routing-rule.md", "recipes/inbound-routing-rule.html", "Recipes"},
	{"docs/site/recipes/verify-webhook-signature.md", "recipes/verify-webhook-signature.html", "Recipes"},
	{"docs/site/recipes/migrate-off-resend.md", "recipes/migrate-off-resend.html", "Recipes"},
	{"docs/site/recipes/app-mail-integration.md", "recipes/app-mail-integration.html", "Recipes"},
}

type page struct {
	def      pageDef
	title    string
	body     string
	headings []heading
	ids      map[string]bool
}

type heading struct {
	Level int
	Text  string
	ID    string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "docs-build:", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	outDir := filepath.Join(root, "docs-site", "dist")
	if err := cleanOut(outDir); err != nil {
		return err
	}

	// Link rewriting maps a repo-relative source path to its site page.
	srcToOut := map[string]string{}
	outByName := map[string]string{}
	for _, d := range manifest {
		srcToOut[d.Source] = d.Out
		outByName[path.Base(d.Out)] = d.Out
	}
	srcToOut["api/openapi.yaml"] = "api-reference.html"
	outByName["api-reference.html"] = "api-reference.html"

	var pages []*page
	for _, d := range manifest {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(d.Source)))
		if err != nil {
			return err
		}
		r := &renderer{src: d.Source, out: d.Out, srcToOut: srcToOut, outByName: outByName}
		body := r.render(string(raw))
		title := ""
		for _, h := range r.headings {
			if h.Level == 1 {
				title = h.Text
				break
			}
		}
		if title == "" {
			title = d.Out
		}
		ids := map[string]bool{}
		for _, h := range r.headings {
			ids[h.ID] = true
		}
		pages = append(pages, &page{def: d, title: title, body: body, headings: r.headings, ids: ids})
	}

	apiPage, err := buildAPIReference(root, srcToOut, outByName)
	if err != nil {
		return err
	}
	pages = append(pages, apiPage)

	for _, p := range pages {
		doc := layoutHTML(p, pages)
		dest := filepath.Join(outDir, filepath.FromSlash(p.def.Out))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, []byte(doc), 0o644); err != nil {
			return err
		}
	}

	// Static assets copied verbatim from docs/site/ (plus the landing
	// page's favicon, reused so the docs carry the same mark).
	assets := map[string]string{"style.css": "docs/site/style.css", "search.js": "docs/site/search.js"}
	for name, src := range assets {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(src)))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(outDir, name), raw, 0o644); err != nil {
			return err
		}
	}
	if raw, err := os.ReadFile(filepath.Join(root, "web", "site", "public", "favicon.svg")); err == nil {
		_ = os.WriteFile(filepath.Join(outDir, "favicon.svg"), raw, 0o644)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "llms.txt")); err == nil {
		_ = os.WriteFile(filepath.Join(outDir, "llms.txt"), raw, 0o644)
	}

	indexJSON, err := searchIndexJSON(pages)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "search-index.json"), []byte(indexJSON), 0o644); err != nil {
		return err
	}

	// Fail the build on any broken internal link or anchor we shipped.
	known := map[string]map[string]bool{}
	for _, p := range pages {
		known[p.def.Out] = p.ids
	}
	for _, extra := range []string{"style.css", "search.js", "search-index.json", "favicon.svg", "llms.txt"} {
		known[extra] = map[string]bool{}
	}
	var problems []string
	for _, p := range pages {
		problems = append(problems, checkLinks(p.def.Out, p.body, known)...)
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("broken internal links:\n  %s", strings.Join(problems, "\n  "))
	}

	fmt.Printf("docs-build: wrote %d pages to docs-site/dist (API operations: %d)\n", len(pages), apiOps)
	for _, p := range pages {
		fmt.Printf("  %s\n", p.def.Out)
	}
	return nil
}

func repoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("cannot locate source file")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return "", fmt.Errorf("go.mod not found at %s", root)
	}
	return root, nil
}

func cleanOut(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == ".gitkeep" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(outDir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// --- page layout -----------------------------------------------------------

func layoutHTML(current *page, pages []*page) string {
	prefix := ""
	if d := path.Dir(current.def.Out); d != "." {
		prefix = strings.Repeat("../", strings.Count(d, "/")+1)
	}
	var nav strings.Builder
	nav.WriteString("<ul>")
	curSection := ""
	for _, p := range pages {
		if p.def.Section != curSection {
			if curSection != "" {
				nav.WriteString("</ul>")
			}
			if p.def.Section != "" {
				nav.WriteString("<h2>" + html.EscapeString(p.def.Section) + "</h2><ul>")
			}
			curSection = p.def.Section
		}
		nav.WriteString(navLink(current, p))
	}
	nav.WriteString("</ul>")

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>%[1]s · herald docs</title>
<link rel="icon" href="%[2]sfavicon.svg" />
<link rel="stylesheet" href="%[2]sstyle.css" />
</head>
<body>
<header class="topbar">
  <a class="brand" href="%[2]sindex.html">herald docs</a>
  <div class="search">
    <input id="docs-search" type="search" placeholder="Search guides…" aria-label="Search documentation" data-index="%[2]ssearch-index.json" />
    <div id="docs-search-results" class="search-results" hidden></div>
  </div>
  <nav aria-label="Documentation">
    <a href="%[2]sapi-reference.html">API reference</a>
    <a href="%[5]s">GitHub</a>
  </nav>
</header>
<div class="layout">
  <nav class="sidebar" aria-label="Documentation pages">%[3]s</nav>
  <main><article>
%[4]s
  </article></main>
</div>
<footer>Built from <code>docs/</code> by <code>just docs-build</code> · API reference generated from <code>api/openapi.yaml</code></footer>
<script src="%[2]ssearch.js"></script>
</body>
</html>
`, html.EscapeString(current.title), prefix, nav.String(), current.body, repoURL)
}

func navLink(current, p *page) string {
	// p is relative to the site root here; rewrite per current page depth
	// in layoutHTML by prefixing at render time via href adjustment.
	href := p.def.Out
	if d := path.Dir(current.def.Out); d != "." {
		href = strings.Repeat("../", strings.Count(d, "/")+1) + href
	}
	cur := ""
	if current.def.Out == p.def.Out {
		cur = ` aria-current="page"`
	}
	return "<li><a href=\"" + html.EscapeString(href) + "\"" + cur + ">" + html.EscapeString(p.title) + "</a></li>"
}

// --- link checking ---------------------------------------------------------

var hrefRe = regexp.MustCompile(`\b(?:href|src)="([^"]+)"`)

func checkLinks(pageOut, body string, known map[string]map[string]bool) []string {
	var problems []string
	dir := path.Dir(pageOut)
	for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
		href := m[1]
		if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") ||
			strings.HasPrefix(href, "mailto:") || strings.HasPrefix(href, "tel:") || strings.HasPrefix(href, "data:") {
			continue
		}
		file, anchor, _ := strings.Cut(href, "#")
		target := pageOut
		if file != "" {
			target = path.Join(dir, file)
			ids, ok := known[target]
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: %s -> missing %s", pageOut, href, target))
				continue
			}
			if anchor != "" && !ids[anchor] {
				problems = append(problems, fmt.Sprintf("%s: %s -> no #%s in %s", pageOut, href, anchor, target))
			}
			continue
		}
		if anchor != "" && !known[pageOut][anchor] && !strings.Contains(body, `id="`+anchor+`"`) {
			problems = append(problems, fmt.Sprintf("%s: %s -> no such anchor on this page", pageOut, href))
		}
	}
	return problems
}

// --- search index ----------------------------------------------------------

func searchIndexJSON(pages []*page) (string, error) {
	var b strings.Builder
	b.WriteString("[\n")
	for i, p := range pages {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "  {\"title\": %s, \"url\": %s, \"headings\": [", strconv.Quote(p.title), strconv.Quote(p.def.Out))
		first := true
		for _, h := range p.headings {
			if h.Level < 2 || h.Level > 3 {
				continue
			}
			if !first {
				b.WriteString(", ")
			}
			first = false
			fmt.Fprintf(&b, "{\"text\": %s, \"id\": %s}", strconv.Quote(h.Text), strconv.Quote(h.ID))
		}
		b.WriteString("]}")
	}
	b.WriteString("\n]\n")
	return b.String(), nil
}

// --- OpenAPI reference -----------------------------------------------------

var apiOps int

type apiParam struct {
	Name, In, Type, Desc string
	Required             bool
}

type apiResp struct {
	Code, Desc, Content string
}

type apiOp struct {
	Method, Path, ID, Summary, Desc string
	Tags                            []string
	Since                           string
	Deprecated                      bool
	Params                          []apiParam
	Request                         string // summary lines, already HTML
	Responses                       []apiResp
}

var methodOrder = map[string]int{"get": 0, "post": 1, "put": 2, "patch": 3, "delete": 4, "head": 5, "options": 6, "trace": 7}

func buildAPIReference(root string, srcToOut, outByName map[string]string) (*page, error) {
	raw, err := os.ReadFile(filepath.Join(root, "api", "openapi.yaml"))
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse api/openapi.yaml: %w", err)
	}
	paths := asMap(doc["paths"])
	declared := []string{}
	for _, tv := range asSlice(doc["tags"]) {
		if n := asStr(asMap(tv)["name"]); n != "" {
			declared = append(declared, n)
		}
	}

	var ops []apiOp
	for p, pv := range paths {
		item := asMap(pv)
		pathParams := resolveParams(doc, asSlice(item["parameters"]))
		for method, ov := range item {
			if _, isOp := methodOrder[method]; !isOp {
				continue
			}
			opm := asMap(ov)
			op := apiOp{
				Method:     strings.ToUpper(method),
				Path:       p,
				ID:         asStr(opm["operationId"]),
				Summary:    asStr(opm["summary"]),
				Desc:       asStr(opm["description"]),
				Since:      asStr(opm["x-herald-since"]),
				Deprecated: asBool(opm["deprecated"]),
			}
			for _, t := range asSlice(opm["tags"]) {
				op.Tags = append(op.Tags, asStr(t))
			}
			if op.ID == "" || op.Summary == "" {
				return nil, fmt.Errorf("api/openapi.yaml: %s %s has no operationId or summary", method, p)
			}
			op.Params = mergeParams(pathParams, resolveParams(doc, asSlice(opm["parameters"])))
			op.Request = requestSummary(doc, opm)
			op.Responses = responseSummary(doc, opm)
			ops = append(ops, op)
		}
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("api/openapi.yaml has no operations")
	}
	apiOps = len(ops)

	// Group by first tag: declared order first, then any undeclared tags.
	groups := map[string][]apiOp{}
	var extra []string
	for _, op := range ops {
		tag := "other"
		if len(op.Tags) > 0 {
			tag = op.Tags[0]
		}
		if _, ok := groups[tag]; !ok && !contains(declared, tag) && tag != "other" {
			extra = append(extra, tag)
		}
		groups[tag] = append(groups[tag], op)
	}
	sort.Strings(extra)
	order := append(append([]string{}, declared...), extra...)
	if _, ok := groups["other"]; ok {
		order = append(order, "other")
	}

	var b strings.Builder
	r := &renderer{src: "api/openapi.yaml", out: "api-reference.html", srcToOut: srcToOut, outByName: outByName}
	fmt.Fprintf(&b, "<h1 id=\"top\">API reference</h1>\n")
	fmt.Fprintf(&b, "<p>Generated from <code>api/openapi.yaml</code> — %d operations. The prose companion is the <a href=\"api.html\">API guide</a>; what may change within a major version is <a href=\"api-stability.html\">API stability</a>.</p>\n", len(ops))
	b.WriteString("<ul class=\"tag-index\">\n")
	for _, tag := range order {
		if len(groups[tag]) == 0 {
			continue
		}
		fmt.Fprintf(&b, "<li><a href=\"#tag-%s\">%s</a> (%d)</li>\n", slugify(tag), html.EscapeString(tag), len(groups[tag]))
	}
	b.WriteString("</ul>\n")

	ids := map[string]bool{"top": true}
	var headings []heading
	for _, tag := range order {
		gs := groups[tag]
		if len(gs) == 0 {
			continue
		}
		sort.Slice(gs, func(i, j int) bool {
			if gs[i].Path != gs[j].Path {
				return gs[i].Path < gs[j].Path
			}
			return methodOrder[strings.ToLower(gs[i].Method)] < methodOrder[strings.ToLower(gs[j].Method)]
		})
		tagID := "tag-" + slugify(tag)
		ids[tagID] = true
		headings = append(headings, heading{Level: 2, Text: tag, ID: tagID})
		fmt.Fprintf(&b, "<h2 id=\"%s\">%s</h2>\n", tagID, html.EscapeString(tag))
		for _, op := range gs {
			opID := "op-" + slugify(op.ID)
			ids[opID] = true
			headings = append(headings, heading{Level: 3, Text: op.Method + " " + op.Path, ID: opID})
			b.WriteString(opHTML(r, op, opID))
		}
	}
	return &page{
		def:      pageDef{Source: "api/openapi.yaml", Out: "api-reference.html", Section: "Reference"},
		title:    "API reference",
		body:     b.String(),
		headings: headings,
		ids:      ids,
	}, nil
}

func opHTML(r *renderer, op apiOp, id string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<section class=\"op\" id=\"%s\">\n", id)
	fmt.Fprintf(&b, "<h3><span class=\"m m-%s\">%s</span> <code>%s</code></h3>\n", strings.ToLower(op.Method), op.Method, html.EscapeString(op.Path))
	meta := "<strong>" + html.EscapeString(op.Summary) + "</strong>"
	if op.Since != "" {
		meta += " <span class=\"since\">since " + html.EscapeString(op.Since) + " · <code>" + html.EscapeString(op.ID) + "</code></span>"
	} else {
		meta += " <span class=\"since\"><code>" + html.EscapeString(op.ID) + "</code></span>"
	}
	if op.Deprecated {
		meta += " <span class=\"deprecated\">deprecated</span>"
	}
	b.WriteString("<p>" + meta + "</p>\n")
	if op.Desc != "" {
		dr := &renderer{src: r.src, out: r.out, srcToOut: r.srcToOut, outByName: r.outByName}
		b.WriteString(dr.render(op.Desc))
	}
	if len(op.Params) > 0 {
		b.WriteString("<h4>Parameters</h4><table><thead><tr><th>Name</th><th>In</th><th>Required</th><th>Type</th><th>Description</th></tr></thead><tbody>\n")
		for _, prm := range op.Params {
			req := "no"
			if prm.Required {
				req = "yes"
			}
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td>%s</td><td>%s</td><td><code>%s</code></td><td>%s</td></tr>\n",
				html.EscapeString(prm.Name), html.EscapeString(prm.In), req, html.EscapeString(prm.Type), r.inline(prm.Desc))
		}
		b.WriteString("</tbody></table>\n")
	}
	if op.Request != "" {
		b.WriteString("<h4>Request body</h4>\n" + op.Request)
	}
	if len(op.Responses) > 0 {
		b.WriteString("<h4>Responses</h4><table><thead><tr><th>Status</th><th>Description</th><th>Content</th></tr></thead><tbody>\n")
		for _, resp := range op.Responses {
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td>%s</td><td>%s</td></tr>\n",
				html.EscapeString(resp.Code), r.inline(resp.Desc), html.EscapeString(resp.Content))
		}
		b.WriteString("</tbody></table>\n")
	}
	b.WriteString("</section>\n")
	return b.String()
}

func resolveRef(doc map[string]any, v any) any {
	m := asMap(v)
	if m == nil {
		return v
	}
	ref := asStr(m["$ref"])
	if ref == "" || !strings.HasPrefix(ref, "#/") {
		return v
	}
	cur := any(doc)
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		next, ok := asMap(cur)[part]
		if !ok {
			return v
		}
		cur = next
	}
	return cur
}

func resolveParams(doc map[string]any, raw []any) []apiParam {
	var out []apiParam
	for _, pv := range raw {
		pm := asMap(resolveRef(doc, pv))
		if pm == nil {
			continue
		}
		out = append(out, apiParam{
			Name:     asStr(pm["name"]),
			In:       asStr(pm["in"]),
			Type:     schemaType(asMap(pm["schema"])),
			Desc:     asStr(pm["description"]),
			Required: asBool(pm["required"]),
		})
	}
	return out
}

func mergeParams(base, over []apiParam) []apiParam {
	seen := map[string]int{}
	var out []apiParam
	for _, p := range append(append([]apiParam{}, base...), over...) {
		key := p.In + "\x00" + p.Name
		if i, ok := seen[key]; ok {
			out[i] = p
			continue
		}
		seen[key] = len(out)
		out = append(out, p)
	}
	return out
}

func schemaType(s map[string]any) string {
	if s == nil {
		return "—"
	}
	if ref := asStr(s["$ref"]); ref != "" {
		parts := strings.Split(ref, "/")
		return parts[len(parts)-1]
	}
	if t := asStr(s["type"]); t != "" {
		if f := asStr(s["format"]); f != "" {
			return t + "/" + f
		}
		return t
	}
	for _, k := range []string{"allOf", "anyOf", "oneOf"} {
		if subs := asSlice(s[k]); len(subs) > 0 {
			var names []string
			for _, sub := range subs {
				names = append(names, schemaType(asMap(sub)))
			}
			return strings.Join(names, " | ")
		}
	}
	return "—"
}

func contentSummary(content map[string]any) string {
	var parts []string
	keys := make([]string, 0, len(content))
	for k := range content {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, ct := range keys {
		parts = append(parts, ct+" ("+schemaType(asMap(asMap(content[ct])["schema"]))+")")
	}
	return strings.Join(parts, ", ")
}

func requestSummary(doc map[string]any, opm map[string]any) string {
	rb := asMap(resolveRef(doc, opm["requestBody"]))
	if rb == nil {
		return ""
	}
	req := "Optional"
	if asBool(rb["required"]) {
		req = "Required"
	}
	content := contentSummary(asMap(rb["content"]))
	if content == "" {
		return "<p>" + req + ".</p>\n"
	}
	return "<p>" + req + ": <code>" + html.EscapeString(content) + "</code></p>\n"
}

func responseSummary(doc map[string]any, opm map[string]any) []apiResp {
	resps := asMap(opm["responses"])
	var out []apiResp
	for code, rv := range resps {
		rm := asMap(resolveRef(doc, rv))
		if rm == nil {
			continue
		}
		out = append(out, apiResp{Code: code, Desc: asStr(rm["description"]), Content: contentSummary(asMap(rm["content"]))})
	}
	sort.Slice(out, func(i, j int) bool { return respRank(out[i].Code) < respRank(out[j].Code) })
	return out
}

func respRank(code string) int {
	n, err := strconv.Atoi(code)
	if err != nil {
		return 10000 // "default" and friends last
	}
	return n
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func asStr(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// --- markdown renderer -----------------------------------------------------

var (
	headingRe    = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*$`)
	fenceRe      = regexp.MustCompile("^```(.*)$")
	listRe       = regexp.MustCompile(`^(\s*)([-*+]|\d+[.)])\s+(.*)$`)
	hrRe         = regexp.MustCompile(`^\s{0,3}((-\s*){3,}|(\*\s*){3,}|(_\s*){3,})\s*$`)
	blockquoteRe = regexp.MustCompile(`^\s{0,3}>\s?(.*)$`)
	tableSepRe   = regexp.MustCompile(`^\s*\|?[\s:|-]+\|?\s*$`)
)

type renderer struct {
	src       string // repo-relative source path (for link resolution)
	out       string // site-relative output path
	srcToOut  map[string]string
	outByName map[string]string // output basename -> output path (for links written as .html)
	slugs     map[string]int
	headings  []heading
}

func (r *renderer) slug(text string) string {
	base := slugify(text)
	if r.slugs == nil {
		r.slugs = map[string]int{}
	}
	n := r.slugs[base]
	r.slugs[base] = n + 1
	if n == 0 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, n)
}

// slugify follows GitHub's heading-anchor rules: lowercase, drop everything
// that is not a letter, digit, space, hyphen or underscore, spaces become
// hyphens.
func slugify(s string) string {
	var b strings.Builder
	for _, ch := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '-' || ch == '_':
			b.WriteRune(ch)
		case ch == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

func (r *renderer) render(md string) string {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	return r.blocks(strings.Split(md, "\n"))
}

func (r *renderer) blocks(lines []string) string {
	var b strings.Builder
	i := 0
	for i < len(lines) {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			i++
			continue
		}
		trimmed := strings.TrimSpace(line)
		if m := fenceRe.FindStringSubmatch(trimmed); m != nil {
			lang := strings.TrimSpace(m[1])
			i++
			var code []string
			for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
				code = append(code, lines[i])
				i++
			}
			if i < len(lines) {
				i++ // closing fence
			}
			cls := ""
			if lang != "" {
				cls = " class=\"language-" + html.EscapeString(lang) + "\""
			}
			b.WriteString("<pre><code" + cls + ">" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			text := strings.TrimRight(m[2], "# ")
			plain := plainText(text)
			id := r.slug(plain)
			r.headings = append(r.headings, heading{Level: len(m[1]), Text: plain, ID: id})
			fmt.Fprintf(&b, "<h%d id=\"%s\">%s</h%d>\n", len(m[1]), id, r.inline(text), len(m[1]))
			i++
			continue
		}
		if hrRe.MatchString(line) {
			b.WriteString("<hr />\n")
			i++
			continue
		}
		if isTableStart(lines, i) {
			htmlTable, next := r.table(lines, i)
			b.WriteString(htmlTable)
			i = next
			continue
		}
		if blockquoteRe.MatchString(line) {
			var inner []string
			for i < len(lines) {
				if m := blockquoteRe.FindStringSubmatch(lines[i]); m != nil {
					inner = append(inner, m[1])
					i++
				} else if strings.TrimSpace(lines[i]) == "" {
					break
				} else {
					break
				}
			}
			b.WriteString("<blockquote>\n" + r.blocks(inner) + "</blockquote>\n")
			continue
		}
		if listRe.MatchString(line) {
			htmlList, next := r.list(lines, i)
			b.WriteString(htmlList)
			i = next
			continue
		}
		if isHTMLBlock(line) {
			var inner []string
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				inner = append(inner, lines[i])
				i++
			}
			b.WriteString(strings.Join(inner, "\n") + "\n")
			continue
		}
		// Paragraph: until a blank line or a block opener.
		var para []string
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			if len(para) > 0 && (fenceRe.MatchString(strings.TrimSpace(lines[i])) || headingRe.MatchString(lines[i]) ||
				listRe.MatchString(lines[i]) || blockquoteRe.MatchString(lines[i]) || isTableStart(lines, i)) {
				break
			}
			para = append(para, strings.TrimSpace(lines[i]))
			i++
		}
		b.WriteString("<p>" + r.inline(strings.Join(para, " ")) + "</p>\n")
	}
	return b.String()
}

var blockTags = map[string]bool{
	"address": true, "article": true, "blockquote": true, "details": true, "div": true,
	"figure": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"hr": true, "ol": true, "p": true, "pre": true, "section": true, "table": true, "ul": true,
}

func isHTMLBlock(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "<") {
		return false
	}
	name := t[1:]
	if i := strings.IndexAny(name, " \t/>"); i >= 0 {
		name = name[:i]
	}
	return blockTags[strings.ToLower(name)]
}

func isTableStart(lines []string, i int) bool {
	if i+1 >= len(lines) || !strings.Contains(lines[i], "|") {
		return false
	}
	sep := strings.TrimSpace(lines[i+1])
	if !strings.Contains(sep, "-") || !tableSepRe.MatchString(sep) {
		return false
	}
	return true
}

func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	parts := strings.Split(line, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func (r *renderer) table(lines []string, i int) (string, int) {
	head := splitRow(lines[i])
	seps := splitRow(lines[i+1])
	i += 2
	var b strings.Builder
	b.WriteString("<table><thead><tr>")
	for _, c := range head {
		b.WriteString("<th>" + r.inline(c) + "</th>")
	}
	b.WriteString("</tr></thead><tbody>\n")
	_ = seps
	for i < len(lines) && strings.TrimSpace(lines[i]) != "" && strings.Contains(lines[i], "|") {
		row := splitRow(lines[i])
		b.WriteString("<tr>")
		for _, c := range row {
			b.WriteString("<td>" + r.inline(c) + "</td>")
		}
		b.WriteString("</tr>\n")
		i++
	}
	b.WriteString("</tbody></table>\n")
	return b.String(), i
}

func indentOf(line string) int {
	n := 0
	for _, ch := range line {
		if ch == ' ' {
			n++
		} else if ch == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func dedent(line string, n int) string {
	for n > 0 && len(line) > 0 {
		if line[0] == ' ' {
			line, n = line[1:], n-1
		} else if line[0] == '\t' {
			line, n = line[1:], n-4
		} else {
			break
		}
	}
	return line
}

func (r *renderer) list(lines []string, start int) (string, int) {
	first := listRe.FindStringSubmatch(lines[start])
	base := len(first[1])
	ordered := first[2][0] >= '0' && first[2][0] <= '9'
	startNum := 1
	if ordered {
		if n, err := strconv.Atoi(strings.TrimRight(first[2], ".)")); err == nil {
			startNum = n
		}
	}
	tag := "ul"
	if ordered {
		tag = "ol"
	}
	var b strings.Builder
	if ordered && startNum != 1 {
		fmt.Fprintf(&b, "<ol start=\"%d\">\n", startNum)
	} else {
		b.WriteString("<" + tag + ">\n")
	}
	i := start
	for i < len(lines) {
		m := listRe.FindStringSubmatchIndex(lines[i])
		if m == nil {
			break
		}
		mm := listRe.FindStringSubmatch(lines[i])
		if len(mm[1]) != base {
			break
		}
		contentCol := m[6] // byte offset of group 3 (content)
		content := []string{mm[3]}
		i++
	item:
		for i < len(lines) {
			ln := lines[i]
			if strings.TrimSpace(ln) == "" {
				j := i
				for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
					j++
				}
				if j >= len(lines) {
					i = j
					break item
				}
				if nm := listRe.FindStringSubmatch(lines[j]); nm != nil && len(nm[1]) == base {
					i = j
					break item
				}
				if indentOf(lines[j]) > base {
					content = append(content, "")
					i = j
					continue item
				}
				i = j
				break item
			}
			if nm := listRe.FindStringSubmatch(ln); nm != nil && len(nm[1]) == base {
				break item
			}
			content = append(content, dedent(ln, contentCol))
			i++
		}
		// Task-list items: "- [ ] text" / "- [x] text".
		prefix := ""
		if len(content) > 0 {
			c := content[0]
			if strings.HasPrefix(c, "[ ] ") || strings.HasPrefix(c, "[x] ") || strings.HasPrefix(c, "[X] ") {
				checked := ""
				if c[1] != ' ' {
					checked = " checked"
				}
				prefix = "<input type=\"checkbox\" disabled" + checked + " /> "
				content[0] = c[4:]
			}
		}
		b.WriteString("<li>" + prefix + r.blocks(content) + "</li>\n")
	}
	b.WriteString("</" + tag + ">\n")
	return b.String(), i
}

// inline renders inline markdown: code spans, links, images, emphasis,
// strikethrough, autolinks, and a small allowlist of raw HTML tags.
// Everything else is escaped.
func (r *renderer) inline(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '`':
			n := 0
			for i+n < len(s) && s[i+n] == '`' {
				n++
			}
			ticks := strings.Repeat("`", n)
			if j := strings.Index(s[i+n:], ticks); j >= 0 {
				b.WriteString("<code>" + html.EscapeString(s[i+n:i+n+j]) + "</code>")
				i += n + j + n
			} else {
				b.WriteString(ticks)
				i += n
			}
		case c == '!' && i+1 < len(s) && s[i+1] == '[':
			if text, dest, end, ok := parseLink(s, i+1); ok {
				fmt.Fprintf(&b, "<img src=\"%s\" alt=\"%s\" />", html.EscapeString(r.rewrite(dest, true)), html.EscapeString(text))
				i = end
			} else {
				b.WriteByte(c)
				i++
			}
		case c == '[':
			if text, dest, end, ok := parseLink(s, i); ok {
				b.WriteString("<a href=\"" + html.EscapeString(r.rewrite(dest, false)) + "\">" + r.inline(text) + "</a>")
				i = end
			} else {
				b.WriteByte(c)
				i++
			}
		case c == '<':
			rest := s[i:]
			if j := strings.Index(rest, ">"); j > 0 {
				inner := rest[1:j]
				if strings.Contains(inner, "://") && !strings.ContainsAny(inner, " \t") {
					b.WriteString("<a href=\"" + html.EscapeString(inner) + "\">" + html.EscapeString(inner) + "</a>")
					i += j + 1
					continue
				}
			}
			if tag, n, ok := allowedTag(rest); ok {
				b.WriteString(tag)
				i += n
			} else {
				b.WriteString("&lt;")
				i++
			}
		case c == '*':
			if i+1 < len(s) && s[i+1] == '*' {
				if j := strings.Index(s[i+2:], "**"); j > 0 {
					b.WriteString("<strong>" + r.inline(s[i+2:i+2+j]) + "</strong>")
					i += 2 + j + 2
					continue
				}
			}
			if j := findClose(s, i+1, '*'); j > 0 {
				b.WriteString("<em>" + r.inline(s[i+1:j]) + "</em>")
				i = j + 1
				continue
			}
			b.WriteByte(c)
			i++
		case c == '_':
			if (i == 0 || !isAlnumByte(s[i-1])) && i+1 < len(s) && s[i+1] == '_' {
				if j := strings.Index(s[i+2:], "__"); j > 0 {
					b.WriteString("<strong>" + r.inline(s[i+2:i+2+j]) + "</strong>")
					i += 2 + j + 2
					continue
				}
			}
			if i == 0 || !isAlnumByte(s[i-1]) {
				if j := findCloseUnderscore(s, i+1); j > 0 {
					b.WriteString("<em>" + r.inline(s[i+1:j]) + "</em>")
					i = j + 1
					continue
				}
			}
			b.WriteByte(c)
			i++
		case c == '~' && i+1 < len(s) && s[i+1] == '~':
			if j := strings.Index(s[i+2:], "~~"); j > 0 {
				b.WriteString("<del>" + r.inline(s[i+2:i+2+j]) + "</del>")
				i += 2 + j + 2
				continue
			}
			b.WriteByte(c)
			i++
		case c == '&':
			b.WriteString("&amp;")
			i++
		case c == '>':
			b.WriteString("&gt;")
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func isAlnumByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// findClose returns the index of a plausible closing '*' (not preceded by
// whitespace, not part of '**'), or -1.
func findClose(s string, from int, marker byte) int {
	for j := from; j < len(s); j++ {
		if s[j] != marker {
			continue
		}
		if j > from && s[j-1] != ' ' && s[j-1] != '\t' && (j+1 >= len(s) || marker != '*' || s[j+1] != '*') {
			return j
		}
	}
	return -1
}

func findCloseUnderscore(s string, from int) int {
	for j := from; j < len(s); j++ {
		if s[j] == '_' && (j+1 >= len(s) || !isAlnumByte(s[j+1])) && s[j-1] != ' ' {
			return j
		}
	}
	return -1
}

var allowedTagRe = regexp.MustCompile(`^</?(br|details|summary|sub|sup|kbd|hr)\b[^>]*>`)

func allowedTag(s string) (string, int, bool) {
	m := allowedTagRe.FindString(s)
	if m == "" {
		return "", 0, false
	}
	return m, len(m), true
}

// parseLink parses "[text](dest)" or "[text](dest \"title\")" at s[i]=='['.
func parseLink(s string, i int) (text, dest string, end int, ok bool) {
	close := strings.Index(s[i:], "](")
	if close < 0 {
		return "", "", 0, false
	}
	text = s[i+1 : i+close]
	rest := s[i+close+2:]
	endParen := strings.Index(rest, ")")
	if endParen < 0 {
		return "", "", 0, false
	}
	dest = strings.TrimSpace(rest[:endParen])
	if sp := strings.IndexAny(dest, " \t\"'"); sp > 0 {
		dest = dest[:sp]
	}
	return text, dest, i + close + 2 + endParen + 1, true
}

// plainText strips inline markup, keeping the readable text — used for
// heading titles and slugs.
func plainText(s string) string {
	// Code spans first so markers inside them are kept as text.
	var b strings.Builder
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '`':
			n := 0
			for i+n < len(s) && s[i+n] == '`' {
				n++
			}
			if j := strings.Index(s[i+n:], strings.Repeat("`", n)); j >= 0 {
				b.WriteString(s[i+n : i+n+j])
				i += n + j + n
			} else {
				i += n
			}
		case c == '[' || (c == '!' && i+1 < len(s) && s[i+1] == '['):
			at := i
			if c == '!' {
				at = i + 1
			}
			if text, _, end, ok := parseLink(s, at); ok {
				b.WriteString(plainText(text))
				i = end
			} else {
				b.WriteByte(c)
				i++
			}
		case c == '*' || c == '_':
			i++ // drop emphasis markers
		case c == '<':
			if j := strings.Index(s[i:], ">"); j > 0 {
				inner := s[i+1 : i+j]
				if strings.Contains(inner, "://") {
					b.WriteString(inner)
				}
				i += j + 1
			} else {
				b.WriteByte(c)
				i++
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return strings.TrimSpace(b.String())
}

// rewrite maps a markdown link destination from this page's source file:
// same-site pages become relative .html links, everything else relative
// is pointed at the repository on GitHub (blob for files, tree for
// directories, raw for images).
func (r *renderer) rewrite(dest string, isImage bool) string {
	dest = strings.TrimSpace(dest)
	if dest == "" || strings.HasPrefix(dest, "#") {
		return dest
	}
	if strings.Contains(dest, "://") || strings.HasPrefix(dest, "mailto:") || strings.HasPrefix(dest, "tel:") {
		return dest
	}
	file, anchor, _ := strings.Cut(dest, "#")
	if file == "" {
		return dest
	}
	isDir := strings.HasSuffix(file, "/")
	resolved := path.Join(path.Dir(r.src), file)
	resolved = strings.TrimSuffix(resolved, "/")
	// path.Join drops a trailing slash; detect directories again from
	// whether the target is a known page or ends with "/" originally.
	if out, ok := r.srcToOut[resolved]; ok {
		rel := relOut(path.Dir(r.out), out)
		if resolved == "api/openapi.yaml" {
			return rel // anchors into the spec YAML are meaningless
		}
		if anchor != "" {
			return rel + "#" + anchor
		}
		return rel
	}
	// A link written directly against a generated page name
	// ("api-reference.html") resolves inside the site.
	if out, ok := r.outByName[path.Base(file)]; ok && !strings.Contains(file, "/") {
		rel := relOut(path.Dir(r.out), out)
		if anchor != "" {
			return rel + "#" + anchor
		}
		return rel
	}
	// Fall back to a basename match (links like "api.md" from a sibling
	// directory whose srcToOut key carries its own directory).
	for src, out := range r.srcToOut {
		if path.Base(src) == path.Base(resolved) && !strings.Contains(src, "/recipes/") {
			rel := relOut(path.Dir(r.out), out)
			if anchor != "" {
				return rel + "#" + anchor
			}
			return rel
		}
	}
	if isImage {
		return "https://raw.githubusercontent.com/Dvorinka/herald/main/" + resolved
	}
	if isDir {
		return repoURL + "/tree/main/" + resolved
	}
	return repoURL + "/blob/main/" + resolved + anchorSuffix(anchor)
}

func anchorSuffix(anchor string) string {
	if anchor == "" {
		return ""
	}
	return "#" + anchor
}

func relOut(fromDir, target string) string {
	// Site outputs are root-level or one directory deep (recipes/), so
	// climbing to the root and back down is always a correct relative path.
	if fromDir == "." || fromDir == "" {
		return target
	}
	return strings.Repeat("../", strings.Count(fromDir, "/")+1) + target
}
