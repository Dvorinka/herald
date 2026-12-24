// Package mjml is a small clean-room MJML-to-HTML compiler for herald's
// opt-in `format: "mjml"` templates. It implements the common layout
// elements with inline CSS and stdlib XML parsing, and rejects unknown or
// malformed markup instead of silently dropping content.
package mjml

import (
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"sort"
	"strconv"
	"strings"
)

// ErrInvalid marks malformed or unsupported MJML input.
var ErrInvalid = errors.New("invalid MJML")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

type node struct {
	name     string
	attrs    map[string]string
	children []any // string or *node
}

func parse(src string) (*node, error) {
	dec := xml.NewDecoder(strings.NewReader(src))
	dec.AutoClose = []string{"mj-divider", "mj-spacer", "mj-image", "mj-newline"}
	var stack []*node
	var root *node
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalid("%v", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local, attrs: map[string]string{}}
			for _, a := range t.Attr {
				n.attrs[strings.ToLower(a.Name.Local)] = a.Value
			}
			if len(stack) == 0 {
				if root != nil {
					return nil, invalid("multiple root elements")
				}
				root = n
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1].name != t.Name.Local {
				return nil, invalid("unmatched closing tag </%s>", t.Name.Local)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 {
				if strings.TrimSpace(string(t)) != "" {
					return nil, invalid("text outside the root element")
				}
				continue
			}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, string(t))
		case xml.Comment, xml.Directive, xml.ProcInst:
			// Ignore comments, doctype and processing instructions.
		}
	}
	if root == nil {
		return nil, invalid("empty template")
	}
	if len(stack) > 0 {
		return nil, invalid("unclosed element <%s>", stack[len(stack)-1].name)
	}
	return root, nil
}

func textOf(n *node) string {
	var b strings.Builder
	for _, c := range n.children {
		switch v := c.(type) {
		case string:
			b.WriteString(v)
		case *node:
			b.WriteString(textOf(v))
		}
	}
	return strings.TrimSpace(b.String())
}

var voidTags = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}

func serializeHTML(nodes []any) string {
	var b strings.Builder
	for _, c := range nodes {
		switch v := c.(type) {
		case string:
			b.WriteString(html.EscapeString(v))
		case *node:
			fmt.Fprintf(&b, "<%s", v.name)
			for _, key := range sortedKeys(v.attrs) {
				fmt.Fprintf(&b, ` %s="%s"`, key, html.EscapeString(v.attrs[key]))
			}
			b.WriteString(">")
			if !voidTags[strings.ToLower(v.name)] {
				b.WriteString(serializeHTML(v.children))
				fmt.Fprintf(&b, "</%s>", v.name)
			}
		}
	}
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func attr(n *node, key, fallback string) string {
	if v, ok := n.attrs[key]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func px(v string, fallback int) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return strconv.Itoa(fallback) + "px"
	}
	if _, err := strconv.Atoi(v); err == nil {
		return v + "px"
	}
	return v
}

func paddingStyle(n *node, def string) string {
	p := attr(n, "padding", def)
	if p == "" {
		return ""
	}
	return "padding:" + p + ";"
}

func compileContent(n *node) (string, error) {
	switch n.name {
	case "mj-text":
		style := "font-family:" + attr(n, "font-family", "Arial,Helvetica,sans-serif") + ";" +
			"font-size:" + px(attr(n, "font-size", "14px"), 14) + ";" +
			"line-height:" + attr(n, "line-height", "1.5") + ";" +
			"color:" + attr(n, "color", "#000000") + ";" +
			"text-align:" + attr(n, "align", "left") + ";" +
			paddingStyle(n, "10px 25px") +
			"font-weight:" + attr(n, "font-weight", "normal") + ";"
		return `<div style="` + html.EscapeString(style) + `">` + serializeHTML(n.children) + `</div>`, nil
	case "mj-button":
		href := attr(n, "href", "")
		align := attr(n, "align", "center")
		inner := serializeHTML(n.children)
		if strings.TrimSpace(inner) == "" {
			return "", invalid("mj-button needs text")
		}
		bg := attr(n, "background-color", "#2563eb")
		color := attr(n, "color", "#ffffff")
		radius := attr(n, "border-radius", "4px")
		fontSize := px(attr(n, "font-size", "14px"), 14)
		pad := attr(n, "padding", "10px 20px")
		link := `<span style="display:inline-block;background-color:` + html.EscapeString(bg) + `;color:` + html.EscapeString(color) +
			`;border-radius:` + html.EscapeString(radius) + `;padding:` + html.EscapeString(pad) + `;font-size:` + html.EscapeString(fontSize) +
			`;text-decoration:none;">` + inner + `</span>`
		if href != "" {
			link = `<a href="` + html.EscapeString(href) + `" style="text-decoration:none;">` + link + `</a>`
		}
		return `<div style="text-align:` + html.EscapeString(align) + `;padding:` + html.EscapeString(attr(n, "container-padding", "10px 25px")) + `;">` + link + `</div>`, nil
	case "mj-image":
		src := attr(n, "src", "")
		if src == "" {
			return "", invalid("mj-image needs src")
		}
		img := `<img src="` + html.EscapeString(src) + `" alt="` + html.EscapeString(attr(n, "alt", "")) + `" style="display:block;border:0;max-width:100%;`
		if w := attr(n, "width", ""); w != "" {
			img += `width:` + html.EscapeString(px(w, 0)) + `;`
		}
		img += `height:auto;" />`
		if href := attr(n, "href", ""); href != "" {
			img = `<a href="` + html.EscapeString(href) + `">` + img + `</a>`
		}
		return `<div style="text-align:` + html.EscapeString(attr(n, "align", "center")) + `;padding:` + html.EscapeString(attr(n, "padding", "10px 25px")) + `;">` + img + `</div>`, nil
	case "mj-divider":
		color := attr(n, "border-color", "#e5e7eb")
		return `<div style="padding:` + html.EscapeString(attr(n, "padding", "10px 25px")) + `;"><hr style="border:0;border-top:1px solid ` + html.EscapeString(color) + `;margin:0;" /></div>`, nil
	case "mj-spacer":
		h := px(attr(n, "height", "20px"), 20)
		return `<div style="height:` + html.EscapeString(h) + `;line-height:` + html.EscapeString(h) + `;font-size:0;">&nbsp;</div>`, nil
	case "mj-raw":
		return serializeHTML(n.children), nil
	case "mj-newline":
		return `<br />`, nil
	default:
		return "", invalid("unsupported MJML element <%s>", n.name)
	}
}

