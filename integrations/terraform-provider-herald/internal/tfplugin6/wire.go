package tfplugin6

import (
	"fmt"
	"sort"

	"google.golang.org/protobuf/encoding/protowire"
)

func appendVarintField(dst []byte, num protowire.Number, v uint64) []byte {
	dst = protowire.AppendTag(dst, num, protowire.VarintType)
	return protowire.AppendVarint(dst, v)
}

func appendBoolField(dst []byte, num protowire.Number, v bool) []byte {
	if !v {
		return dst
	}
	return appendVarintField(dst, num, 1)
}

func appendStringField(dst []byte, num protowire.Number, v string) []byte {
	if v == "" {
		return dst
	}
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendString(dst, v)
}

func appendBytesField(dst []byte, num protowire.Number, v []byte) []byte {
	if len(v) == 0 {
		return dst
	}
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendBytes(dst, v)
}

func appendMessageField(dst []byte, num protowire.Number, inner []byte) []byte {
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendBytes(dst, inner)
}

type fieldFunc func(num protowire.Number, typ protowire.Type, bytesVal []byte, varint uint64) error

func forEachField(b []byte, fn fieldFunc) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		switch typ {
		case protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			if err := fn(num, typ, nil, v); err != nil {
				return err
			}
			b = b[m:]
		case protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			if err := fn(num, typ, v, 0); err != nil {
				return err
			}
			b = b[m:]
		case protowire.Fixed32Type, protowire.Fixed64Type:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return protowire.ParseError(m)
			}
			if err := fn(num, typ, nil, 0); err != nil {
				return err
			}
			b = b[m:]
		default:
			return fmt.Errorf("unsupported wire type %d for field %d", typ, num)
		}
	}
	return nil
}

func decodeString(b []byte) string { return string(b) }

func decodeDynamicValue(b []byte) (DynamicValue, error) {
	var dv DynamicValue
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			dv.MsgPack = append([]byte(nil), val...)
		case 2:
			dv.JSON = append([]byte(nil), val...)
		}
		return nil
	})
	return dv, err
}

func encodeDynamicValue(dv *DynamicValue) []byte {
	if dv == nil {
		return nil
	}
	var b []byte
	b = appendBytesField(b, 1, dv.MsgPack)
	b = appendBytesField(b, 2, dv.JSON)
	return b
}

func decodeDiagnostic(b []byte) (Diagnostic, error) {
	var d Diagnostic
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, v uint64) error {
		switch num {
		case 1:
			d.Severity = int(v)
		case 2:
			d.Summary = decodeString(val)
		case 3:
			d.Detail = decodeString(val)
		case 4:
			ap, err := decodeAttributePath(val)
			if err != nil {
				return err
			}
			d.Attribute = &ap
		}
		return nil
	})
	return d, err
}

func encodeDiagnostic(d Diagnostic) []byte {
	var b []byte
	if d.Severity != SeverityInvalid {
		b = appendVarintField(b, 1, uint64(d.Severity))
	}
	b = appendStringField(b, 2, d.Summary)
	b = appendStringField(b, 3, d.Detail)
	if d.Attribute != nil {
		b = appendMessageField(b, 4, encodeAttributePath(*d.Attribute))
	}
	return b
}

func encodeAttributePath(p AttributePath) []byte {
	var b []byte
	for _, name := range p.Steps {
		var step []byte
		step = appendStringField(step, 1, name)
		b = appendMessageField(b, 1, step)
	}
	return b
}

func decodeAttributePath(b []byte) (AttributePath, error) {
	var p AttributePath
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		if num != 1 {
			return nil
		}
		var name string
		if err := forEachField(val, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
			if num == 1 {
				name = decodeString(val)
			}
			return nil
		}); err != nil {
			return err
		}
		if name != "" {
			p.Steps = append(p.Steps, name)
		}
		return nil
	})
	return p, err
}

func encodeDiagnostics(dst []byte, field protowire.Number, diags []Diagnostic) []byte {
	for _, d := range diags {
		dst = appendMessageField(dst, field, encodeDiagnostic(d))
	}
	return dst
}

func encodeSchema(s Schema) []byte {
	var b []byte
	if s.Version != 0 {
		b = appendVarintField(b, 1, uint64(s.Version))
	}
	b = appendMessageField(b, 2, encodeBlock(s.Block))
	return b
}

