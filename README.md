# Terraform provider for Google Colab

Provision an ephemeral [Colab runtime](https://developers.google.com/colab/api/reference/rest/v1beta/runtimes) for an interactive [Coder workspace](examples/coder/README.md). This independent provider uses Google's Go clients for [Colab v1beta](https://pkg.go.dev/google.golang.org/api/colaboratory/v1beta) and [v1 operations](https://pkg.go.dev/google.golang.org/api/colaboratory/v1). It can also run a one-time Bash script via Jupyter.

## Google AI Pro and compute units

Sign in with the **Google account that holds the paid subscription**. Eligible Google AI plans deposit Colab compute units automatically in supported countries. Free trials are excluded. Verify your entitlement in Colab under Settings → Subscription and check that you have a positive compute unit balance before using remote access. See the [Colab FAQ on AI plans and restricted activities](https://research.google.com/colaboratory/faq.html).

Google pools compute units from multiple sources. The [public API](https://developers.google.com/colab/api/reference/rest) exposes the Colab tier and eligible runtime specifications. It has no balance, spending cap, or funding-source selector. A runtime can consume other units in the same balance. Eligibility does not guarantee capacity. The provider requests personal Colab assignments and creates no Vertex AI, Colab Enterprise, or Compute Engine resources.

**Stopping, replacing, deleting or losing the runtime erases its files.** Use external storage for source, datasets and checkpoints. Colab can reclaim a machine while Coder still shows the workspace as started. There is no keepalive or automatic reconnection service.

## Install Linux binaries

Download the provider and login utility from [GitHub Releases](https://github.com/rodriguezst/terraform-provider-google-colab/releases). To verify the downloads, save the release's `SHA256SUMS` alongside the archives and run `sha256sum --check --ignore-missing SHA256SUMS`. Check that every downloaded archive reports `OK`.

### Build and release

[Build Linux binaries](.github/workflows/build.yml) runs on pushes to `main`, version tags such as `v0.1.0`, and manual runs from the **Actions** tab. It runs the [pull request checks](.github/workflows/checks.yml) before building. The workflow uploads four separate artifacts to the run and records their SHA-256 checksums in the summary. It requires no Google credentials and publishes nothing to the Terraform Registry.

Only a push of a tag matching `vMAJOR.MINOR.PATCH` publishes a GitHub Release. Once both builds succeed, the workflow attaches the four original archives and `SHA256SUMS` with automatically generated release notes. To release version `0.1.0` from the current commit, for example, run `git tag v0.1.0` and `git push origin v0.1.0`. Branch pushes and manual runs only upload Actions artifacts.

### Choose the right archive

Use `amd64` for x86-64 or `arm64` for AArch64. Tag builds use the version after `v`. Branch builds use the [Makefile](Makefile) default. Use a new version tag for each deployment and update the template's version constraint to match.

**Provider.** Choose the architecture of the Coder provisioner running Terraform. As the Terraform user, copy the ZIP intact into the default filesystem mirror. This example installs version `0.1.0` on AMD64.

```sh
mirror="$HOME/.terraform.d/plugins/registry.terraform.io/rodriguezst/google-colab"
mkdir -p "$mirror"
cp terraform-provider-google-colab_0.1.0_linux_amd64.zip "$mirror/"
```

**Auth utility.** Choose the architecture of the machine where you sign in. From the repository root, extract the tarball and skip `make auth` in the login instructions. This example uses ARM64.

```sh
mkdir -p bin
tar -xzf colab-auth_0.1.0_linux_arm64.tar.gz -C bin
./bin/colab-auth --help
```

## Install from source

Use Go 1.26+, Terraform 1.11+ and Make. The examples pin `rodriguezst/google-colab` at version `0.1.0` and use the local name `colab` so Terraform resolves `colab_runtime` and `colab_account` automatically. The filesystem mirror uses the same source address as a future Registry release. No registry publication is required.

```sh
make test
make install
```

This builds the plugin under `bin/` and installs it in the current user's Terraform filesystem mirror under `~/.terraform.d/plugins`. On Linux, run this as the user that runs Terraform, including on each Coder provisioner. For a custom mirror, use `make install MIRROR=/path/to/mirror` and configure [Terraform provider installation](https://developer.hashicorp.com/terraform/cli/config/config-file#provider-installation) to include it. If replacing a local build, use a new version and update the example constraints to avoid stale lock file checksums.

## Authenticate and check access

### Colab-only login

Use `colab-auth` on a trusted machine. It requests only [the Colab scope](https://developers.google.com/colab/api/reference/rest/v1beta/runtimes/create) (`https://www.googleapis.com/auth/colaboratory`) and uses Google's [Desktop OAuth flow](https://developers.google.com/identity/protocols/oauth2/native-app) with PKCE. It works independently of gcloud and leaves existing credentials in place.

#### Set up Personal mode for one Google account

For a single-user Coder deployment, choose [Google's Personal mode](https://support.google.com/cloud/answer/15544987). Only the account that creates the app can authorize it. You can skip publishing and OAuth verification, and the seven-day refresh token limit for test users does not apply.

1. Sign in with **the Google account that owns your Colab units** and open [Personal mode setup](https://console.cloud.google.com/auth/overview/personal).
2. Select an existing Personal mode project or create a new one. [Google makes this choice permanent](https://support.google.com/cloud/answer/15549945). If your current project already uses External or Internal mode, create a separate project for Personal mode.
3. Choose **Desktop app** as the application type, accept the terms and select **Continue**.
4. In the confirmation dialog, select **Download JSON** before closing it. Save the OAuth client file outside the repository. The example below uses `$HOME/Downloads/desktop-client.json`.
5. Open the [Colab API](https://console.cloud.google.com/apis/library/colaboratory.googleapis.com), confirm the Personal mode project is selected and click **Enable** if needed. This project supplies the API quota.

**Keeping an External project.** You can also use a [Desktop app OAuth client](https://console.cloud.google.com/auth/clients) from an External project with the Colab API enabled. In **Testing**, add your account as a test user and expect [the refresh token to expire after seven days](https://developers.google.com/identity/protocols/oauth2#expiration). To remove that limit, select **Publish app** under [Audience](https://console.cloud.google.com/auth/audience) and sign in again after the status changes to **In production**.

#### Generate credentials with colab-auth

1. If your browser is on another machine, follow the [remote login instructions](#remote-login-without-a-tunnel). For a browser on the same machine, run the following commands from the repository root.

   ```sh
   make auth
   ./bin/colab-auth --client-id-file "$HOME/Downloads/desktop-client.json"
   ```

2. Open the printed URL in a trusted browser on the same machine within ten minutes. Choose the account that owns your Colab units and approve access. The browser redirects to `127.0.0.1`. Check the terminal for the final result.
3. The utility checks that both the initial and refreshed access tokens report exactly the Colab scope. It writes refreshable Application Default Credentials (ADC) to `$HOME/.config/colab/colab-adc.json` with private permissions on Unix. The OAuth client's project ID becomes the quota project. To choose another destination, supply `--output /secure/path/colab-adc.json`. Existing files are never overwritten.

#### Remote login without a tunnel

1. Run the following command on the trusted remote machine with the Desktop client JSON. Build the utility with `make auth` first if needed.

   ```sh
   ./bin/colab-auth --manual --client-id-file /secure/desktop-client.json
   ```

2. Open the printed Google sign-in link on your browser machine and approve access within ten minutes.
3. Expect a connection error when the browser redirects to `http://127.0.0.1:<port>/`. Copy the **entire URL** from the address bar, including the query string. Paste it at the waiting `colab-auth` prompt and press Enter. Terminal input is hidden. Keep the URL private and paste it only into the session you started.
4. Check the terminal for the saved ADC path. Manual mode opens no listening port. It checks the exact redirect address and OAuth state locally before exchanging the code with Google.

This workaround requires the browser to retain the redirect URL in its address bar. If it doesn't, run the default login on the browser machine and securely transfer the generated ADC to the provisioner.

**Switching projects.** Run `colab-auth` with the new project's Desktop client JSON and a fresh output path. Update the provisioner's secret and clear any `GOOGLE_CLOUD_QUOTA_PROJECT` override pointing to the old project. Run the discovery check below before starting a workspace.

### Use the generated credentials

For local Terraform under the same user, run the following commands. The generated ADC already includes the quota project. An explicit `GOOGLE_CLOUD_QUOTA_PROJECT` would override it.

```sh
unset COLAB_ACCESS_TOKEN GOOGLE_CLOUD_QUOTA_PROJECT
export GOOGLE_APPLICATION_CREDENTIALS="$HOME/.config/colab/colab-adc.json"
```

For Coder, mount only the **generated** `colab-adc.json` as a read-only secret on a dedicated, trusted provisioner. Set `GOOGLE_APPLICATION_CREDENTIALS` to its absolute path there, for example `/run/secrets/colab-adc.json`. Keep it available for refresh, stop and destroy. Keep both files out of templates, version control and Terraform state. The refresh token allows access to your Colab runtimes and compute units.

Leave `provider "colab" {}` empty. The provider checks `access_token`, then `COLAB_ACCESS_TOKEN`, then ADC. Explicit access tokens cannot refresh themselves. A service account does not inherit personal plan benefits.

Run the [discovery example](examples/discovery/main.tf) to check access without allocating a VM.

```sh
terraform -chdir=examples/discovery init
terraform -chdir=examples/discovery plan
```

Use an exact value from `eligible_specs`. The output `tier` is Google's Colab tier, which cannot verify an AI Pro grant or the remaining balance. For HTTP 403, check the API, OAuth consent, scopes and [quota project permissions](https://docs.cloud.google.com/docs/quotas/set-quota-project), including `serviceusage.services.use`.

### Alternative login using gcloud

The following methods also authorize the broad `cloud-platform` scope. Skip this section when using `colab-auth`.

1. Choose one [Google Cloud CLI login method](https://docs.cloud.google.com/sdk/gcloud/reference/auth/application-default/login). Both replace existing local Application Default Credentials (ADC). The CLI requires the broad `cloud-platform` scope for ADC. The [Colab API](https://developers.google.com/colab/api/reference/rest/v1beta/runtimes/create) also requires `colaboratory`.

   **Remote workspace with a browser on another device.** Use the [built-in CLI client](https://github.com/googlecolab/google-colab-cli#global-options) to print a sign-in URL. Open it in your browser and paste the resulting code into the waiting workspace terminal.

   ```sh
   gcloud auth application-default login \
     --no-launch-browser \
     --scopes=https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/colaboratory
   ```

   **Your own OAuth client.** If the built-in client lacks access, configure OAuth consent for your account, create a **Desktop app** client and download its JSON outside this repository. The CLI rejects `--no-launch-browser` with `--client-id-file`.

   ```sh
   gcloud auth application-default login \
     --client-id-file=/secure/desktop-client.json \
     --scopes=https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/colaboratory
   ```

   For a custom client on a remote provisioner, add `--no-browser` and follow the prompts using a trusted computer with a browser and the Google Cloud CLI installed. For either login method, Terraform can read ADC directly when it runs as the same user on the machine where you started login. Leave `COLAB_ACCESS_TOKEN` and `GOOGLE_APPLICATION_CREDENTIALS` unset for this flow.

2. Set the [quota project](https://docs.cloud.google.com/docs/quotas/set-quota-project) in the environment that runs Terraform. Replace `YOUR_PROJECT_ID` with the project where you enabled the Colab API. This also resolves the HTTP 403 error about a missing quota project when login succeeds without one.

   ```sh
   export GOOGLE_CLOUD_QUOTA_PROJECT=YOUR_PROJECT_ID
   ```

   To save this setting in local ADC instead, run `gcloud auth application-default set-quota-project YOUR_PROJECT_ID`. Your account needs `serviceusage.services.use` on that project.

### Revoke and replace credentials

- **colab-auth** — Remove the app's access in [Google Account connections](https://myaccount.google.com/connections). [Revocation can invalidate grants for other clients in the same project](https://developers.google.com/identity/protocols/oauth2/web-server#tokenrevoke) and can take time to propagate. Remove the affected files and repeat login on a trusted machine. Replace the provisioner's secret and run discovery again.
- **gcloud** — Run [`gcloud auth application-default revoke`](https://docs.cloud.google.com/sdk/gcloud/reference/auth/application-default/revoke) as the user who created the local gcloud ADC. This command targets the gcloud-generated credentials. Switching to `colab-auth` leaves the old grant active until revoked.

Deleting a file alone leaves any leaked copies usable. Review active sessions in Colab separately and terminate unexpected runtimes.

## Minimal resource

Use this in a separate Terraform directory. Change the spec to one returned for your user. Applying requests compute immediately.

```hcl
terraform {
  required_version = ">= 1.11.0"
  required_providers {
    colab = {
      source  = "rodriguezst/google-colab"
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
