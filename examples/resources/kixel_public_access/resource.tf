resource "kixel_public_access" "example" {
  project_id = kixel_project.example.id
  publish    = ["live"]
  subscribe  = ["live", "demo"]
}
