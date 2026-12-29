#!/usr/bin/env bash

set -euo pipefail

root=$(mktemp -d "${TMPDIR:-/tmp}/kixel-examples.XXXXXX")
trap 'rm -rf "$root"' EXIT

provider_dir="$root/provider"
mkdir -p "$provider_dir"

if [[ -n "${KIXEL_PROVIDER_BINARY:-}" ]]; then
	install -m 0755 "$KIXEL_PROVIDER_BINARY" "$provider_dir/terraform-provider-kixel"
else
	go build -o "$provider_dir/terraform-provider-kixel" .
fi

cat >"$root/terraformrc" <<EOF
provider_installation {
  dev_overrides {
    "kixel-ai/kixel" = "$provider_dir"
  }
  direct {}
}
EOF

validate_module() {
	local module=$1
	TF_CLI_CONFIG_FILE="$root/terraformrc" terraform -chdir="$module" init -backend=false -input=false >/dev/null
	TF_CLI_CONFIG_FILE="$root/terraformrc" terraform -chdir="$module" validate
}

quickstart="$root/quickstart"
mkdir -p "$quickstart"
cp examples/quickstart/main.tf "$quickstart/main.tf"
validate_module "$quickstart"

snippets="$root/snippets"
mkdir -p "$snippets"
cp examples/provider/provider.tf "$snippets/provider.tf"
cat >"$snippets/public.jwk" <<'EOF'
{"kty":"EC","alg":"ES256","x":"x","y":"y"}
EOF
{
	for file in examples/resources/*/*.tf examples/data-sources/*/*.tf; do
		printf '\n# %s\n' "$file"
		cat "$file"
	done
} >>"$snippets/examples.tf"
validate_module "$snippets"
