# The tools tests read the contract and client outside their module, which Go's test cache does not track.
# Build, vet, race-test, lint and validate examples on both CLIs.
check: (_offline "_check")

_check:
	go build ./...
	go vet ./...
	go test -race ./...
	go -C tools test -race -count=1 ./...
	TF_ACC_PROVIDER_HOST=registry.opentofu.org TF_ACC_PROVIDER_NAMESPACE=hashicorp TF_ACC_TERRAFORM_PATH=$(command -v tofu) go test -race ./internal/provider
	go tool -modfile=tools/go.mod golangci-lint run
	@deps=$(go list -deps .) && ! echo "$deps" | grep -E 'github.com/(getkin/kin-openapi|ogen-go/ogen|santhosh-tekuri/jsonschema)/'
	"{{ just_executable() }}" validate-examples

# Run the checks and verify that regenerated client types, docs, llms.txt and examples match the commit.
ci: (_offline "_ci")

# Offline tests need both CLIs. Clear TF_ACC left over from acceptance runs.
_offline recipe *args:
	@if command -v go >/dev/null && command -v terraform >/dev/null && command -v tofu >/dev/null; then \
	    env -u TF_ACC "{{ just_executable() }}" {{ recipe }} {{ args }}; \
	else \
	    env -u TF_ACC nix develop --command "{{ just_executable() }}" {{ recipe }} {{ args }}; \
	fi

# Enter the dev shell only when a tool this recipe needs is missing. The caller's environment is kept.
_nix tools recipe *args:
	@for tool in {{ tools }}; do \
	    command -v "$tool" >/dev/null || exec nix develop --command "{{ just_executable() }}" {{ recipe }} {{ args }}; \
	done; \
	exec "{{ just_executable() }}" {{ recipe }} {{ args }}

_ci: _committed _check _docs
	go generate ./internal/client
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go')" || { git status --short --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go'; echo "Commit the regenerated client types, docs, llms.txt and examples."; exit 1; }

# Refuse to regenerate over uncommitted work.
_committed:
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go')" || { git status --short --untracked-files=all -- docs examples llms.txt 'internal/client/*_gen.go'; echo "Commit or stash client types, docs, llms.txt or example changes before regeneration."; exit 1; }

# Minimizing each interesting input would consume most of the time budget, so cap it.
# Fuzz every target at once with one worker each. Go accepts one package and one target per run.
fuzz time="15s": (_offline "_fuzz" time)

_fuzz time:
	#!/usr/bin/env bash
	set -euo pipefail
	pids=()
	for pkg in ./internal/client ./internal/provider; do
	    targets=$(go test -list '^Fuzz' "$pkg" | grep '^Fuzz')
	    for target in $targets; do
	        go test "$pkg" -run '^$' -fuzz "^$target\$" -fuzztime "{{ time }}" -fuzzminimizetime 1x -parallel 1 2>&1 | sed "s/^/$target: /" &
	        pids+=($!)
	    done
	done
	status=0
	for pid in "${pids[@]}"; do wait "$pid" || status=1; done
	exit "$status"

# Refresh the published contract. KIXEL_OPENAPI_URL also accepts staging or a file:// export.
sync-spec: (_nix "go jq" "_sync-spec")

_sync-spec:
	#!/usr/bin/env bash
	set -euo pipefail
	tmp=$(mktemp api/openapi.json.XXXXXX)
	trap 'rm -f "$tmp"' EXIT
	curl -fsSL "${KIXEL_OPENAPI_URL:-https://doc.kixel.ai/api.json}" | jq -eS . > "$tmp"
	mv "$tmp" api/openapi.json
	go generate ./internal/client

# Regenerate docs/ and llms.txt from the schema, templates/, and examples/.
docs: (_nix "go terraform" "_docs")

_docs:
	cd tools && go generate ./...
	go run ./internal/llmsgen

# Validate the quickstart and all resource/data-source snippets against the built provider.
validate-examples: (_offline "_validate-examples")

_validate-examples:
	./tools/validate-examples.sh
	TERRAFORM_BIN=tofu ./tools/validate-examples.sh

# Acceptance tests: create and destroy real projects on KIXEL_ENDPOINT.
[positional-arguments]
acc *args:
	#!/bin/sh
	# Re-exec here rather than through _nix, which would split regex arguments.
	if [ -z "$_KIXEL_NIX_ACC" ] && { ! command -v go >/dev/null || { [ -z "$TF_ACC_TERRAFORM_PATH$TF_ACC_TERRAFORM_VERSION" ] && ! command -v terraform >/dev/null; }; }; then
	    exec env _KIXEL_NIX_ACC=1 nix develop --command "{{ just_executable() }}" acc "$@"
	fi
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
sweep: (_nix "go" "_sweep")

_sweep:
	go test -v ./internal/provider/ -sweep=all -sweep-run=kixel_project

# Install the provider into GOBIN for dev_overrides.
install: (_nix "go" "_install")

_install:
	go install .
