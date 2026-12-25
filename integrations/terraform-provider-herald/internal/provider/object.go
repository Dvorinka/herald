package provider

import (
	"encoding/json"
	"fmt"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	"github.com/zclconf/go-cty/cty/msgpack"
)

// object is a decoded schema object keyed by attribute name. Every schema
// attribute is present; null and unknown values are kept as cty values.
type object map[string]cty.Value

func (s blockSchema) newObject() object {
	o := make(object, len(s.attributes))
	for _, a := range s.attributes {
		o[a.Name] = cty.NullVal(a.Type)
	}
	return o
}

func (s blockSchema) decodeDynamicValue(dv tfplugin6.DynamicValue) (cty.Value, error) {
	switch {
	case len(dv.MsgPack) > 0:
		return msgpack.Unmarshal(dv.MsgPack, s.objectType)
	case len(dv.JSON) > 0:
		return ctyjson.Unmarshal(dv.JSON, s.objectType)
	default:
		return cty.NullVal(s.objectType), nil
	}
}

func (s blockSchema) encodeDynamicValue(v cty.Value) (tfplugin6.DynamicValue, error) {
	raw, err := msgpack.Marshal(v, s.objectType)
	if err != nil {
		return tfplugin6.DynamicValue{}, err
	}
	return tfplugin6.DynamicValue{MsgPack: raw}, nil
}

func (s blockSchema) encodeNull() tfplugin6.DynamicValue {
	raw, _ := msgpack.Marshal(cty.NullVal(s.objectType), s.objectType)
	return tfplugin6.DynamicValue{MsgPack: raw}
}

// decodeObject converts a cty value to an object. The bool is false when the
// value is null (tfplugin6's absent state/config representation).
func (s blockSchema) decodeObject(v cty.Value) (object, bool, error) {
	if v.IsNull() {
		return nil, false, nil
	}
	if !v.IsKnown() {
		return nil, false, fmt.Errorf("top-level value is unknown")
	}
	if !v.Type().IsObjectType() {
		return nil, false, fmt.Errorf("expected object, got %s", v.Type().FriendlyName())
	}
	o := make(object, len(s.attributes))
	for _, a := range s.attributes {
		if v.Type().HasAttribute(a.Name) {
			o[a.Name] = v.GetAttr(a.Name)
		} else {
			o[a.Name] = cty.NullVal(a.Type)
		}
	}
	return o, true, nil
}

func (s blockSchema) decodeObjectDynamicValue(dv tfplugin6.DynamicValue) (object, bool, error) {
	v, err := s.decodeDynamicValue(dv)
	if err != nil {
		return nil, false, err
	}
	return s.decodeObject(v)
}

func (s blockSchema) decodeJSONValue(raw []byte) (cty.Value, error) {
	return ctyjson.Unmarshal(raw, s.objectType)
}

func (s blockSchema) objectCty(o object) cty.Value {
	vals := make(map[string]cty.Value, len(s.attributes))
	for _, a := range s.attributes {
		if v, ok := o[a.Name]; ok {
			vals[a.Name] = v
		} else {
			vals[a.Name] = cty.NullVal(a.Type)
		}
	}
	return cty.ObjectVal(vals)
}

func (s blockSchema) encodeObject(o object) (tfplugin6.DynamicValue, error) {
	return s.encodeDynamicValue(s.objectCty(o))
}