func encodeBlock(bl Block) []byte {
	var b []byte
	if bl.Version != 0 {
		b = appendVarintField(b, 1, uint64(bl.Version))
	}
	for _, a := range bl.Attributes {
		b = appendMessageField(b, 2, encodeAttribute(a))
	}
	b = appendStringField(b, 4, bl.Description)
	return b
}

func encodeAttribute(a Attribute) []byte {
	var b []byte
	b = appendStringField(b, 1, a.Name)
	b = appendBytesField(b, 2, a.Type)
	b = appendStringField(b, 3, a.Description)
	b = appendBoolField(b, 4, a.Required)
	b = appendBoolField(b, 5, a.Optional)
	b = appendBoolField(b, 6, a.Computed)
	b = appendBoolField(b, 7, a.Sensitive)
	return b
}

func encodeSchemaMap(dst []byte, field protowire.Number, m map[string]Schema) []byte {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var entry []byte
		entry = appendStringField(entry, 1, k)
		entry = appendMessageField(entry, 2, encodeSchema(m[k]))
		dst = appendMessageField(dst, field, entry)
	}
	return dst
}

// --- RPC encoders ---------------------------------------------------------

func EncodeGetMetadataResponse(resp *GetMetadataResponse) []byte {
	var b []byte
	if resp.ProviderSchemaOptional {
		var caps []byte
		caps = appendBoolField(caps, 2, true)
		b = appendMessageField(b, 1, caps)
	}
	for _, name := range resp.Resources {
		var m []byte
		m = appendStringField(m, 1, name)
		b = appendMessageField(b, 4, m)
	}
	return b
}

func EncodeGetProviderSchemaResponse(resp *GetProviderSchemaResponse) []byte {
	var b []byte
	b = appendMessageField(b, 1, encodeSchema(resp.Provider))
	b = encodeSchemaMap(b, 2, resp.ResourceSchemas)
	b = encodeDiagnostics(b, 4, resp.Diagnostics)
	return b
}

func EncodeGetResourceIdentitySchemasResponse(resp *GetResourceIdentitySchemasResponse) []byte {
	return encodeDiagnostics(nil, 2, resp.Diagnostics)
}

func EncodeValidateProviderConfigResponse(resp *ValidateProviderConfigResponse) []byte {
	return encodeDiagnostics(nil, 2, resp.Diagnostics)
}

func EncodeValidateResourceConfigResponse(resp *ValidateResourceConfigResponse) []byte {
	return encodeDiagnostics(nil, 1, resp.Diagnostics)
}

func EncodeValidateDataResourceConfigResponse(resp *ValidateDataResourceConfigResponse) []byte {
	return encodeDiagnostics(nil, 1, resp.Diagnostics)
}

func EncodeConfigureProviderResponse(resp *ConfigureProviderResponse) []byte {
	return encodeDiagnostics(nil, 1, resp.Diagnostics)
}

func EncodeReadResourceResponse(resp *ReadResourceResponse) []byte {
	var b []byte
	if resp.NewState != nil {
		b = appendBytesField(b, 1, encodeDynamicValue(resp.NewState))
	}
	return encodeDiagnostics(b, 2, resp.Diagnostics)
}

func EncodePlanResourceChangeResponse(resp *PlanResourceChangeResponse) []byte {
	var b []byte
	if resp.PlannedState != nil {
		b = appendBytesField(b, 1, encodeDynamicValue(resp.PlannedState))
	}
	for _, p := range resp.RequiresReplace {
		b = appendMessageField(b, 2, encodeAttributePath(p))
	}
	return encodeDiagnostics(b, 4, resp.Diagnostics)
}

func EncodeApplyResourceChangeResponse(resp *ApplyResourceChangeResponse) []byte {
	var b []byte
	if resp.NewState != nil {
		b = appendBytesField(b, 1, encodeDynamicValue(resp.NewState))
	}
	return encodeDiagnostics(b, 3, resp.Diagnostics)
}

func EncodeImportResourceStateResponse(resp *ImportResourceStateResponse) []byte {
	var b []byte
	for _, imp := range resp.ImportedResources {
		var inner []byte
		inner = appendStringField(inner, 1, imp.TypeName)
		inner = appendBytesField(inner, 2, encodeDynamicValue(&imp.State))
		b = appendMessageField(b, 1, inner)
	}
	return encodeDiagnostics(b, 2, resp.Diagnostics)
}

