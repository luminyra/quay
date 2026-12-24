GO ?= go
# An application: what is left uncovered is mostly process-level failure
# paths. Coverage counts the control plane's integration tests, which need
# Docker or QUAY_TEST_DATABASE_URL.
COVER_MIN ?= 92
COUNT ?= 10
# examples/chain is a module of its own, which ../go.work does not list.
MODULES := . examples/chain

# Inside the Luminyra workspace, build against the local libraries in
# ../go.work; a standalone checkout uses the versions in go.mod.
WORKSPACE := $(abspath $(dir $(lastword $(MAKEFILE_LIST)))../go.work)
export GOWORK ?= $(if $(wildcard $(WORKSPACE)),$(WORKSPACE),off)

.DEFAULT_GOAL := help
.PHONY: help fmt fmt-check tidy vet fix test integration cover check vuln bench build run image web web-check

help: ## List targets
	@awk 'BEGIN { FS = ":.*## " } /^[a-z-]+:.*## / { printf "  %-12s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

define in_modules
	@set -e; for module in $(MODULES); do (cd "$$module" && if [ "$$module" != . ]; then export GOWORK=off; fi && $(1)); done
endef

fmt: ## Format Go files
	gofmt -w .

fmt-check: ## Check formatting
	@test -z "$$(gofmt -l .)"

TIDY = GOWORK=off $(GO) mod tidy -diff

tidy: ## Verify module metadata against the selected dependencies
	$(call in_modules,$(TIDY))

vet: ## Run static analysis in every module, integration tests included
	$(call in_modules,$(GO) vet ./...)
	$(call in_modules,$(GO) vet -tags=integration ./...)

fix: ## Fail if go fix would change a file in any module (the CI gate)
	@status=0; for mod in $$(find . -name go.mod -not -path './.git/*' | sort); do \
		dir=$$(dirname "$$mod"); out=$$(cd "$$dir" && if [ "$$dir" != . ]; then export GOWORK=off; fi && $(GO) fix -diff ./...); \
		if [ -n "$$out" ]; then printf '%s\n' "$$out"; status=1; fi; \
	done; exit $$status

test: ## Run the unit tests
	$(call in_modules,$(GO) test -count=1 ./...)

integration: ## Run unit and integration tests against a disposable PostgreSQL
	./scripts/integration.sh "$(GO)"

cover: ## Verify coverage of unit and integration tests with the race detector
	@set -eu; tmp=$$(mktemp -d); trap 'rm -r "$$tmp"' EXIT; \
	./scripts/integration.sh "$(GO)" -shuffle=on -coverpkg=./... -coverprofile="$$tmp/cover"; \
	$(GO) tool cover -func="$$tmp/cover" | awk -v min="$(COVER_MIN)" '/^total:/ { print; exit ($$NF+0 < min) }'

vuln: ## Scan for reachable vulnerabilities
	$(call in_modules,govulncheck ./...)


check: fmt-check tidy vet fix cover ## Run the repository checks

bench: ## Benchmark the hot paths
	$(GO) test -run='^$$' -bench=. -benchmem -count=$(COUNT) ./internal/...

build: ## Build bin/quay
	CGO_ENABLED=0 $(GO) build -trimpath -o bin/quay ./cmd/quay

run: ## Run quay with the configuration file CONFIG, examples/quay.toml by default
	$(GO) run ./cmd/quay -config $(or $(CONFIG),examples/quay.toml)

web: ## Build the control plane's web console into web/dist, a static site deployed apart from quay
	cd web && pnpm install --frozen-lockfile && pnpm build

web-check: ## Lint, type check, test and build the web console
	cd web && pnpm install --frozen-lockfile && pnpm lint && pnpm types:check && pnpm test && pnpm build

image: ## Build the quay image from the workspace root, using go.work
	docker build --build-arg GOPROXY="$$($(GO) env GOPROXY)" -f Dockerfile -t quay:dev ..
