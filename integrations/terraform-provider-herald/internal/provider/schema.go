package provider

import (
	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

// schemaAttr describes one top-level attribute of a provider or resource.
type schemaAttr struct {
	Name        string
	Type        cty.Type
	Description string
	Required    bool
	Optional    bool
	Computed    bool
	Sensitive   bool
	// Replace marks attributes whose change forces resource replacement.
	Replace bool
	// UseState keeps a known prior-state value when the planned value is unknown.
	UseState bool
}

type blockSchema struct {
	description string
	attributes  []schemaAttr
	byName      map[string]schemaAttr
	objectType  cty.Type
}

func newBlockSchema(description string, attrs []schemaAttr) blockSchema {
	byName := make(map[string]schemaAttr, len(attrs))
	types := make(map[string]cty.Type, len(attrs))
	for _, a := range attrs {
		byName[a.Name] = a
		types[a.Name] = a.Type
	}
	return blockSchema{
		description: description,
		attributes:  attrs,
		byName:      byName,
		objectType:  cty.Object(types),
	}
}

func (s blockSchema) wireSchema() tfplugin6.Schema {
	attrs := make([]tfplugin6.Attribute, 0, len(s.attributes))
	for _, a := range s.attributes {
		typ, _ := a.Type.MarshalJSON()
		attrs = append(attrs, tfplugin6.Attribute{
			Name:        a.Name,
			Type:        typ,
			Description: a.Description,
			Required:    a.Required,
			Optional:    a.Optional,
			Computed:    a.Computed,
			Sensitive:   a.Sensitive,
		})
	}
	return tfplugin6.Schema{
		Block: tfplugin6.Block{Description: s.description, Attributes: attrs},
	}
}

var (
	typeString     = cty.String
	typeBool       = cty.Bool
	typeInt        = cty.Number
	typeStringList = cty.List(cty.String)
)

func providerSchemaDef() blockSchema {
	return newBlockSchema(
		"Manage herald workspaces: domains, providers, API keys, webhook endpoints, inbound routes, templates and suppressions.",
		[]schemaAttr{
			{Name: "endpoint", Type: typeString, Optional: true, Description: "herald API base URL (default HERALD_URL or http://localhost:8080)."},
			{Name: "api_key", Type: typeString, Optional: true, Sensitive: true, Description: "herald API key hk_... (default HERALD_API_KEY)."},
			{Name: "project", Type: typeString, Optional: true, Description: "Project slug sent as Herald-Project (default HERALD_PROJECT; omit for the key's inferred workspace)."},
		},
	)
}
