resource "kixel_project_token" "example" {
  project_id = kixel_project.example.id
  name       = "automation"
  read       = ["keys"]
  write      = ["webhooks"]

  # The token secret is returned once. Replace before revoking the old token.
  lifecycle {
    create_before_destroy = true
  }
}

output "project_api_token" {
  value     = kixel_project_token.example.token
  sensitive = true
}
