terraform {
  required_providers {
    kixel = {
      source  = "kixel-ai/kixel"
      version = "~> 0.1.0"
    }
  }
}

provider "kixel" {}

resource "kixel_project" "app" {}

resource "kixel_signing_key" "publish" {
  project_id = kixel_project.app.id
  algorithm  = "ES256"
  custody    = "client"
  label      = "Quickstart"
}

output "project_id" {
  value = kixel_project.app.id
}

output "key_id" {
  value = kixel_signing_key.publish.id
}

output "private_key" {
  value     = kixel_signing_key.publish.private_key
  sensitive = true
}
