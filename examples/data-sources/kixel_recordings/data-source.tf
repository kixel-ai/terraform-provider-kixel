data "kixel_recordings" "example" {
  project_id = kixel_project.example.id
  # rule_id = kixel_recording_rule.live.id
}

output "recording_paths" {
  value = [for r in data.kixel_recordings.example.recordings : r.path]
}
