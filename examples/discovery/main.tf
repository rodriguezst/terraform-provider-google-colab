terraform {
  required_providers {
    colab = {
      source  = "rodriguezst/google-colab"
      version = "0.1.0"
    }
  }
}

data "colab_account" "me" {}

output "tier" {
  value = data.colab_account.me.tier
}

output "eligible_specs" {
  value = data.colab_account.me.eligible_specs
}
