package tfplugin6

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestDiagnosticAndPathRoundTrip(t *testing.T) {
	in := Diagnostic{
		Severity:  SeverityError,
		Summary:   "Create failed",
		Detail:    "boom",
		Attribute: &AttributePath{Steps: []string{"name"}},
	}
	out, err := decodeDiagnostic(encodeDiagnostic(in))
	if err != nil {
		t.Fatal(err)
	}
	if out.Severity != in.Severity || out.Summary != in.Summary || out.Detail != in.Detail {
		t.Fatalf("diagnostic mismatch: %+v", out)
	}
	if out.Attribute == nil || len(out.Attribute.Steps) != 1 || out.Attribute.Steps[0] != "name" {
		t.Fatalf("attribute path mismatch: %+v", out.Attribute)
	}
}

func TestDynamicValueRoundTrip(t *testing.T) {
	want := DynamicValue{MsgPack: []byte{0x81, 0xa1, 'a', 0x01}, JSON: []byte(`{}`)}
	got, err := decodeDynamicValue(encodeDynamicValue(&want))
	if err != nil {
		t.Fatal(err)
	}
	if string(got.MsgPack) != string(want.MsgPack) || string(got.JSON) != string(want.JSON) {
		t.Fatalf("dynamic value mismatch: %+v", got)
	}
}

func TestRequestDecode(t *testing.T) {
	var req []byte
	req = appendMessageField(req, 3, encodeDynamicValue(&DynamicValue{MsgPack: []byte{0x01}}))
	req = appendStringField(req, 1, "herald_domain")
	req = appendBytesField(req, 5, []byte("private"))
	plan, err := DecodePlanResourceChangeRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if plan.TypeName != "herald_domain" || len(plan.ProposedNewState.MsgPack) != 1 || string(plan.PriorPrivate) != "private" {
		t.Fatalf("plan request: %+v", plan)
	}

	var importReq []byte
	importReq = appendStringField(importReq, 1, "herald_domain")
	importReq = appendStringField(importReq, 2, "dom_1")
	ir, err := DecodeImportResourceStateRequest(importReq)
	if err != nil {
		t.Fatal(err)
	}
	if ir.TypeName != "herald_domain" || ir.ID != "dom_1" {
		t.Fatalf("import request: %+v", ir)
	}

	var raw []byte
	raw = appendStringField(raw, 1, "herald_domain")
	raw = appendVarintField(raw, 2, 0)
	var rs []byte
	rs = appendBytesField(rs, 1, []byte(`{"id":"dom_1"}`))
	raw = appendMessageField(raw, 3, rs)
	up, err := DecodeUpgradeResourceStateRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if up.TypeName != "herald_domain" || string(up.RawState.JSON) != `{"id":"dom_1"}` {
		t.Fatalf("upgrade request: %+v", up)
	}
}

func TestEncodeGetProviderSchemaContainsFields(t *testing.T) {
	typ, _ := []byte(`"string"`), 0
	resp := &GetProviderSchemaResponse{
		Provider: Schema{Block: Block{Attributes: []Attribute{{Name: "api_key", Type: typ, Optional: true, Sensitive: true}}}},
		ResourceSchemas: map[string]Schema{
			"herald_domain": {Block: Block{Attributes: []Attribute{{Name: "id", Type: typ, Computed: true}}}},
		},
	}
	raw := EncodeGetProviderSchemaResponse(resp)
	if len(raw) == 0 {
		t.Fatal("empty response")
	}
	// Field 1 (provider schema) and field 2 (resource schema map) must exist.
	var sawProvider, sawResources bool
	if err := forEachField(raw, func(num protowire.Number, _ protowire.Type, _ []byte, _ uint64) error {
		if num == 1 {
			sawProvider = true
		}
		if num == 2 {
			sawResources = true
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !sawProvider || !sawResources {
		t.Fatalf("provider=%v resources=%v", sawProvider, sawResources)
	}
}

type stubServer struct{}

func (stubServer) GetMetadata(context.Context) (*GetMetadataResponse, error) {
	return &GetMetadataResponse{Resources: []string{"herald_domain"}}, nil
}
func (stubServer) GetProviderSchema(context.Context) (*GetProviderSchemaResponse, error) {
	return &GetProviderSchemaResponse{}, nil
}
func (stubServer) GetResourceIdentitySchemas(context.Context) (*GetResourceIdentitySchemasResponse, error) {
	return &GetResourceIdentitySchemasResponse{}, nil
}
func (stubServer) ValidateProviderConfig(context.Context, *ValidateProviderConfigRequest) (*ValidateProviderConfigResponse, error) {
	return &ValidateProviderConfigResponse{}, nil
}
func (stubServer) ValidateResourceConfig(context.Context, *ValidateResourceConfigRequest) (*ValidateResourceConfigResponse, error) {
	return &ValidateResourceConfigResponse{}, nil
}
func (stubServer) ValidateDataResourceConfig(context.Context, *ValidateDataResourceConfigRequest) (*ValidateDataResourceConfigResponse, error) {
	return &ValidateDataResourceConfigResponse{}, nil
}
func (stubServer) ConfigureProvider(context.Context, *ConfigureProviderRequest) (*ConfigureProviderResponse, error) {
	return &ConfigureProviderResponse{}, nil
}
func (stubServer) ReadResource(context.Context, *ReadResourceRequest) (*ReadResourceResponse, error) {
	return &ReadResourceResponse{}, nil
}
func (stubServer) PlanResourceChange(context.Context, *PlanResourceChangeRequest) (*PlanResourceChangeResponse, error) {
	return &PlanResourceChangeResponse{}, nil
}
func (stubServer) ApplyResourceChange(context.Context, *ApplyResourceChangeRequest) (*ApplyResourceChangeResponse, error) {
	return &ApplyResourceChangeResponse{}, nil
}
func (stubServer) ImportResourceState(context.Context, *ImportResourceStateRequest) (*ImportResourceStateResponse, error) {
	return &ImportResourceStateResponse{}, nil
}
func (stubServer) UpgradeResourceState(context.Context, *UpgradeResourceStateRequest) (*UpgradeResourceStateResponse, error) {
	return &UpgradeResourceStateResponse{}, nil
}
func (stubServer) ReadDataSource(context.Context, *ReadDataSourceRequest) (*ReadDataSourceResponse, error) {
	return &ReadDataSourceResponse{}, nil
}
func (stubServer) GetFunctions(context.Context) (*GetFunctionsResponse, error) {
	return &GetFunctionsResponse{}, nil
}
func (stubServer) StopProvider(context.Context) (*StopProviderResponse, error) {
	return &StopProviderResponse{}, nil
}

func TestGRPCServiceRoundTrip(t *testing.T) {
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(grpc.ForceServerCodec(rawCodec{}))
	registerProviderServer(srv, stubServer{})
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var resp rawMessage
	if err := conn.Invoke(context.Background(), "/tfplugin6.Provider/GetMetadata", &rawMessage{}, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.data) == 0 {
		t.Fatal("empty GetMetadata response")
	}
}