func compileColumn(n *node) (string, error) {
	var b strings.Builder
	for _, c := range n.children {
		child, ok := c.(*node)
		if !ok {
			if strings.TrimSpace(fmt.Sprint(c)) != "" {
				return "", invalid("text is not allowed directly inside <mj-column>")
			}
			continue
		}
		out, err := compileContent(child)
		if err != nil {
			return "", err
		}
		b.WriteString(out)
	}
	style := "vertical-align:top;"
	if w := attr(n, "width", ""); w != "" {
		style += "width:" + w + ";"
	}
	if bg := attr(n, "background-color", ""); bg != "" {
		style += "background-color:" + bg + ";"
	}
	if pad := attr(n, "padding", ""); pad != "" {
		style += "padding:" + pad + ";"
	}
	return `<td style="` + html.EscapeString(style) + `">` + b.String() + `</td>`, nil
}

func compileSection(n *node) (string, error) {
	var cols strings.Builder
	colCount := 0
	for _, c := range n.children {
		child, ok := c.(*node)
		if !ok {
			if strings.TrimSpace(fmt.Sprint(c)) != "" {
				return "", invalid("text is not allowed directly inside <mj-section>")
			}
			continue
		}
		if child.name == "mj-column" {
			out, err := compileColumn(child)
			if err != nil {
				return "", err
			}
			cols.WriteString(out)
			colCount++
			continue
		}
		if child.name == "mj-raw" {
			out, err := compileContent(child)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&cols, `<td style="vertical-align:top;">%s</td>`, out)
			colCount++
			continue
		}
		return "", invalid("<mj-section> may only contain <mj-column> (got <%s>)", child.name)
	}
	if colCount == 0 {
		return "", invalid("<mj-section> needs at least one <mj-column>")
	}
	style := "width:100%;" + paddingStyle(n, "20px 0") +
		"background-color:" + attr(n, "background-color", "#ffffff") + ";"
	if ta := attr(n, "text-align", ""); ta != "" {
		style += "text-align:" + ta + ";"
	}
	return `<div style="` + html.EscapeString(style) + `"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tr>` + cols.String() + `</tr></table></div>`, nil
}

// Compile turns an MJML document into a self-contained HTML email body
// document. Only the layout subset herald supports is accepted; malformed
// or unsupported markup returns an error wrapping ErrInvalid.
func Compile(src string) (string, error) {
	root, err := parse(strings.TrimSpace(src))
	if err != nil {
		return "", err
	}
	if root.name != "mjml" {
		return "", invalid("root element must be <mjml> (got <%s>)", root.name)
	}
	title := ""
	var body *node
	for _, c := range root.children {
		child, ok := c.(*node)
		if !ok {
			if strings.TrimSpace(fmt.Sprint(c)) != "" {
				return "", invalid("text is not allowed directly inside <mjml>")
			}
			continue
		}
		switch child.name {
		case "mj-head":
			for _, h := range child.children {
				hn, ok := h.(*node)
				if !ok {
					continue
				}
				if hn.name == "mj-title" {
					title = textOf(hn)
				}
				// Other head elements (mj-preview, mj-font, mj-style,
				// mj-attributes) are accepted but have no effect in the
				// subset compiler.
			}
		case "mj-body":
			if body != nil {
				return "", invalid("only one <mj-body> is allowed")
			}
			body = child
		default:
			return "", invalid("<mjml> may only contain <mj-head> and <mj-body> (got <%s>)", child.name)
		}
	}
	if body == nil {
		return "", invalid("missing <mj-body>")
	}
	var content strings.Builder
	for _, c := range body.children {
		child, ok := c.(*node)
		if !ok {
			if strings.TrimSpace(fmt.Sprint(c)) != "" {
				return "", invalid("text is not allowed directly inside <mj-body>")
			}
			continue
		}
		switch child.name {
		case "mj-section":
			out, err := compileSection(child)
			if err != nil {
				return "", err
			}
			content.WriteString(out)
		case "mj-raw":
			out, err := compileContent(child)
			if err != nil {
				return "", err
			}
			content.WriteString(out)
		default:
			return "", invalid("<mj-body> may only contain <mj-section> (got <%s>)", child.name)
		}
	}
	if strings.TrimSpace(content.String()) == "" {
		return "", invalid("<mj-body> needs at least one <mj-section>")
	}
	bodyBg := attr(body, "background-color", "#ffffff")
	width := attr(body, "width", "600px")
	if _, err := strconv.Atoi(strings.TrimSuffix(width, "px")); err == nil && !strings.HasSuffix(width, "px") {
		width += "px"
	}
	if title == "" {
		title = "herald email"
	}
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>` +
		html.EscapeString(title) + `</title></head><body style="margin:0;padding:0;background-color:` + html.EscapeString(bodyBg) +
		`;"><div style="max-width:` + html.EscapeString(width) + `;margin:0 auto;background-color:` + html.EscapeString(bodyBg) + `;">` +
		content.String() + `</div></body></html>`, nil
}
