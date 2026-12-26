// Package surface is the generated coverage map and OpenAPI operation
// metadata shared by the CLI and the task-shaped MCP server. It makes
// "every API operation has a CLI/MCP decision" a compile- and CI-checked
// invariant rather than a document that drifts.
package surface

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/Dvorinka/herald/api"
)

// Spec is the parsed api/openapi.yaml contract.
type Spec struct {
	Operations []Operation
	ByID       map[string]*Operation
}

// Operation is one HTTP operation with the fields the generic CLI/MCP
// dispatchers need: method, path template, parameters and body fields.
type Operation struct {
	ID          string
	Method      string
	Path        string
	Summary     string
	Description string
	Tag         string
	Since       string

	PathParams   []Field
	QueryParams  []Field
	HeaderParams []Field
	BodyFields   []Field
	HasBody      bool
	BodyRequired bool
	BodyFreeform bool
}

// Field is one path/query/header parameter or request-body field.
type Field struct {
	Name        string // normalized agent/CLI argument name
	RawName     string // original OpenAPI parameter or JSON body field name
	In          string // path | query | header | body
	Required    bool
	Description string
	Schema      Schema
}

// Schema is the small JSON Schema subset the contract uses.
type Schema struct {
	Type        string
	Format      string
	Enum        []string
	Description string
	Properties  map[string]Schema
	Required    []string
	Items       *Schema
	Additional  bool
	Minimum     *float64
	Maximum     *float64
	Default     any
}

var (
	specOnce sync.Once
	specVal  *Spec
	specErr  error
)

// Load parses the embedded contract once per process.
func Load() (*Spec, error) {
	specOnce.Do(func() { specVal, specErr = parseSpec(api.JSON()) })
	return specVal, specErr
}

// MustLoad panics when the embedded contract is unparsable (a build error,
// caught by api tests before a binary ever ships).
func MustLoad() *Spec {
	s, err := Load()
	if err != nil {
		panic(err)
	}
	return s
}

