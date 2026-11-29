# Developer tasks. Run `make` or `make help` for the list.
# Works with GNU make 3.81 (macOS) and later; recipes use POSIX sh.

GO         ?= go
GOFMT      ?= gofmt
GORELEASER ?= goreleaser

# Linter versions come from the security job in ci.yml, so local runs and CI
# always use the same pinned versions.
CI_YML              := .github/workflows/ci.yml
ci_version           = $(shell sed -n 's/^ *$(1): *\([^ ]*\).*/\1/p' $(CI_YML) | head -n 1)
STATICCHECK_VERSION := $(call ci_version,STATICCHECK_VERSION)
GOSEC_VERSION       := $(call ci_version,GOSEC_VERSION)
GOVULNCHECK_VERSION := $(call ci_version,GOVULNCHECK_VERSION)

.DEFAULT_GOAL := help

.PHONY: help fmt fmt-check tidy-check vet test race lint live web devserver e2e snapshot hooks check

help: ## Show this help
	@echo "Usage: make <target>"
	@echo
	@grep -E '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN { FS = ":.*## " } { printf "  %-11s %s\n", $$1, $$2 }'

fmt: ## Format all Go files in place
	$(GOFMT) -w .

fmt-check: ## Fail if any Go file is not gofmt-formatted
	@out="$$($(GOFMT) -l .)"; \
	if [ -n "$$out" ]; then \
		echo "Not gofmt-formatted (run 'make fmt'):"; echo "$$out"; exit 1; \
	fi

tidy-check: ## Fail if go.mod/go.sum are not tidy
	@$(GO) mod tidy -diff || { echo "go.mod/go.sum are not tidy: run 'go mod tidy'."; exit 1; }

vet: ## Run go vet (also the devserver and e2e build tags)
	$(GO) vet ./...
	$(GO) vet -tags devserver,e2e ./...

test: ## Run the unit tests
	$(GO) test ./...

race: ## Run the unit tests with the race detector
	$(GO) test -race ./...

lint: vet ## go vet + staticcheck, gosec and govulncheck (versions pinned in ci.yml)
	@if [ -z "$(STATICCHECK_VERSION)" ] || [ -z "$(GOSEC_VERSION)" ] || [ -z "$(GOVULNCHECK_VERSION)" ]; then \
		echo "Could not read the linter versions from $(CI_YML)."; exit 1; \
	fi
	$(GO) run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...
	$(GO) run github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION) -quiet -severity medium ./...
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

live: ## Run the live tests (real GitHub and agent CLIs; needs logins)
	$(GO) test -tags live -count=1 ./...

web: ## Rebuild the web UI into web/dist (esbuild via Go; no Node.js needed)
	$(GO) generate ./web/...

devserver: web ## Serve the web UI with a fake API on 127.0.0.1:8484
	$(GO) run -tags devserver ./web/devserver/cmd -dist web/dist

e2e: web ## Browser end-to-end tests (needs Chrome; set LGTME_CHROME if it isn't on PATH)
	$(GO) test -tags e2e -count=1 ./web/e2e/

snapshot: ## Local GoReleaser build into dist/, signed with a throwaway key
	@command -v $(GORELEASER) >/dev/null 2>&1 || { \
		echo "goreleaser not found: https://goreleaser.com/install/ (or: go install github.com/goreleaser/goreleaser/v2@latest)"; exit 1; }
	@tmp="$$(mktemp -d "$${TMPDIR:-/tmp}/lgtme-snapshot.XXXXXX")"; \
	trap 'rm -rf "$$tmp"' EXIT; trap 'exit 130' INT TERM; \
	$(GO) run ./tools/keygen "$$tmp/key" >/dev/null || exit 1; \
	skip=""; \
	if ! command -v syft >/dev/null 2>&1; then \
		echo "syft not found: building without SBOMs."; skip="--skip=sbom"; \
	fi; \
	LGTME_SIGNING_KEY="$$(cat "$$tmp/key")" $(GORELEASER) release --snapshot --clean $$skip

hooks: ## Use the git hooks in scripts/hooks (gofmt, gitleaks, commit messages)
	git config core.hooksPath scripts/hooks
	@echo "Git hooks installed from scripts/hooks."

check: fmt-check tidy-check vet test ## Everything CI's quick checks do: fmt, tidy, vet, test
