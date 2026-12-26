resource "kixel_auth_endpoint" "example" {
  project_id = "p123example"
  url        = "https://auth.example.com/kixel"
  timeout_ms = 1000
}
