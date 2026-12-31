resource "kixel_auth_endpoint" "example" {
  project_id = kixel_project.example.id
  url        = "https://auth.example.com/kixel"
  timeout_ms = 1000

  # Change the version to rotate this singleton in place.
  secret_rotation_version = "v1"
}

output "auth_endpoint_secret" {
  value     = kixel_auth_endpoint.example.secret
  sensitive = true
}
