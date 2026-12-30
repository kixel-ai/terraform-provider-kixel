# Managed archive storage, kept for 30 days.
resource "kixel_recording_rule" "live" {
  project_id     = kixel_project.example.id
  prefix         = "live"
  retention_days = 30
}
