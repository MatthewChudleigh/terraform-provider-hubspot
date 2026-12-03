# Terraform Provider for HubSpot

Manage the configuration of a HubSpot CRM as code, with Terraform or OpenTofu:
properties, property groups, pipelines, pipeline stages, custom object schemas
and association labels.

The provider does not manage CRM records (contacts, companies, deals, tickets),
workflows, lists, forms, users or teams.

## Resources and data sources

| Name | Kind | Manages |
|------|------|---------|
| `hubspot_property_group` | resource, data source | A property group on an object type |
| `hubspot_property` | resource | A property, with enumeration options or a calculation formula |
| `hubspot_pipeline` | resource, data source | A pipeline on deals, tickets, a standard object (`0-<n>`) or a custom object (`2-<n>`) |
| `hubspot_pipeline_stage` | resource | A stage of a pipeline |
| `hubspot_custom_object_schema` | resource | A custom object schema and its associations |
| `hubspot_association_label` | resource | An association label between two object types |

[`docs/`](docs/) has the reference for each one, and [`examples/`](examples/)
has a working configuration for each one.

## Usage

```hcl
terraform {
  required_providers {
    hubspot = {
      source  = "matthewchudleigh/hubspot"
      version = "~> 0.1"
    }
  }
}

# Reads the token from HUBSPOT_ACCESS_TOKEN.
provider "hubspot" {}

resource "hubspot_property_group" "sales_metadata" {
  object_type = "contacts"
  name        = "sales_metadata"
  label       = "Sales Metadata"
}

resource "hubspot_property" "lead_score" {
  object_type = "contacts"
  name        = "lead_score"
  label       = "Lead Score"
  type        = "number"
  field_type  = "number"
  group_name  = hubspot_property_group.sales_metadata.hubspot_name
}
```

## Authentication

Use a private app access token. Set the provider's `access_token`, or set the
`HUBSPOT_ACCESS_TOKEN` environment variable. Give the token the CRM schema
scopes of each object type that you manage. Tokens are per portal.

## Things to know about HubSpot

- **A destroy archives a property.** HubSpot has no hard delete for properties,
  and it keeps the name of an archived property. Set the provider's
  `destroy_behavior = "error"` to make the provider refuse such a destroy.
- **Name versioning.** Set `version` on a property or a property group, and
  HubSpot stores the name as `<name>_v<version>`. To change a field that HubSpot
  does not let you change, such as `type`, raise the version. Without `version`,
  HubSpot stores `name` as written.
- **Partial applies.** When a create finds that a property, a property group or
  a pipeline stage already exists, the provider takes it under management.
- **Calculated properties.** HubSpot rewrites a stored formula. The provider
  compares formulas by meaning, so the rewrite does not show as a change.

The [provider documentation](docs/index.md) has the details.

## Requirements

- Terraform 1.0 or later, or OpenTofu 1.6 or later.
- Go 1.25.8 or later, to build the provider.

## Development

```sh
go build ./...          # build
go test ./...           # unit tests, against a fake HubSpot API
go generate ./...       # regenerate docs/ (needs the terraform CLI on PATH)
```

The acceptance tests create, change and destroy real objects. Run them only
against a HubSpot developer test account:

```sh
TF_ACC=1 HUBSPOT_ACCESS_TOKEN=<test account token> go test -v -count=1 ./internal/acctest/...
```

Give the token of the test account these scopes:

| Scope | Used for |
|---|---|
| `crm.schemas.contacts.read`, `crm.schemas.contacts.write` | The property group and the properties on contacts |
| `crm.schemas.companies.read`, `crm.schemas.companies.write` | The calculated property on companies |
| `crm.schemas.deals.read`, `crm.schemas.deals.write` | The deal pipeline and its stages |
| `crm.objects.contacts.write`, `crm.objects.companies.write` | The association label from companies to contacts |

Give the read scopes as well as the write scopes. The HubSpot endpoints that
read properties and pipelines do not accept a schema write scope alone. Each
run archives the properties that it creates, and HubSpot keeps archived
properties, so use a portal that you can discard.

The `test` workflow runs the acceptance tests when you start it by hand with
`acceptance` selected. It reads the token from the `HUBSPOT_ACCESS_TOKEN`
repository secret.

To try a local build, point Terraform at it with a `dev_overrides` block in
`~/.terraformrc` (`terraform.rc` in `%APPDATA%` on Windows):

```hcl
provider_installation {
  dev_overrides {
    "matthewchudleigh/hubspot" = "/path/to/the/directory/that/holds/the/binary"
  }
  direct {}
}
```

## Releases

Push a `v<major>.<minor>.<patch>` tag. The release workflow builds the binaries
with GoReleaser, signs the checksums with the project's GPG key and publishes a
GitHub release, which the Terraform and OpenTofu registries read.
[`CHANGELOG.md`](CHANGELOG.md) lists the changes in each release.

## Design

- Built on the
  [Terraform Plugin Framework](https://github.com/hashicorp/terraform-plugin-framework).
- A small HTTP client: at most 9 requests a second, a retry after the
  `Retry-After` time on a 429, and exponential backoff on a 5xx.
- Calls the date-versioned HubSpot API `2026-03`.
- Composite IDs, such as `<object_type>/<name>`, so that an import is
  unambiguous across object types.

## License

[Mozilla Public License 2.0](LICENSE).
