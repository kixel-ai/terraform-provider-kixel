data "kixel_recordings" "example" {
  project_id = kixel_project.example.id
}

output "playlists" {
  value = [for r in data.kixel_recordings.example.recordings : r.playlist_url if r.status == "ENDED"]
}
