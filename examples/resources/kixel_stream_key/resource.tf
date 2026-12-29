resource "kixel_stream_key" "studio" {
  project_id = kixel_project.example.id
  path       = "live/studio"
  label      = "studio encoder"

  # Every change replaces the key. Create the new key before deleting the old one.
  lifecycle {
    create_before_destroy = true
  }
}

# RTMPS stream key.
output "studio_stream_key" {
  value     = kixel_stream_key.studio.secret
  sensitive = true
}

# SRT streamid and passphrase.
output "studio_srt" {
  value = {
    streamid   = kixel_stream_key.studio.id
    passphrase = kixel_stream_key.studio.passphrase
  }
  sensitive = true
}
