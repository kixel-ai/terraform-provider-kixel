resource "kixel_org_token" "example" {
  org_id = kixel_project.example.org
  name   = "token inventory"
  read   = ["orgs/${kixel_project.example.org}/tokens"]

  lifecycle {
    create_before_destroy = true
  }
}

output "organization_api_token" {
  value     = kixel_org_token.example.token
  sensitive = true
}
