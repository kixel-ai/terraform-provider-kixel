# Build, vet, race-test, and lint.
check:
	go build ./...
	go vet ./...
	go test -race ./...
	go tool -modfile=tools/go.mod golangci-lint run

# Run what CI runs: the checks, then docs/ regenerated, which must match what is committed.
# Use the pinned dev shell when Go or Terraform is missing from PATH.
# TF_ACC is cleared so a value left exported from acceptance runs keeps them out, as on CI.
ci:
	@if command -v go >/dev/null && command -v terraform >/dev/null; then \
	    env -u TF_ACC "{{ just_executable() }}" _ci; \
	else \
	    env -u TF_ACC nix develop --command just _ci; \
	fi

_ci: check _committed docs
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples)" || { git status --short --untracked-files=all -- docs examples; echo "Commit the regenerated docs/ and examples/."; exit 1; }

# Regeneration deletes and rewrites docs/, so refuse to start over uncommitted work there.
_committed:
	@test -z "$(git status --porcelain --untracked-files=all -- docs examples)" || { git status --short --untracked-files=all -- docs examples; echo "Commit or stash these docs/ and examples/ changes first: just ci regenerates both."; exit 1; }

# Regenerate docs/ from the schema, templates/, and examples/.
docs:
	cd tools && go generate ./...

# Acceptance tests: create and destroy real projects on KIXEL_ENDPOINT.
acc *args:
	TF_ACC=1 go test -v -timeout 15m ./internal/provider/ {{ args }}

# Delete tfacc-* projects a failed acceptance run left behind.
sweep:
	go test -v ./internal/provider/ -sweep=all -sweep-run=kixel_project

# Install the provider into GOBIN for dev_overrides.
install:
	go install .
