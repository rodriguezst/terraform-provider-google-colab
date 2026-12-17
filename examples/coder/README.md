---
display_name: Google Colab
description: Start a temporary Colab runtime with a Coder agent and selectable hardware.
icon: /icon/memory.svg
tags: [remote, gpu]
---

# Google Colab workspace

This personal template starts one Linux amd64 agent in `/content`. The hardware menu defaults to CPU and includes sample GPU choices. The dashboard shows runtime disk usage, NVIDIA device and memory information when available.

## Deploy

1. Install the provider on a dedicated provisioner and [sign in with colab-auth](../../README.md#colab-only-login). Mount the generated `colab-adc.json` there as a read-only secret. Set `GOOGLE_APPLICATION_CREDENTIALS` to its absolute path on the provisioner, unset `COLAB_ACCESS_TOKEN` and leave `provider "colab" {}` empty. Keep both JSON files outside this template. Restrict provisioner access to the account owner. Anyone able to run arbitrary templates there could use the credentials to access runtimes and spend units.
2. Confirm you have a positive Colab compute unit balance. Review [Colab usage restrictions](https://research.google.com/colaboratory/faq.html) before using a remote shell or IDE. Adjust the hardware options in [main.tf](main.tf) to match the discovery output. An unavailable choice fails before allocation.
3. Allow the provisioner to reach the Google API and the returned Colab Jupyter host over HTTPS and secure WebSockets. The runtime needs outbound access to the Coder deployment's advertised HTTPS URL to download and start the agent.
4. Push this directory from the repository root with a logged-in Coder CLI.

   ```sh
   coder templates push colab --directory examples/coder
   ```

5. Create a workspace, choose the hardware and open the terminal once the agent connects. Configure Coder autostop to limit unattended use. Disable prebuilds for this template to avoid allocating compute ahead of use.

The template uses `start_count` to create the assignment on start and delete it on stop. **Save work outside the VM before stopping.** A restart creates a new VM. If Colab reclaims a VM, stop and start the workspace to reconnect.

[The bootstrap](bootstrap.sh.tftpl) starts the Coder init script in a detached process with a private log under `/tmp/coder-agent.*/agent.log`. It checks for immediate exit. Coder reports actual connection readiness separately. If the agent fails to connect, stop the workspace to release compute and check network reachability. Protect Coder state because `coder_agent` stores its token.

## Optional per-user authentication

For multiple users, configure [Coder external authentication](https://coder.com/docs/admin/external-auth) for Google with the `https://www.googleapis.com/auth/colaboratory` scope and ID `colab`. Replace the empty provider block in the template with the following snippet. Check that the provisioner receives a current user token for every build, including stop and deletion, before relying on this setup.

```hcl
data "coder_external_auth" "colab" {
  id = "colab"
}

provider "colab" {
  access_token = data.coder_external_auth.colab.access_token
}
```

An explicitly empty token fails configuration to prevent accidental use of the provisioner's account. The external auth data source may persist the access token in Terraform state. Limit access to state and avoid printing the token.

## Optional project setup

Use Coder scripts for longer tasks after the agent connects. For example, add this block to prepare a Python environment on each new VM.

```hcl
resource "coder_script" "python" {
  count              = data.coder_workspace.me.start_count
  agent_id           = coder_agent.main.id
  display_name       = "Prepare Python environment"
  run_on_start       = true
  start_blocks_login = true
  script             = <<-EOT
    set -eu
    cd /content
    python3 -m venv --system-site-packages .venv
  EOT
}
```
