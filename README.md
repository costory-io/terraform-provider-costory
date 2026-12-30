# Terraform Provider Costory

**Read-only mirror.** Pull requests are disabled. The provider is developed in
the Costory monorepo under `terraform-provider/`. Merging there does not update
this repository. Tagging `terraform-provider/vX.Y.Z` fast-forwards this `main`
branch and publishes that exact release. An app tag does not.

This repository contains the Terraform provider for Costory, built with the
[Terraform Plugin Framework](https://developer.hashicorp.com/terraform/tutorials/providers-plugin-framework?product_intent=terraform).

The provider currently supports:

- Configure provider with `token`
- Setup Costory:
  - service-account discovery (`data.costory_service_account`)
  - Billing datasources: GCP, AWS, Azure, Cursor, Anthropic, Anthropic Claude AI, Elastic Cloud, ClickHouse Cloud, Cloudflare, Scaleway, OpenAI, custom BigQuery, Confluent, Datadog, Aiven, GCP CUD export, Snowflake
  - Team lifecycle (`resource.costory_team`)
  - Team membership (`resource.costory_team_member`)
  - Dashboards (`resource.costory_dashboard`)
  - Reports (`resource.costory_report`)
  - Cost alerts (`resource.costory_cost_alert`)
  - Virtual dimensions (`resource.costory_virtual_dimension`, `resource.costory_virtual_dimensions_publish`)

## Prerequisites

Install:

- [Go](https://go.dev/doc/install) `>= 1.24`
- [Terraform CLI](https://developer.hashicorp.com/terraform/downloads)
- [golangci-lint](https://golangci-lint.run/welcome/install/) (for local linting)
- [`tfplugindocs`](https://github.com/hashicorp/terraform-plugin-docs) v0.24.0 (pinned in `go.mod`; run via `go tool tfplugindocs`)

---

## Local setup

```bash
git clone https://github.com/costory-io/terraform-provider-costory.git
cd terraform-provider-costory
go mod download
```

This checkout is the public mirror. Pull requests are disabled. Change the
provider in the monorepo copy at `terraform-provider/`.

Build provider binary:

```bash
go build -o bin/terraform-provider-costory
```

---

## Run checks locally

The tree that can be published:

```bash
bash scripts/check-public-tree.sh
```

Formatting:

```bash
gofmt -w .
```

Lint:

```bash
golangci-lint run
```

Type/quality checks and compilation:

```bash
go vet ./...
go test ./...
go build ./...
```

Generate Terraform provider docs (requires `terraform` on `PATH`; the script does not rely on automatic downloads):

```bash
scripts/generate-docs.sh
# or
go generate ./...
```

Edit examples under `examples/resources/` only — do not hand-edit the Terraform blocks in `docs/`; they are rendered by `go tool tfplugindocs` from those examples.

The CI pipeline validates that docs are generated and committed. Any schema change
under `internal/provider/` should be followed by regenerating docs and committing
the updated `docs/` files.

---

## Create a release

Releases are published from the Costory monorepo. An app tag `vX.Y.Z` does not
publish this provider. Tag `terraform-provider/vX.Y.Z` to publish that exact
version. GoReleaser (`.github/workflows/release.yml`) builds, signs, and
publishes the GitHub release that the Terraform Registry ingests.

```bash
git tag terraform-provider/v1.2.3
git push origin terraform-provider/v1.2.3
```

`scripts/release.sh v1.2.3` creates that signed tag. It refuses to run in this
mirror.

---

## Example usage

This minimal example is self-contained:

```hcl
terraform {
  required_providers {
    costory = {
      source  = "costory-io/costory"
      version = ">= 0.1.0"
    }
  }
}

provider "costory" {
  token = var.costory_token
}

data "costory_service_account" "current" {}

resource "costory_billing_datasource_gcp" "main" {
  name                = "GCP Billing Export"
  bq_uri              = "my-project.billing_export.gcp_billing_export_v1_0123"
  is_detailed_billing = true
}

resource "costory_billing_datasource_aws" "main" {
  name        = "AWS CUR"
  bucket_name = "my-cur-bucket"
  role_arn    = resource.aws_iam_role.costory_billing_read.arn
  prefix      = "cur/"
}

output "service_account" {
  value = data.costory_service_account.current.service_account
}

output "sub_ids" {
  value = data.costory_service_account.current.sub_ids
}
```

---
