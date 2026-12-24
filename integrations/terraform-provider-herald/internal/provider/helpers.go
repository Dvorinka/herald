package provider

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func optString(body map[string]any, key string, v types.String) {
	if !v.IsNull() && !v.IsUnknown() {
		body[key] = v.ValueString()
	}
}

func optInt(body map[string]any, key string, v types.Int64) {
	if !v.IsNull() && !v.IsUnknown() {
		body[key] = v.ValueInt64()
	}
}

func optBool(body map[string]any, key string, v types.Bool) {
	if !v.IsNull() && !v.IsUnknown() {
		body[key] = v.ValueBool()
	}
}

func optList(ctx context.Context, body map[string]any, key string, l types.List) error {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	vals, err := stringList(ctx, l)
	if err != nil {
		return err
	}
	if vals == nil {
		vals = []string{}
	}
	body[key] = vals
	return nil
}

func fillStringList(ctx context.Context, m map[string]any, key string) types.List {
	raw, ok := m[key]
	if !ok || raw == nil {
		return types.ListNull(types.StringType)
	}
	vals := make([]string, 0)
	switch arr := raw.(type) {
	case []any:
		for _, v := range arr {
			if s, ok := v.(string); ok {
				vals = append(vals, s)
			}
		}
	case []string:
		vals = arr
	}
	l, err := listOfStrings(ctx, vals)
	if err != nil {
		return types.ListNull(types.StringType)
	}
	return l
}

func decodeMap(raw []byte) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func jsonUnmarshal(raw []byte, out any) error {
	return json.Unmarshal(raw, out)
}

func nestedMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return nil
}

func nestedString(m map[string]any, parent, key string) types.String {
	return decodeString(nestedMap(m, parent), key)
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
