# Signed JSON deliveries: verify each with secret.
resource "kixel_webhook" "recordings" {
  project_id = kixel_project.example.id
  url        = "https://hooks.example.com/kixel"
  events     = ["recording.ready", "recording.failed"]
  prefix     = "live"
}

output "webhook_secret" {
  value     = kixel_webhook.recordings.secret
  sensitive = true
}

# A readable message in a Slack channel.
resource "kixel_webhook" "slack" {
  project_id = kixel_project.example.id
  url        = var.slack_webhook_url
  format     = "slack"
  events     = ["broadcast.started", "integration.webhook"]
}
