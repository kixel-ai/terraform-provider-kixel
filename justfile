# Build, vet, race-test, lint and validate examples on both CLIs.
check: (_offline "_check")

_check:
	go build ./...
	go vet ./...
	go test -race ./...
	TF_ACC_PROVIDER_HOST=registry.opentofu.org TF_ACC_PROVIDER_NAMESPACE=hashicorp TF_ACC_TERRAFORM_PATH=$(command -v tofu) go test -race ./internal/provider
	go tool -modfile=tools/go.mod golangci-lint run
	@deps=$(go list -deps .) && ! echo "$deps" | grep -E 'github.com/(getkin/kin-openapi|ogen-go/ogen|santhosh-tekuri/jsonschema)/'
	just validate-examples

# Run the checks and verify that regenerated client types, docs, llms.txt and examples match the commit.
ci: (_offline "_ci")

# Offline tests need both CLIs. Clear TF_ACC left over from acceptance runs.
_offline recipe *args:
	@if command -v go >/dev/null && command -v terraform >/dev/null && command -v tofu >/dev/null; then \
	    env -u TF_ACC "{{ just_executable() }}" {{ recipe }} {{ args }}; \
	else \
	    env -u TF_ACC nix develop --command just {{ recipe }} {{ args }}; \
	fi

_ci: _committed _check docs
	go generate ./internal/client
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go')" || { git status --short --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go'; echo "Commit the regenerated client types, docs, llms.txt and examples."; exit 1; }

# Refuse to regenerate over uncommitted work.
_committed:
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go')" || { git status --short --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go'; echo "Commit or stash client types, docs, llms.txt or example changes before regeneration."; exit 1; }

# Fuzz every target at once with one worker each. Go accepts one package and one target per run.
fuzz time="15s": (_offline "_fuzz" time)

_fuzz time:
	#!/usr/bin/env bash
	set -euo pipefail
	pids=()
	for pkg in ./internal/client ./internal/provider; do
	    targets=$(go test -list '^Fuzz' "$pkg" | grep '^Fuzz')
	    for target in $targets; do
	        go test "$pkg" -run '^$' -fuzz "^$target\$" -fuzztime "{{ time }}" -parallel 1 2>&1 | sed "s/^/$target: /" &
	        pids+=($!)
	    done
	done
	status=0
	for pid in "${pids[@]}"; do wait "$pid" || status=1; done
	exit "$status"

# Refresh the published contract. KIXEL_OPENAPI_URL also accepts a file:// export.
sync-spec:
	#!/usr/bin/env bash
	set -euo pipefail
	tmp=$(mktemp api/openapi.json.XXXXXX)
	trap 'rm -f "$tmp"' EXIT
	curl -fsSL "${KIXEL_OPENAPI_URL:-https://doc.kixel.ai/api.json}" | jq -eS '.components.schemas.ApiError.properties.billingUrl //= {"type":["string","null"],"format":"uri"}' > "$tmp"
	mv "$tmp" api/openapi.json
	go generate ./internal/client

# Regenerate docs/ and llms.txt from the schema, templates/, and examples/.
docs:
	cd tools && go generate ./...
	go run ./internal/llmsgen

# Ask a model to write HCL from the generated docs alone, then apply it offline on both CLIs.
# Makes paid model calls. KIXEL_EVAL_HCL_CMD overrides the command that reads a prompt on stdin.
eval-hcl: (_offline "_eval-hcl")

[parallel]
_eval-hcl: _eval-hcl-terraform _eval-hcl-tofu

_eval-hcl-terraform:
	KIXEL_EVAL_HCL=1 go test -count=1 -v -run '^TestEvalHCL$' ./internal/provider

_eval-hcl-tofu:
	KIXEL_EVAL_HCL=1 TF_ACC_PROVIDER_HOST=registry.opentofu.org TF_ACC_TERRAFORM_PATH=$(command -v tofu) go test -count=1 -v -run '^TestEvalHCL$' ./internal/provider

# Validate the quickstart and all resource/data-source snippets against the built provider.
validate-examples:
	./tools/validate-examples.sh
	TERRAFORM_BIN=tofu ./tools/validate-examples.sh

# Acceptance tests: create and destroy real projects on KIXEL_ENDPOINT.
[positional-arguments]
acc *args:
	#!/bin/sh
	export TF_ACC=1
	set -- go test -v -timeout 15m -run '^TestAcc' ./internal/provider/ "$@"
	# Go ignores -run in -list mode. Filter successful listings only.
	for arg do
	    case "${arg%%=*}" in
	        -list|--list|-test.list|--test.list)
	            output=$("$@") || { printf '%s\n' "$output" >&2; exit 1; }
	            printf '%s\n' "$output" | sed -n '/^TestAcc/p'
	            exit ;;
	    esac
	done
	exec "$@"

# Delete tfacc-* projects a failed acceptance run left behind.
sweep:
	go test -v ./internal/provider/ -sweep=all -sweep-run=kixel_project

# Install the provider into GOBIN for dev_overrides.
install:
	go install .
