# Managed archive storage, kept for 30 days.
resource "kixel_recording_rule" "live" {
  project_id     = kixel_project.example.id
  prefix         = "live"
  name           = "Live recordings"
  description    = "Record live broadcasts"
  retention_days = 30
}
