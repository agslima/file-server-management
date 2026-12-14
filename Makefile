# Makefile
# Generate and optionally publish a project directory tree.

TREE_OUT      := docs/tree.md
TREE_FLAGS    := --gitignore

.PHONY: tree tree-check tree-open tree-commit tree-push tree-publish

## Generate $(TREE_OUT) with the current project directory structure.
tree:
	@echo "Generating $(TREE_OUT)..."
	@tree $(TREE_FLAGS) > $(TREE_OUT)
	@echo "Wrote $(TREE_OUT)"

## Fail if $(TREE_OUT) is out-of-date relative to the current tree output.
tree-check:
	@echo "Checking whether $(TREE_OUT) is up-to-date..."
	@tmp=$$(mktemp); \
	tree $(TREE_FLAGS) > $$tmp; \
	if cmp -s $$tmp $(TREE_OUT); then \
		echo "$(TREE_OUT) is up-to-date."; \
		rm -f $$tmp; \
	else \
		echo "$(TREE_OUT) is out-of-date. Run: make tree"; \
		rm -f $$tmp; \
		exit 1; \
	fi

## Open $(TREE_OUT) in a pager.
tree-open:
	@less -R $(TREE_OUT)

## Commit $(TREE_OUT) (if it changed). Usage: make tree-commit MSG="Update tree"
tree-commit:
	@msg="$${MSG:-Update project tree}"; \
	git add $(TREE_OUT); \
	if git diff --cached --quiet; then \
		echo "No changes to commit for $(TREE_OUT)."; \
	else \
		git commit -m "$$msg"; \
	fi

## Push current branch to origin.
tree-push:
	@git push

## One-shot: regenerate tree, commit it, and push it.
## Usage: make tree-publish MSG="Update tree"
tree-publish: tree tree-commit tree-push

.PHONY: snyk-report
snyk-report:
	./hack/snyk-report.sh $(target_branch)

# Run linter on the code
.PHONY: lint
lint: test-tools-image
	$(call run-in-test-client,make lint-local)

# Run linter on the code (local version)
.PHONY: lint-local
lint-local:
	golangci-lint --version
	cd file-engine && golangci-lint run --fix --verbose

.PHONY: lint-backend
lint-backend: test-tools-image
	$(call run-in-test-client,make lint-backend-local)

.PHONY: lint-backend-local
lint-backend-local:
	cd backend && composer lint

.PHONY: lint-ui
lint-ui: test-tools-image
	$(call run-in-test-client,make lint-ui-local)

.PHONY: lint-ui-local
lint-ui-local:
	cd ui && yarn lint

.PHONY: bootstrap
bootstrap:
	@echo "[bootstrap] generating docs artifacts"
	@./scripts/generate-doc-artifacts.sh
	@echo "[bootstrap] validating architecture boundaries"
	@./scripts/governance/architecture-conformance-check.sh
	@echo "[bootstrap] validating baseline docs drift"
	@./scripts/governance/doc-drift-check.sh
	@echo "[bootstrap] done"

.PHONY: demo
demo:
	@echo "[demo] running deterministic 5-minute narrative"
	@./scripts/e2e/demo_5_minute.sh --mode=mock
	@echo "[demo] evidence links"
	@echo "- Frontend thin-client guide: frontend/README.md"
	@echo "- Endpoint inventory: docs/generated/endpoint-inventory.md"
	@echo "- SDK examples inventory: docs/generated/sdk-examples.md"
	@echo "- Policy schema docs: docs/generated/policy-schema.md"

# Local developer experience.
#
# Pinned Go dev toolset, installed idempotently into $(GOBIN_DIR)
# (default: $(go env GOPATH)/bin), plus read-only guards for the
# file-engine (Go data-plane). Filesystem mutations are still performed
# only by the File Engine; these targets never write to storage.
GOBIN        := $(shell go env GOBIN)
GOBIN_DIR    := $(if $(GOBIN),$(GOBIN),$(shell go env GOPATH)/bin)
PKG          ?= ./internal/authz

.PHONY: dev dev-go dev-tools dev-tools-install dev-fmt dev-vet dev-mutation

## Verify the Go toolchain is available for local development.
dev-go:
	@command -v go >/dev/null 2>&1 || { echo "go is required for local dev tooling"; exit 1; }
	@go version

## Install pinned Go developer tools into $(GOBIN_DIR) (idempotent).
## Toolset: go (toolchain), gremlins v0.8.0 (mutation testing),
## golangci-lint v2.16.0 (linting).
dev-tools-install: dev-go
	@if [ ! -x "$(GOBIN_DIR)/gremlins" ]; then \
		echo "[dev-tools] installing github.com/go-gremlins/gremlins/cmd/gremlins@v0.8.0"; \
		go install github.com/go-gremlins/gremlins/cmd/gremlins@v0.8.0; \
	else \
		echo "[dev-tools] gremlins already present at $(GOBIN_DIR)/gremlins"; \
	fi
	@if [ ! -x "$(GOBIN_DIR)/golangci-lint" ]; then \
		echo "[dev-tools] installing golangci-lint v2.16.0"; \
		go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0; \
	else \
		echo "[dev-tools] golangci-lint already present at $(GOBIN_DIR)/golangci-lint"; \
	fi
	@echo "[dev-tools] dev toolset ready in $(GOBIN_DIR)"

## Alias for dev-tools-install.
dev-tools: dev-tools-install

## Format-check Go sources under file-engine (read-only; lists offenders).
dev-fmt:
	@cd file-engine && unformatted=$$(gofmt -l $$(find . -name '*.go')); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt found unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	@echo "[dev-fmt] gofmt clean"

## Vet Go sources under file-engine.
dev-vet:
	cd file-engine && go vet ./...

## Run gremlins mutation testing on a package (default: ./internal/authz).
## Usage: make dev-mutation [PKG=./internal/authz]
dev-mutation: dev-tools-install
	cd file-engine && "$(GOBIN_DIR)/gremlins" unleash "$(PKG)" --output=mutation-report.json --workers=4

## Run the file-engine local dev guardrail (baseline checks).
dev:
	./file-engine/scripts/dev.sh
