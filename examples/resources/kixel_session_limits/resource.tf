resource "kixel_session_limits" "example" {
  project_id = kixel_project.example.id
  token      = 10
  remote     = 100
}