func parseSpec(raw []byte) (*Spec, error) {
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("parse openapi json: %w", err)
	}
	paths, _ := root["paths"].(map[string]any)
	if len(paths) == 0 {
		return nil, fmt.Errorf("openapi has no paths")
	}
	methods := map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true}
	out := &Spec{ByID: map[string]*Operation{}}
	for path, rawPath := range paths {
		item, ok := rawPath.(map[string]any)
		if !ok {
			continue
		}
		var sharedParams []any
		if ps, ok := item["parameters"].([]any); ok {
			sharedParams = ps
		}
		for method, rawOp := range item {
			method = strings.ToLower(method)
			if !methods[method] {
				continue
			}
			obj, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			op := Operation{Method: strings.ToUpper(method), Path: path}
			op.ID, _ = obj["operationId"].(string)
			if op.ID == "" {
				continue
			}
			op.Summary, _ = obj["summary"].(string)
			op.Description, _ = obj["description"].(string)
			op.Since, _ = obj["x-herald-since"].(string)
			if tags, ok := obj["tags"].([]any); ok && len(tags) > 0 {
				op.Tag, _ = tags[0].(string)
			}
			params := append([]any{}, sharedParams...)
			if own, ok := obj["parameters"].([]any); ok {
				params = append(params, own...)
			}
			seenParam := map[string]bool{}
			for _, p := range params {
				pm, ok := p.(map[string]any)
				if !ok {
					continue
				}
				pm = resolveMap(root, pm)
				name, _ := pm["name"].(string)
				in, _ := pm["in"].(string)
				if name == "" || in == "" {
					continue
				}
				key := in + ":" + name
				if seenParam[key] {
					continue
				}
				seenParam[key] = true
				if in == "header" && (strings.EqualFold(name, "Herald-Project") || strings.EqualFold(name, "X-Herald-CSRF")) {
					continue
				}
				f := Field{
					Name:        normalizeArgName(name, in),
					RawName:     name,
					In:          in,
					Required:    pm["required"] == true,
					Description: stringVal(pm["description"]),
				}
				if sm, ok := pm["schema"].(map[string]any); ok {
					f.Schema = parseSchema(root, sm, 0)
				}
				if in == "header" && strings.EqualFold(name, "Idempotency-Key") {
					f.Name = "idempotency_key"
				}
				switch in {
				case "path":
					op.PathParams = append(op.PathParams, f)
				case "query":
					op.QueryParams = append(op.QueryParams, f)
				case "header":
					op.HeaderParams = append(op.HeaderParams, f)
				}
			}
			// Keep path params in template order and cover any undeclared ones.
			templateParams := pathParams(path)
			if len(op.PathParams) == 0 && len(templateParams) > 0 {
				for _, name := range templateParams {
					op.PathParams = append(op.PathParams, Field{Name: name, RawName: name, In: "path", Required: true, Schema: Schema{Type: "string"}})
				}
			} else {
				ordered := make([]Field, 0, len(templateParams))
				for _, name := range templateParams {
					for _, f := range op.PathParams {
						if f.Name == name {
							ordered = append(ordered, f)
							break
						}
					}
				}
				if len(ordered) == len(op.PathParams) {
					op.PathParams = ordered
				}
			}
			if rb, ok := obj["requestBody"].(map[string]any); ok {
				op.HasBody = true
				op.BodyRequired = rb["required"] == true
				content, _ := rb["content"].(map[string]any)
				if jm, ok := content["application/json"].(map[string]any); ok {
					if sm, ok := jm["schema"].(map[string]any); ok {
						schema := parseSchema(root, sm, 0)
						op.BodyFreeform = len(schema.Properties) == 0 && (schema.Type == "object" || schema.Type == "")
						names := make([]string, 0, len(schema.Properties))
						for name := range schema.Properties {
							names = append(names, name)
						}
						sort.Strings(names)
						reqSet := map[string]bool{}
						for _, r := range schema.Required {
							reqSet[r] = true
						}
						for _, name := range names {
							ps := schema.Properties[name]
							desc := ps.Description
							op.BodyFields = append(op.BodyFields, Field{
								Name:        name,
								RawName:     name,
								In:          "body",
								Required:    reqSet[name],
								Description: desc,
								Schema:      ps,
							})
						}
					}
				}
			}
			out.Operations = append(out.Operations, op)
			out.ByID[op.ID] = &out.Operations[len(out.Operations)-1]
		}
	}
	sort.Slice(out.Operations, func(i, j int) bool { return out.Operations[i].ID < out.Operations[j].ID })
	out.ByID = map[string]*Operation{}
	for i := range out.Operations {
		out.ByID[out.Operations[i].ID] = &out.Operations[i]
	}
	return out, nil
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func normalizeArgName(name, in string) string {
	if in == "header" {
		switch strings.ToLower(name) {
		case "idempotency-key":
			return "idempotency_key"
		case "x-herald-operator-token":
			return "operator_token"
		case "x-herald-bootstrap-token":
			return "bootstrap_token"
		}
	}
	return name
}

func pathParams(path string) []string {
	var out []string
	for {
		start := strings.IndexByte(path, '{')
		if start < 0 {
			break
		}
		end := strings.IndexByte(path[start:], '}')
		if end < 0 {
			break
		}
		out = append(out, path[start+1:start+end])
		path = path[start+end+1:]
	}
	return out
}

func resolveMap(root map[string]any, m map[string]any) map[string]any {
	seen := 0
	for {
		ref, ok := m["$ref"].(string)
		if !ok || ref == "" || seen > 8 {
			return m
		}
		seen++
		target := lookupRef(root, ref)
		if target == nil {
			return m
		}
		m = target
	}
}

func lookupRef(root map[string]any, ref string) map[string]any {
	if !strings.HasPrefix(ref, "#/") {
		return nil
	}
	var node any = root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		m, ok := node.(map[string]any)
		if !ok {
			return nil
		}
		node = m[part]
	}
	m, _ := node.(map[string]any)
	return m
}

