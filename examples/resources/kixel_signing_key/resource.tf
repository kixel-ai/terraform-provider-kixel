# A generated API-custody key keeps private material on Kixel.
resource "kixel_signing_key" "publish" {
  project_id = kixel_project.example.id
  algorithm  = "ES256"
  custody    = "api"
  scope = {
    publish   = [""]
    subscribe = [""]
  }
  label = "publishers"
}

# Generate a client-custody key and register a public JWK to sign tokens yourself.
resource "kixel_signing_key" "external" {
  project_id = kixel_project.example.id
  algorithm  = "ES256"
  custody    = "client"
}

resource "kixel_signing_key" "byo" {
  project_id = kixel_project.example.id
  public_key = file("${path.module}/public.jwk")
}
