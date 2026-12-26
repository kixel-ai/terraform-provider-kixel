resource "kixel_sync_target" "cloudflare" {
  project_id = kixel_project.example.id
  url        = var.cloudflare_relay_url
  label      = "Cloudflare relay"
  prefix     = "live"
}
