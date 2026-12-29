resource "kixel_org_billing_settings" "example" {
  org_id          = kixel_project.example.org
  billing_contact = "billing@example.com"
}