func parseSchema(root map[string]any, raw map[string]any, depth int) Schema {
	if depth > 12 {
		return Schema{Type: "object"}
	}
	raw = resolveMap(root, raw)
	s := Schema{
		Type:        typeName(raw["type"]),
		Format:      stringVal(raw["format"]),
		Description: stringVal(raw["description"]),
		Default:     raw["default"],
	}
	if enum, ok := raw["enum"].([]any); ok {
		for _, e := range enum {
			if str, ok := e.(string); ok {
				s.Enum = append(s.Enum, str)
			}
		}
	}
	if v, ok := numberVal(raw["minimum"]); ok {
		s.Minimum = &v
	}
	if v, ok := numberVal(raw["maximum"]); ok {
		s.Maximum = &v
	}
	if ap, ok := raw["additionalProperties"].(bool); ok {
		s.Additional = ap
	} else if _, ok := raw["additionalProperties"].(map[string]any); ok {
		s.Additional = true
	}
	if props, ok := raw["properties"].(map[string]any); ok {
		s.Properties = map[string]Schema{}
		for name, p := range props {
			if pm, ok := p.(map[string]any); ok {
				s.Properties[name] = parseSchema(root, pm, depth+1)
			}
		}
		if s.Type == "" {
			s.Type = "object"
		}
	}
	if req, ok := raw["required"].([]any); ok {
		for _, r := range req {
			if str, ok := r.(string); ok {
				s.Required = append(s.Required, str)
			}
		}
	}
	if items, ok := raw["items"].(map[string]any); ok {
		is := parseSchema(root, items, depth+1)
		s.Items = &is
		if s.Type == "" {
			s.Type = "array"
		}
	}
	for _, combo := range []string{"allOf", "oneOf", "anyOf"} {
		list, ok := raw[combo].([]any)
		if !ok || len(list) == 0 {
			continue
		}
		if combo == "allOf" {
			if s.Properties == nil {
				s.Properties = map[string]Schema{}
			}
			reqSet := map[string]bool{}
			for _, r := range s.Required {
				reqSet[r] = true
			}
			for _, item := range list {
				if im, ok := item.(map[string]any); ok {
					cs := parseSchema(root, im, depth+1)
					if cs.Type != "" && cs.Type != "object" && s.Type == "" {
						s.Type = cs.Type
					}
					for k, v := range cs.Properties {
						s.Properties[k] = v
					}
					for _, r := range cs.Required {
						reqSet[r] = true
					}
					if s.Description == "" {
						s.Description = cs.Description
					}
					if len(s.Enum) == 0 {
						s.Enum = cs.Enum
					}
					if s.Items == nil && cs.Items != nil {
						s.Items = cs.Items
					}
				}
			}
			for r := range reqSet {
				s.Required = append(s.Required, r)
			}
			if s.Type == "" {
				s.Type = "object"
			}
			continue
		}
		// oneOf/anyOf: prefer the first non-null variant's shape.
		for _, item := range list {
			if im, ok := item.(map[string]any); ok {
				if typeName(im["type"]) == "null" {
					continue
				}
				cs := parseSchema(root, im, depth+1)
				if s.Type == "" {
					s.Type = cs.Type
				}
				if s.Format == "" {
					s.Format = cs.Format
				}
				if len(s.Enum) == 0 {
					s.Enum = cs.Enum
				}
				if s.Items == nil && cs.Items != nil {
					s.Items = cs.Items
				}
				if len(s.Properties) == 0 && len(cs.Properties) > 0 {
					s.Properties = cs.Properties
					s.Required = cs.Required
				}
				break
			}
		}
	}
	if s.Type == "" {
		if s.Properties != nil {
			s.Type = "object"
		} else if s.Items != nil {
			s.Type = "array"
		} else if len(s.Enum) > 0 {
			s.Type = "string"
		}
	}
	return s
}

func typeName(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok && s != "null" {
				return s
			}
		}
		return "string"
	}
	return ""
}

func numberVal(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// AllFields returns path, query, header and body fields in dispatch order.
func (o *Operation) AllFields() []Field {
	out := make([]Field, 0, len(o.PathParams)+len(o.QueryParams)+len(o.HeaderParams)+len(o.BodyFields))
	out = append(out, o.PathParams...)
	out = append(out, o.QueryParams...)
	out = append(out, o.HeaderParams...)
	out = append(out, o.BodyFields...)
	return out
}

// LookupField finds a parameter/body field by normalized MCP argument name.
func (o *Operation) LookupField(name string) (Field, bool) {
	for _, f := range o.AllFields() {
		if argNameEqual(f.Name, name) {
			return f, true
		}
	}
	return Field{}, false
}

func argNameEqual(a, b string) bool {
	if a == b {
		return true
	}
	na := strings.ToLower(strings.ReplaceAll(a, "-", "_"))
	nb := strings.ToLower(strings.ReplaceAll(b, "-", "_"))
	return na == nb
}

// IsResend reports whether the operation is a Resend-compatibility alias.
func (o *Operation) IsResend() bool { return strings.HasPrefix(o.Path, "/resend/") }

// IsExcluded reports whether the operation was deliberately excluded from
// both agent surfaces.
func (o *Operation) IsExcluded() bool {
	cov, err := Coverage()
	if err != nil {
		return false
	}
	dec, ok := cov.Operations[o.ID]
	return ok && dec.Excluded != ""
}
