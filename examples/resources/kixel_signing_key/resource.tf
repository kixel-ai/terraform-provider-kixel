# A generated key: private_key holds the secret returned by the API.
resource "kixel_signing_key" "publish" {
  project_id = kixel_project.example.id
  algorithm  = "HS256"
  label      = "publishers"
}

# Register an asymmetric public JWK and sign tokens yourself.
resource "kixel_signing_key" "external" {
  project_id = kixel_project.example.id
  public_key = file("${path.module}/public.jwk")
}