func EncodeUpgradeResourceStateResponse(resp *UpgradeResourceStateResponse) []byte {
	var b []byte
	if resp.UpgradedState != nil {
		b = appendBytesField(b, 1, encodeDynamicValue(resp.UpgradedState))
	}
	return encodeDiagnostics(b, 2, resp.Diagnostics)
}

func EncodeReadDataSourceResponse(resp *ReadDataSourceResponse) []byte {
	var b []byte
	if resp.State != nil {
		b = appendBytesField(b, 1, encodeDynamicValue(resp.State))
	}
	return encodeDiagnostics(b, 2, resp.Diagnostics)
}

func EncodeGetFunctionsResponse(resp *GetFunctionsResponse) []byte {
	return encodeDiagnostics(nil, 2, resp.Diagnostics)
}

func EncodeStopProviderResponse(resp *StopProviderResponse) []byte {
	var b []byte
	b = appendStringField(b, 1, resp.Error)
	return b
}

// --- RPC decoders ---------------------------------------------------------

func DecodeValidateProviderConfigRequest(b []byte) (*ValidateProviderConfigRequest, error) {
	req := &ValidateProviderConfigRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		if num == 1 {
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		}
		return nil
	})
	return req, err
}

func DecodeValidateResourceConfigRequest(b []byte) (*ValidateResourceConfigRequest, error) {
	req := &ValidateResourceConfigRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		}
		return nil
	})
	return req, err
}

func DecodeValidateDataResourceConfigRequest(b []byte) (*ValidateDataResourceConfigRequest, error) {
	req := &ValidateDataResourceConfigRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		}
		return nil
	})
	return req, err
}

func DecodeConfigureProviderRequest(b []byte) (*ConfigureProviderRequest, error) {
	req := &ConfigureProviderRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TerraformVersion = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		}
		return nil
	})
	return req, err
}

func DecodeReadResourceRequest(b []byte) (*ReadResourceRequest, error) {
	req := &ReadResourceRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.CurrentState = dv
		}
		return nil
	})
	return req, err
}

func DecodePlanResourceChangeRequest(b []byte) (*PlanResourceChangeRequest, error) {
	req := &PlanResourceChangeRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.PriorState = dv
		case 3:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.ProposedNewState = dv
		case 4:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		case 5:
			req.PriorPrivate = append([]byte(nil), val...)
		}
		return nil
	})
	return req, err
}

func DecodeApplyResourceChangeRequest(b []byte) (*ApplyResourceChangeRequest, error) {
	req := &ApplyResourceChangeRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.PriorState = dv
		case 3:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.PlannedState = dv
		case 4:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		case 5:
			req.PlannedPrivate = append([]byte(nil), val...)
		}
		return nil
	})
	return req, err
}

func DecodeImportResourceStateRequest(b []byte) (*ImportResourceStateRequest, error) {
	req := &ImportResourceStateRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			req.ID = decodeString(val)
		}
		return nil
	})
	return req, err
}

func DecodeUpgradeResourceStateRequest(b []byte) (*UpgradeResourceStateRequest, error) {
	req := &UpgradeResourceStateRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, v uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			req.Version = int64(v)
		case 3:
			if err := forEachField(val, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
				switch num {
				case 1:
					req.RawState.JSON = append([]byte(nil), val...)
				case 2:
					if req.RawState.Flatmap == nil {
						req.RawState.Flatmap = map[string]string{}
					}
					var k, v string
					if err := forEachField(val, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
						if num == 1 {
							k = decodeString(val)
						} else if num == 2 {
							v = decodeString(val)
						}
						return nil
					}); err != nil {
						return err
					}
					req.RawState.Flatmap[k] = v
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return req, err
}

func DecodeReadDataSourceRequest(b []byte) (*ReadDataSourceRequest, error) {
	req := &ReadDataSourceRequest{}
	err := forEachField(b, func(num protowire.Number, _ protowire.Type, val []byte, _ uint64) error {
		switch num {
		case 1:
			req.TypeName = decodeString(val)
		case 2:
			dv, err := decodeDynamicValue(val)
			if err != nil {
				return err
			}
			req.Config = dv
		}
		return nil
	})
	return req, err
}
