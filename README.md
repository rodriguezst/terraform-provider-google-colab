# Terraform provider for Google Colab

Provision an ephemeral [Colab runtime](https://developers.google.com/colab/api/reference/rest/v1beta/runtimes) for an interactive [Coder workspace](examples/coder/README.md). This independent provider uses Google's Go clients for [Colab v1beta](https://pkg.go.dev/google.golang.org/api/colaboratory/v1beta) and [v1 operations](https://pkg.go.dev/google.golang.org/api/colaboratory/v1). It can also run a one-time Bash script via Jupyter.

## Google AI Pro and compute units

Sign in with the **Google account that holds the paid subscription**. Eligible Google AI plans deposit Colab compute units automatically in supported countries. Free trials are excluded. Verify your entitlement in Colab under Settings → Subscription and check that you have a positive compute unit balance before using remote access. See the [Colab FAQ on AI plans and restricted activities](https://research.google.com/colaboratory/faq.html).

Google pools compute units from multiple sources. The [public API](https://developers.google.com/colab/api/reference/rest) exposes the Colab tier and eligible runtime specifications. It has no balance, spending cap, or funding-source selector. A runtime can consume other units in the same balance. Eligibility does not guarantee capacity. The provider requests personal Colab assignments and creates no Vertex AI, Colab Enterprise, or Compute Engine resources.

**Stopping, replacing, deleting or losing the runtime erases its files.** Use external storage for source, datasets and checkpoints. Colab can reclaim a machine while Coder still shows the workspace as started. There is no keepalive or automatic reconnection service.

## Install from source

Use Go 1.26+, Terraform 1.11+ and Make. The examples use the local source address `rodriguezst/colab` and version `0.1.0`. No registry publication is required.

```sh
make test
make install
```

This builds the plugin under `bin/` and installs it in the current user's Terraform filesystem mirror under `~/.terraform.d/plugins`. On Linux, run this as the user that runs Terraform, including on each Coder provisioner. For a custom mirror, use `make install MIRROR=/path/to/mirror` and configure [Terraform provider installation](https://developer.hashicorp.com/terraform/cli/config/config-file#provider-installation) to include it. If replacing a local build, use a new version and update the example constraints to avoid stale lock file checksums.

## Authenticate and check access

1. Enable the [Colab API](https://console.cloud.google.com/apis/library/colaboratory.googleapis.com) in a Google Cloud project. Configure OAuth consent for your account, create a **Desktop app** OAuth client and download its JSON outside this repository. The project identifies the API client and its quota. The OAuth user owns the runtime.
2. Authorize the Colab scope with [Google Cloud CLI](https://docs.cloud.google.com/sdk/gcloud/reference/auth/application-default/login). This replaces your local Application Default Credentials (ADC). Use a dedicated configuration if you already rely on other ADC.

   ```sh
   gcloud auth application-default login \
     --client-id-file=/secure/desktop-client.json \
     --scopes=https://www.googleapis.com/auth/colaboratory
   ```

3. Run the [discovery example](examples/discovery/main.tf). This reads your account without allocating a VM.

   ```sh
   terraform -chdir=examples/discovery init
   terraform -chdir=examples/discovery plan
   ```

   Use an exact value from `eligible_specs`. The output `tier` is Google's Colab tier, which cannot verify an AI Pro grant or the remaining balance. For HTTP 403, check API access for the client project, the consent screen and the authorized scope. Resolve any project access restrictions with Google before attempting creation.

Authentication precedence is the sensitive provider argument `access_token`, then `COLAB_ACCESS_TOKEN`, then ADC. A supplied OAuth access token cannot refresh itself. Use refreshable user ADC for long-lived provisioners. Mount the resulting **authorized user ADC file** as a restricted secret and set `GOOGLE_APPLICATION_CREDENTIALS` to its path on the provisioner. Keep the same account available for refresh and destroy. A service account does not inherit personal plan benefits.

## Minimal resource

Use this in a separate Terraform directory. Change the spec to one returned for your user. Applying requests compute immediately.

```hcl
terraform {
  required_version = ">= 1.11.0"
  required_providers {
    colab = {
      source  = "rodriguezst/colab"
      version = "0.1.0"
    }
  }
}

resource "colab_runtime" "dev" {
  spec              = "GPU/T4/STANDARD"
  startup_script_wo = "set -eu\ncd /content\nmkdir -p work"
  startup_revision  = "1"
}

output "runtime_name" {
  value = colab_runtime.dev.id
}
```

Run `terraform destroy` to release compute. For interactive access, use the [complete Coder template](examples/coder/main.tf).

| Attribute | Behavior |
| --- | --- |
| `spec` | Required. Exact `VARIANT/ACCELERATOR/SHAPE` from `data.colab_account.me.eligible_specs`. The provider checks eligibility again at creation and never substitutes hardware. |
| `version` | Optional [runtime image version](https://research.google.com/colaboratory/runtime-version-faq.html). Defaults to the latest at creation. |
| `startup_script_wo` | Optional, sensitive, write-only Bash source. Runs once on creation with a five-minute deadline. Use `set -e` to report failures. Output is suppressed. |
| `startup_revision` | Optional string. Change this to replace the runtime after editing the write-only script, which Terraform cannot diff. |
| `id` | Computed Google resource name of the form `runtimes/tf-<uuid>`. |

## Lifecycle and failure recovery

Each allocation has a fresh runtime ID and a separate UUID for idempotent create retries. Creation waits up to ten minutes for the operation. Changing the hardware, image or revision replaces the VM. Refresh removes expired assignments from state. The next apply recreates a missing runtime if still requested.

When a script is supplied, the provider fetches fresh connection info, starts a Jupyter kernel over HTTPS and waits for the matching execution reply over WSS. The Google OAuth credentials stay on the provisioner. The runtime proxy token and bootstrap script are excluded from the Colab resource state. Protect all Terraform state, plans and debug logs because other resources and input variables can still contain secrets.

A failed bootstrap triggers deletion. If cleanup fails or an accepted operation cannot be polled, the provider attempts to retain its ID in Terraform state. After any interrupted apply or failed destroy, check active sessions in Colab for the reported runtime ID. A request can still finish after a client timeout. Terminate any orphan before retrying to avoid consuming additional units.
