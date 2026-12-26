resource "kixel_public_access" "example" {
  project_id = "p123example"
  publish    = ["live"]
  subscribe  = ["live", "demo"]
}
