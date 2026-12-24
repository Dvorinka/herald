# Terraform provider for herald

Manages herald project configuration through the public `/v1` API:

- `herald_domain` - sending/receiving domains, provider selection, sending and receiving switches
- `herald_provider` - outbound providers with write-only credentials
- `herald_api_key` - API keys (secret shown once and kept sensitive in state; changes replace the key)
- `herald_webhook_endpoint` - signed webhook endpoints and event subscriptions
- `herald_inbound_route` - ordered inbound routing rules (`webhook`, `store`, `drop`, `forward`)
- `herald_template` - versioned templates (`html` or opt-in `mjml` format)
- `herald_suppression` - address/domain suppressions

This directory is a standalone Go module. Nothing here is imported by the
core herald binary or the root `go.mod`.

## Usage

```hcl
terraform {
  required_providers {
    herald = {
      source = "dvorinka/herald"
    }
  }
}

provider "herald" {
  endpoint = "https://herald.example.com"
  api_key  = var.herald_api_key
  # project = "default" # optional when the key infers its workspace
}

resource "herald_domain" "example" {
  name = "example.com"
}

resource "herald_template" "welcome" {
  name    = "welcome"
  subject = "Welcome, {{name}}"
  html    = "<p>Welcome, {{name}}</p>"
}

resource "herald_suppression" "blocked" {
  address = "bounced@example.com"
  reason  = "manual block"
}
```

Provider settings can also come from environment variables:

| Attribute | Environment variable | Default |
|---|---|---|
| `endpoint` | `HERALD_URL` | `http://localhost:8080` |
| `api_key` | `HERALD_API_KEY` | required |
| `project` | `HERALD_PROJECT` | key's inferred workspace |

The API key needs the scopes for the resources you manage (for example
`admin` for configuration resources, or the granular `<resource>:*` scopes).
Every resource supports `terraform import` by its herald id.

### Secrets and state

- Provider credentials (`access_key_id`, `secret_access_key`, `api_key`,
  `password`, ...) are write-only on the herald API. They are sent on create
  and update and kept as sensitive Terraform state so later reads do not
  clear them.
- `herald_api_key.key` and `herald_webhook_endpoint.secret` are returned once
  at creation and stored as sensitive state values.
- Use an encrypted remote state backend and restrict who can read state.

## Build and test

```sh
cd integrations/terraform-provider-herald
go vet ./...
go test ./...
```

Tests run the resources against an `httptest` mock herald `/v1` server,
covering create, read, update, delete, credential write-only handling and
tenant/header scoping.

## License hygiene

The core herald repository is MIT. This integration needs the HashiCorp
`terraform-plugin-framework`, which is MPL-2.0. It is deliberately isolated
in this nested Go module so the core MIT module, binary and release artifacts
do not link or vendor MPL-2.0 code. See the open license-boundary note in the
root [ROADMAP.md](../../ROADMAP.md) before publishing this provider as a
separately distributed binary.