func cloneObject(in object) object {
	out := make(object, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (o object) known(name string) bool {
	v, ok := o[name]
	return ok && v.IsKnown() && !v.IsNull()
}

func (o object) isNull(name string) bool {
	v, ok := o[name]
	return !ok || !v.IsKnown() || v.IsNull()
}

func (o object) str(name string) string {
	if !o.known(name) {
		return ""
	}
	v := o[name]
	if !v.Type().Equals(cty.String) {
		return ""
	}
	return v.AsString()
}

func (o object) hasStr(name string) bool {
	return o.known(name) && o[name].Type().Equals(cty.String) && o.str(name) != ""
}

func (o object) boolVal(name string) bool {
	if !o.known(name) {
		return false
	}
	v := o[name]
	if !v.Type().Equals(cty.Bool) {
		return false
	}
	return v.True()
}

func (o object) intVal(name string) int64 {
	if !o.known(name) {
		return 0
	}
	v := o[name]
	if !v.Type().Equals(cty.Number) {
		return 0
	}
	i, _ := v.AsBigFloat().Int64()
	return i
}

func (o object) listVal(name string) []string {
	if !o.known(name) {
		return nil
	}
	v := o[name]
	if !v.Type().IsListType() && !v.Type().IsTupleType() && !v.Type().IsSetType() {
		return nil
	}
	if v.LengthInt() == 0 {
		return []string{}
	}
	out := make([]string, 0, v.LengthInt())
	for it := v.ElementIterator(); it.Next(); {
		_, ev := it.Element()
		if ev.IsKnown() && !ev.IsNull() && ev.Type().Equals(cty.String) {
			out = append(out, ev.AsString())
		}
	}
	return out
}

func (o object) setStr(name, v string) { o[name] = cty.StringVal(v) }
func (o object) setStrNull(name string) {
	o[name] = cty.NullVal(cty.String)
}
func (o object) setBool(name string, v bool) { o[name] = cty.BoolVal(v) }
func (o object) setBoolNull(name string) {
	o[name] = cty.NullVal(cty.Bool)
}
func (o object) setInt(name string, v int64) { o[name] = cty.NumberIntVal(v) }
func (o object) setIntNull(name string) {
	o[name] = cty.NullVal(cty.Number)
}
func (o object) setList(name string, vals []string) {
	if vals == nil {
		o[name] = cty.NullVal(typeStringList)
		return
	}
	if len(vals) == 0 {
		o[name] = cty.ListValEmpty(cty.String)
		return
	}
	elems := make([]cty.Value, len(vals))
	for i, v := range vals {
		elems[i] = cty.StringVal(v)
	}
	o[name] = cty.ListVal(elems)
}

func (o object) setFromPlan(name string, plan object) {
	if v, ok := plan[name]; ok {
		o[name] = v
	}
}

// valueChanged compares two attributes with cty equality (null/unknown aware).
func attrChanged(a, b cty.Value) bool {
	return !a.RawEquals(b)
}

// --- helpers matching the provider's JSON response decoding ----------------

func decodeString(m map[string]any, key string) cty.Value {
	if v, ok := m[key].(string); ok {
		return cty.StringVal(v)
	}
	return cty.NullVal(cty.String)
}

func decodeBool(m map[string]any, key string) cty.Value {
	if v, ok := m[key].(bool); ok {
		return cty.BoolVal(v)
	}
	return cty.NullVal(cty.Bool)
}

func decodeInt(m map[string]any, key string) cty.Value {
	if v, ok := m[key].(float64); ok {
		return cty.NumberIntVal(int64(v))
	}
	return cty.NullVal(cty.Number)
}

func decodeStringList(m map[string]any, key string) cty.Value {
	raw, ok := m[key]
	if !ok || raw == nil {
		return cty.NullVal(typeStringList)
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
		vals = append(vals, arr...)
	default:
		return cty.NullVal(typeStringList)
	}
	if len(vals) == 0 {
		return cty.ListValEmpty(cty.String)
	}
	elems := make([]cty.Value, len(vals))
	for i, v := range vals {
		elems[i] = cty.StringVal(v)
	}
	return cty.ListVal(elems)
}

func (o object) setField(name string, v cty.Value) { o[name] = v }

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

func (o object) optString(body map[string]any, key, attr string) {
	if o.known(attr) {
		body[key] = o.str(attr)
	}
}

func (o object) optInt(body map[string]any, key, attr string) {
	if o.known(attr) {
		body[key] = o.intVal(attr)
	}
}

func (o object) optBool(body map[string]any, key, attr string) {
	if o.known(attr) {
		body[key] = o.boolVal(attr)
	}
}

func (o object) optList(body map[string]any, key, attr string) error {
	if !o.known(attr) {
		return nil
	}
	vals := o.listVal(attr)
	if vals == nil {
		vals = []string{}
	}
	body[key] = vals
	return nil
}
