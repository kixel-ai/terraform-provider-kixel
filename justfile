# Bound Go parallelism on shared hosts unless the caller sets it.
export GOMAXPROCS := env("GOMAXPROCS", "4")

# Build, race-test, and lint (including govet).
check: (_offline "_check")

_check:
	go build ./...
	go test -race ./...
	go tool -modfile=tools/go.mod golangci-lint run

# Run the checks and verify that regenerated docs/ and examples/ match the commit.
ci: (_offline "_ci")

# Offline tests need Terraform too. Clear TF_ACC left over from acceptance runs.
_offline recipe:
	@if command -v go >/dev/null && command -v terraform >/dev/null; then \
	    env -u TF_ACC "{{ just_executable() }}" {{ recipe }}; \
	else \
	    env -u TF_ACC nix develop --command just {{ recipe }}; \
	fi

_ci: _check _committed docs validate-examples
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples)" || { git status --short --untracked-files=all -- docs examples; echo "Commit the regenerated docs/ and examples/."; exit 1; }

# Regeneration deletes and rewrites docs/, so refuse to start over uncommitted work there.
_committed:
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples)" || { git status --short --untracked-files=all -- docs examples; echo "Commit or stash these docs/ and examples/ changes first: just ci regenerates both."; exit 1; }

# Regenerate docs/ from the schema, templates/, and examples/.
docs:
	cd tools && go generate ./...

# Validate the quickstart and all resource/data-source snippets against the built provider.
validate-examples:
	./tools/validate-examples.sh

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
