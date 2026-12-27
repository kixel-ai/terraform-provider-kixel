resource "kixel_auth_endpoint" "example" {
  project_id = "p123example"
  url        = "https://auth.example.com/kixel"
  timeout_ms = 1000

  # Change the version to rotate this singleton in place. Never use create_before_destroy.
  secret_rotation_version = "v1"
}

output "auth_endpoint_secret" {
  value     = kixel_auth_endpoint.example.secret
  sensitive = true
}
