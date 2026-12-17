terraform {
  required_version = ">= 1.11.0"
  required_providers {
    coder = {
      source  = "coder/coder"
      version = "~> 2.20"
    }
    colab = {
      source  = "rodriguezst/google-colab"
      version = "0.1.0"
    }
  }
}

# Personal template. Configure user ADC on a dedicated Coder provisioner.
provider "colab" {}

data "coder_workspace" "me" {}

# Keep the form usable during template import and stop, without a Google API call.
# Customize these values using the discovery example for your account.
data "coder_parameter" "spec" {
  name         = "spec"
  display_name = "Colab hardware"
  description  = "Requires a positive Colab compute unit balance for remote access. Stopping or replacing the runtime erases local files."
  type         = "string"
  form_type    = "dropdown"
  mutable      = true
  default      = "CPU/NONE/STANDARD"

  dynamic "option" {
    for_each = {
      "CPU/NONE/STANDARD" = "CPU"
      "CPU/NONE/HIGHMEM"  = "CPU, high memory"
      "GPU/T4/STANDARD"   = "NVIDIA T4"
      "GPU/L4/STANDARD"   = "NVIDIA L4"
      "GPU/A100/STANDARD" = "NVIDIA A100"
      "GPU/H100/STANDARD" = "NVIDIA H100"
    }
    content {
      name  = option.value
      value = option.key
    }
  }
}

resource "coder_agent" "main" {
  os                 = "linux"
  arch               = "amd64"
  dir                = "/content"
  connection_timeout = 300

  metadata {
    key          = "disk"
    display_name = "Runtime disk"
    script       = "coder stat disk --path /content"
    interval     = 60
    timeout      = 5
  }

  metadata {
    key          = "gpu"
    display_name = "GPU and VRAM"
    script       = "nvidia-smi --query-gpu=name,memory.used,memory.total --format=csv,noheader 2>/dev/null || echo 'No NVIDIA GPU'"
    interval     = 30
    timeout      = 5
  }
}

resource "colab_runtime" "workspace" {
  count = data.coder_workspace.me.start_count
  spec  = data.coder_parameter.spec.value

  startup_revision = sha256(join(":", [coder_agent.main.id, filesha256("${path.module}/bootstrap.sh.tftpl")]))
  startup_script_wo = templatefile("${path.module}/bootstrap.sh.tftpl", {
    token_b64 = base64encode(coder_agent.main.token)
    init_b64  = base64encode(coder_agent.main.init_script)
  })
}

resource "coder_metadata" "runtime" {
  count       = data.coder_workspace.me.start_count
  resource_id = colab_runtime.workspace[count.index].id
  item {
    key   = "Hardware"
    value = colab_runtime.workspace[count.index].spec
  }
  item {
    key   = "Storage"
    value = "Ephemeral. Save work externally before stopping."
  }
}
