# Keep captions disabled until the project is ready for billable work.
resource "kixel_transform" "captions" {
  project_id = kixel_project.example.id
  prefix     = "live"
  name       = "Live captions"
  enabled    = false

  transcribe = {
    language = "en-US"
    diarize  = true
    keyterms = ["Kixel", "MoQ"]
  }
}
