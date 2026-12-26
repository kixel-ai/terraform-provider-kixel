resource "kixel_webhook" "recordings" {
  project_id = kixel_project.example.id
  url        = "https://hooks.example.com/kixel"
  events     = ["recording.ready", "recording.failed"]

  # Change the version to rotate in place with one hour of dual signing.
  secret_rotation_version         = "v1"
  secret_rotation_overlap_seconds = 3600
}

output "webhook_secret" {
  value     = kixel_webhook.recordings.secret
  sensitive = true
}
