package tfplugin6

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
)

// Server is the provider implementation behind the tfplugin6 gRPC service.
type Server interface {
	GetMetadata(ctx context.Context) (*GetMetadataResponse, error)
	GetProviderSchema(ctx context.Context) (*GetProviderSchemaResponse, error)
	GetResourceIdentitySchemas(ctx context.Context) (*GetResourceIdentitySchemasResponse, error)
	ValidateProviderConfig(ctx context.Context, req *ValidateProviderConfigRequest) (*ValidateProviderConfigResponse, error)
	ValidateResourceConfig(ctx context.Context, req *ValidateResourceConfigRequest) (*ValidateResourceConfigResponse, error)
	ValidateDataResourceConfig(ctx context.Context, req *ValidateDataResourceConfigRequest) (*ValidateDataResourceConfigResponse, error)
	ConfigureProvider(ctx context.Context, req *ConfigureProviderRequest) (*ConfigureProviderResponse, error)
	ReadResource(ctx context.Context, req *ReadResourceRequest) (*ReadResourceResponse, error)
	PlanResourceChange(ctx context.Context, req *PlanResourceChangeRequest) (*PlanResourceChangeResponse, error)
	ApplyResourceChange(ctx context.Context, req *ApplyResourceChangeRequest) (*ApplyResourceChangeResponse, error)
	ImportResourceState(ctx context.Context, req *ImportResourceStateRequest) (*ImportResourceStateResponse, error)
	UpgradeResourceState(ctx context.Context, req *UpgradeResourceStateRequest) (*UpgradeResourceStateResponse, error)
	ReadDataSource(ctx context.Context, req *ReadDataSourceRequest) (*ReadDataSourceResponse, error)
	GetFunctions(ctx context.Context) (*GetFunctionsResponse, error)
	StopProvider(ctx context.Context) (*StopProviderResponse, error)
}

type rawMessage struct {
	data []byte
}

// rawCodec passes protobuf wire bytes through grpc without generated types.
type rawCodec struct{}

func (rawCodec) Marshal(v any) ([]byte, error) {
	switch m := v.(type) {
	case *rawMessage:
		return m.data, nil
	case rawMessage:
		return m.data, nil
	default:
		return nil, fmt.Errorf("tfplugin6: cannot marshal %T", v)
	}
}

func (rawCodec) Unmarshal(data []byte, v any) error {
	m, ok := v.(*rawMessage)
	if !ok {
		return fmt.Errorf("tfplugin6: cannot unmarshal into %T", v)
	}
	m.data = append(m.data[:0], data...)
	return nil
}

func (rawCodec) Name() string { return "proto" }

type handlerFunc func(ctx context.Context, req []byte) ([]byte, error)

func unaryHandler(fn handlerFunc) func(any, context.Context, func(any) error, grpc.UnaryServerInterceptor) (any, error) {
	return func(_ any, ctx context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
		in := &rawMessage{}
		if err := dec(in); err != nil {
			return nil, err
		}
		out, err := fn(ctx, in.data)
		if err != nil {
			return nil, err
		}
		return &rawMessage{data: out}, nil
	}
}

func wrap[Req, Resp any](
	decode func([]byte) (*Req, error),
	call func(context.Context, *Req) (*Resp, error),
	encode func(*Resp) []byte,
) handlerFunc {
	return func(ctx context.Context, b []byte) ([]byte, error) {
		req, err := decode(b)
		if err != nil {
			return nil, err
		}
		resp, err := call(ctx, req)
		if err != nil {
			return nil, err
		}
		return encode(resp), nil
	}
}

func registerProviderServer(reg grpc.ServiceRegistrar, impl Server) {
	methods := []grpc.MethodDesc{
		{MethodName: "GetMetadata", Handler: unaryHandler(func(ctx context.Context, _ []byte) ([]byte, error) {
			resp, err := impl.GetMetadata(ctx)
			if err != nil {
				return nil, err
			}
			return EncodeGetMetadataResponse(resp), nil
		})},
		{MethodName: "GetProviderSchema", Handler: unaryHandler(func(ctx context.Context, _ []byte) ([]byte, error) {
			resp, err := impl.GetProviderSchema(ctx)
			if err != nil {
				return nil, err
			}
			return EncodeGetProviderSchemaResponse(resp), nil
		})},
		{MethodName: "GetResourceIdentitySchemas", Handler: unaryHandler(func(ctx context.Context, _ []byte) ([]byte, error) {
			resp, err := impl.GetResourceIdentitySchemas(ctx)
			if err != nil {
				return nil, err
			}
			return EncodeGetResourceIdentitySchemasResponse(resp), nil
		})},
		{MethodName: "ValidateProviderConfig", Handler: unaryHandler(wrap(DecodeValidateProviderConfigRequest, impl.ValidateProviderConfig, EncodeValidateProviderConfigResponse))},
		{MethodName: "ValidateResourceConfig", Handler: unaryHandler(wrap(DecodeValidateResourceConfigRequest, impl.ValidateResourceConfig, EncodeValidateResourceConfigResponse))},
		{MethodName: "ValidateDataResourceConfig", Handler: unaryHandler(wrap(DecodeValidateDataResourceConfigRequest, impl.ValidateDataResourceConfig, EncodeValidateDataResourceConfigResponse))},
		{MethodName: "ConfigureProvider", Handler: unaryHandler(wrap(DecodeConfigureProviderRequest, impl.ConfigureProvider, EncodeConfigureProviderResponse))},
		{MethodName: "ReadResource", Handler: unaryHandler(wrap(DecodeReadResourceRequest, impl.ReadResource, EncodeReadResourceResponse))},
		{MethodName: "PlanResourceChange", Handler: unaryHandler(wrap(DecodePlanResourceChangeRequest, impl.PlanResourceChange, EncodePlanResourceChangeResponse))},
		{MethodName: "ApplyResourceChange", Handler: unaryHandler(wrap(DecodeApplyResourceChangeRequest, impl.ApplyResourceChange, EncodeApplyResourceChangeResponse))},
		{MethodName: "ImportResourceState", Handler: unaryHandler(wrap(DecodeImportResourceStateRequest, impl.ImportResourceState, EncodeImportResourceStateResponse))},
		{MethodName: "UpgradeResourceState", Handler: unaryHandler(wrap(DecodeUpgradeResourceStateRequest, impl.UpgradeResourceState, EncodeUpgradeResourceStateResponse))},
		{MethodName: "ReadDataSource", Handler: unaryHandler(wrap(DecodeReadDataSourceRequest, impl.ReadDataSource, EncodeReadDataSourceResponse))},
		{MethodName: "GetFunctions", Handler: unaryHandler(func(ctx context.Context, _ []byte) ([]byte, error) {
			resp, err := impl.GetFunctions(ctx)
			if err != nil {
				return nil, err
			}
			return EncodeGetFunctionsResponse(resp), nil
		})},
		{MethodName: "StopProvider", Handler: unaryHandler(func(ctx context.Context, _ []byte) ([]byte, error) {
			resp, err := impl.StopProvider(ctx)
			if err != nil {
				return nil, err
			}
			return EncodeStopProviderResponse(resp), nil
		})},
	}
	desc := grpc.ServiceDesc{
		ServiceName: "tfplugin6.Provider",
		HandlerType: (*Server)(nil),
		Methods:     methods,
		Metadata:    "tfplugin6.proto",
	}
	reg.RegisterService(&desc, impl)
}
