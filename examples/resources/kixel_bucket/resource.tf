variable "recording_access_key_id" {
  type      = string
  sensitive = true
  ephemeral = true
}

variable "recording_secret_access_key" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "kixel_bucket" "recordings" {
  project_id          = kixel_project.example.id
  endpoint            = "https://s3.us-east-1.amazonaws.com"
  region              = "us-east-1"
  bucket              = "example-recordings"
  access_key_id       = var.recording_access_key_id
  secret_access_key   = var.recording_secret_access_key
  credentials_version = "v1" # Change this when rotating the key pair.
  prefix              = "recordings/"
  readable            = true
}
