terraform {
  required_providers {
    kixel = {
      source = "kixel-ai/kixel"
    }
  }
}

# Reads the API token from KIXEL_TOKEN. Set KIXEL_ENDPOINT, or endpoint here,
# for anything other than the default /v1 endpoint.
provider "kixel" {}
