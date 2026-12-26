terraform {
  required_providers {
    kixel = {
      source = "kixel-ai/kixel"
    }
  }
}

# Reads the account token from KIXEL_TOKEN. Set KIXEL_ENDPOINT, or endpoint here,
# for anything but production.
provider "kixel" {}
