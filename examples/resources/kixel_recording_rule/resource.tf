# Managed archive storage, kept for 30 days.
resource "kixel_recording_rule" "live" {
  project_id     = kixel_project.example.id
  prefix         = "live"
  retention_days = 30
}

# HLS recordings in a first-class customer bucket.
resource "kixel_bucket" "recordings" {
  project_id        = kixel_project.example.id
  endpoint          = "https://s3.us-east-1.amazonaws.com"
  region            = "us-east-1"
  bucket            = "example-recordings"
  access_key_id     = var.recording_access_key_id
  secret_access_key = var.recording_secret_access_key
  readable          = true
}

resource "kixel_recording_rule" "hls" {
  project_id = kixel_project.example.id
  prefix     = "events"
  format     = "hls"
  bucket_id  = kixel_bucket.recordings.id
}
