terraform {
  required_providers {
    kixel = {
      source = "kixel-ai/kixel"
    }
  }
}

# Reads KIXEL_TOKEN and defaults to https://api.kixel.ai/v1.
# For staging, set KIXEL_ENDPOINT=https://api.kixel.wtf/v1 and use a staging token.
provider "kixel" {}
