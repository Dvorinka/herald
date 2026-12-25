// Package tfplugin6 is a clean-room implementation of the Terraform plugin
// protocol version 6 wire format and gRPC transport. It carries only the RPCs
// the herald provider needs and encodes protobuf messages directly with the
// protobuf wire format, avoiding any generated protobuf definitions.
package tfplugin6

// Diagnostic severities from the protocol.
const (
	SeverityInvalid = 0
	SeverityError   = 1
	SeverityWarning = 2
)

// DynamicValue carries a cty value in msgpack or JSON form.
type DynamicValue struct {
	MsgPack []byte
	JSON    []byte
}

// AttributePath is a simple top-level attribute path. Herald resources only
// use top-level attributes, so each entry is one attribute name.
type AttributePath struct {
	Steps []string
}

// Diagnostic reports an error or warning to Terraform.
type Diagnostic struct {
	Severity  int
	Summary   string
	Detail    string
	Attribute *AttributePath
}

// Schema is the wire form of a provider or resource schema.
type Schema struct {
	Version int64
	Block   Block
}

// Block describes the top-level block of a schema. Nested blocks are unused.
type Block struct {
	Version     int64
	Description string
	Attributes  []Attribute
}

// Attribute is a schema attribute with a JSON-encoded cty type in Type.
type Attribute struct {
	Name        string
	Type        []byte
	Description string
	Required    bool
	Optional    bool
	Computed    bool
	Sensitive   bool
}

// RawState is the stored state form sent to UpgradeResourceState.
type RawState struct {
	JSON    []byte
	Flatmap map[string]string
}

// Request/response types for the provider RPCs.

type GetMetadataResponse struct {
	ProviderSchemaOptional bool
	Resources              []string
}

type GetProviderSchemaResponse struct {
	Provider        Schema
	ResourceSchemas map[string]Schema
	Diagnostics     []Diagnostic
}

type GetResourceIdentitySchemasResponse struct {
	Diagnostics []Diagnostic
}

type ValidateProviderConfigRequest struct {
	Config DynamicValue
}

type ValidateProviderConfigResponse struct {
	Diagnostics []Diagnostic
}

type ValidateResourceConfigRequest struct {
	TypeName string
	Config   DynamicValue
}

type ValidateResourceConfigResponse struct {
	Diagnostics []Diagnostic
}

type ValidateDataResourceConfigRequest struct {
	TypeName string
	Config   DynamicValue
}

type ValidateDataResourceConfigResponse struct {
	Diagnostics []Diagnostic
}

type ConfigureProviderRequest struct {
	TerraformVersion string
	Config           DynamicValue
}

type ConfigureProviderResponse struct {
	Diagnostics []Diagnostic
}

type ReadResourceRequest struct {
	TypeName     string
	CurrentState DynamicValue
}

type ReadResourceResponse struct {
	NewState    *DynamicValue
	Diagnostics []Diagnostic
}

type PlanResourceChangeRequest struct {
	TypeName         string
	PriorState       DynamicValue
	ProposedNewState DynamicValue
	Config           DynamicValue
	PriorPrivate     []byte
}

type PlanResourceChangeResponse struct {
	PlannedState    *DynamicValue
	RequiresReplace []AttributePath
	Diagnostics     []Diagnostic
}

type ApplyResourceChangeRequest struct {
	TypeName       string
	PriorState     DynamicValue
	PlannedState   DynamicValue
	Config         DynamicValue
	PlannedPrivate []byte
}

type ApplyResourceChangeResponse struct {
	NewState    *DynamicValue
	Diagnostics []Diagnostic
}

type ImportResourceStateRequest struct {
	TypeName string
	ID       string
}

type ImportedResource struct {
	TypeName string
	State    DynamicValue
}

type ImportResourceStateResponse struct {
	ImportedResources []ImportedResource
	Diagnostics       []Diagnostic
}

type UpgradeResourceStateRequest struct {
	TypeName string
	Version  int64
	RawState RawState
}

type UpgradeResourceStateResponse struct {
	UpgradedState *DynamicValue
	Diagnostics   []Diagnostic
}

type ReadDataSourceRequest struct {
	TypeName string
	Config   DynamicValue
}

type ReadDataSourceResponse struct {
	State       *DynamicValue
	Diagnostics []Diagnostic
}

type GetFunctionsResponse struct {
	Diagnostics []Diagnostic
}

type StopProviderResponse struct {
	Error string
}
