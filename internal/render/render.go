// Package render substitutes {{variable}} placeholders in template parts.
//
// The syntax is deliberately small, Mustache-style: {{name}} inserts the
// value (HTML-escaped inside the html part) and {{{name}}} inserts it raw.
// There are no loops, conditionals, partials or nested lookups — a template
// body is HTML/text with holes, and rendering is total: every placeholder
// must have a value or the render fails naming the missing ones.
package render

import (
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/Dvorinka/herald/internal/mjml"
)

// ErrMalformed means a part contains a {{ that is not a valid placeholder.
var ErrMalformed = errors.New("malformed placeholder")

// MissingError lists the placeholders that have no value, in first-use order.
type MissingError struct {
	Names []string
}

func (e *MissingError) Error() string {
	return "missing values for variables: " + strings.Join(e.Names, ", ")
}

var placeholder = regexp.MustCompile(`\{\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}\}|\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)

var nameShape = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Name reports whether s is a valid variable name.
func Name(s string) bool {
	return len(s) <= 64 && nameShape.MatchString(s)
}

// Variables returns the placeholder names used across the parts, in
// first-use order, deduplicated. Nil parts are skipped.
func Variables(parts ...*string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range parts {
		if part == nil {
			continue
		}
		for _, m := range placeholder.FindAllStringSubmatch(*part, -1) {
			name := m[1]
			if name == "" {
				name = m[2]
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

// Validate reports ErrMalformed when a part contains {{ outside a valid
// placeholder, or a {{{ that is not a complete triple-brace placeholder
// ({{name}} starting at the second brace would otherwise silently render
// with a stray "{" prefix). Templates are validated at save time so
// send-time rendering of stored content cannot fail this way.
func Validate(parts ...*string) error {
	for _, part := range parts {
		if part == nil {
			continue
		}
		s := *part
		tripleStarts := map[int]bool{}
		for _, m := range placeholder.FindAllStringSubmatchIndex(s, -1) {
			if m[0]+3 <= len(s) && s[m[0]:m[0]+3] == "{{{" {
				tripleStarts[m[0]] = true
			}
		}
		for i := 0; i+3 <= len(s); i++ {
			if s[i:i+3] == "{{{" && !tripleStarts[i] {
				return ErrMalformed
			}
		}
		if strings.Contains(placeholder.ReplaceAllString(s, ""), "{{") {
			return ErrMalformed
		}
	}
	return nil
}

type Input struct {
	Subject string
	HTML    *string
	Text    *string
	// Format is "html" (default) or "mjml"; MJML HTML is compiled before
	// placeholders are substituted.
	Format string
}

// CompileHTML returns the HTML source for a template format: HTML unchanged,
// or MJML source compiled to HTML. Errors wrap mjml.ErrInvalid.
func CompileHTML(format string, html *string) (*string, error) {
	switch format {
	case "", "html":
		return html, nil
	case "mjml":
		if html == nil {
			return nil, fmt.Errorf("%w: mjml template has no source", mjml.ErrInvalid)
		}
		out, err := mjml.Compile(*html)
		if err != nil {
			return nil, err
		}
		return &out, nil
	default:
		return nil, fmt.Errorf("%w: unsupported template format %q", mjml.ErrInvalid, format)
	}
}

type Output struct {
	Subject   string
	HTML      *string
	Text      *string
	Variables []string
}

// Render substitutes every placeholder in the parts from vars. Extra values
// are ignored. In the HTML part {{name}} is HTML-escaped and {{{name}}} is
// raw; in the subject and text both forms insert the raw value.
func Render(in Input, vars map[string]string) (Output, error) {
	htmlSrc, err := CompileHTML(in.Format, in.HTML)
	if err != nil {
		return Output{}, err
	}
	if err := Validate(&in.Subject, htmlSrc, in.Text); err != nil {
		return Output{}, err
	}
	used := Variables(&in.Subject, htmlSrc, in.Text)
	var missing []string
	for _, name := range used {
		if _, ok := vars[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return Output{}, &MissingError{Names: missing}
	}
	out := Output{
		Subject:   substitute(in.Subject, vars, false),
		Variables: used,
	}
	if htmlSrc != nil {
		s := substitute(*htmlSrc, vars, true)
		out.HTML = &s
	}
	if in.Text != nil {
		s := substitute(*in.Text, vars, false)
		out.Text = &s
	}
	return out, nil
}

func substitute(s string, vars map[string]string, escape bool) string {
	return placeholder.ReplaceAllStringFunc(s, func(m string) string {
		sub := placeholder.FindStringSubmatch(m)
		name, raw := sub[1], true
		if name == "" {
			name, raw = sub[2], false
		}
		v := vars[name]
		if escape && !raw {
			return html.EscapeString(v)
		}
		return v
	})
}
