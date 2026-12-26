resource "kixel_webhook" "recordings" {
  project_id = kixel_project.example.id
  url        = "https://hooks.example.com/kixel"
  events     = ["recording.ready", "recording.failed"]
}

output "webhook_secret" {
  value     = kixel_webhook.recordings.secret
  sensitive = true
}
