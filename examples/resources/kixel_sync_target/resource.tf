resource "kixel_sync_target" "cloudflare" {
  project_id       = kixel_project.example.id
  kind             = "cloudflare"
  label            = "Cloudflare relay"
  publish_prefixes = ["live"]
  publish_url      = var.cloudflare_publish_url
}
