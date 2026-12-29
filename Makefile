# ==============================================================================
# Main Makefile for file-server-management
# Coordinates Go (file-engine/), PHP/Laravel (backend/), Python (scripts/),
# Shell scripts, and repository governance workflows.
# ==============================================================================

SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

# ------------------------------------------------------------------------------
# Tooling & Paths
# ------------------------------------------------------------------------------
GO                := go
GOPATH            ?= $(shell $(GO) env GOPATH)
GOBIN             := $(shell $(GO) env GOBIN)
GOBIN_DIR         := $(if $(GOBIN),$(GOBIN),$(GOPATH)/bin)

GO_DIR            := file-engine
PHP_DIR           := backend
PY_DIR            := scripts
SHELL_DIRS        := scripts file-engine/scripts hack

# Pinned Go tool versions (override via env or .versions.yaml if desired)
GOLANGCI_LINT_VERSION ?= v2.16.0 # := $(shell grep -E '^  golangci-lint:' .versions.yaml | awk '{print $$2}')
GREMLINS_VERSION      ?= v0.8.0  # := $(shell $(YQ) '.go_tools.gremlins' .versions.yaml | tr -d '"')
GOTESTSUM_VERSION     ?= v1.12.0
DEADCODE_VERSION      ?= latest
GOVULNCHECK_VERSION   ?= latest

# Pinned Shell tool versions (override via env)
SHELLCHECK_VERSION      ?= v0.10.0
SHFMT_VERSION           ?= v3.9.0
ACTIONLINT_VERSION      ?= v1.7.12

GOLANGCI_LINT     := $(GOBIN_DIR)/golangci-lint
GREMLINS          := $(GOBIN_DIR)/gremlins
GOTESTSUM         := $(GOBIN_DIR)/gotestsum
DEADCODE          := $(GOBIN_DIR)/deadcode
GOVULNCHECK       := $(GOBIN_DIR)/govulncheck
SHELLCHECK        := $(GOBIN_DIR)/shellcheck
SHFMT             := $(GOBIN_DIR)/shfmt
ACTIONLINT        := $(GOBIN_DIR)/actionlint

# Python & Shell tools
PYTHON            ?= python3
BLACK             ?= black
RUFF              ?= ruff
MYPY              ?= mypy
PYTEST            ?= pytest
PIP_AUDIT         ?= pip-audit

# PHP tools
COMPOSER          ?= composer
PHP               ?= $(shell for bin in php php8.4 php8.5 php8.6; do \
                         if $$bin -r 'exit(PHP_VERSION_ID < 80401 ? 1 : 0);' 2>/dev/null; then echo $$bin; exit; fi; \
                     done; echo php)
PHP_COMPOSER      = $(PHP) "$$(command -v $(COMPOSER))"
PHPSTAN           ?= ./vendor/bin/phpstan
PINT              ?= ./vendor/bin/pint

# Module & test parameters
PKG               ?= ./internal/authz
TREE_OUT          := docs/tree.md
TREE_FLAGS        := --gitignore

# ------------------------------------------------------------------------------
# Self-Documenting Help
# ------------------------------------------------------------------------------
.PHONY: help all
all: lint-test-all ## Run all linters and tests across Go, PHP, Python, and Shell

help: ## Display available Makefile targets
	@echo "Usage: make <target> [VAR=value]"
	@echo ""
	@awk 'BEGIN {FS = ":.*##"; printf "Targets:\n"} \
		/^[a-zA-Z0-9_.-]+:.*?##/ { printf "  \033[36m%-26s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

# ------------------------------------------------------------------------------
# Top-Level Orchestration
# ------------------------------------------------------------------------------
.PHONY: lint-all test-all lint-test-all fmt-all fmt-check-all
lint-all: go-lint php-lint python-lint shell-lint ## Run linters across all languages

test-all: go-test php-test python-test ## Run unit tests across all languages

lint-test-all: go-lint-test php-lint-test python-lint-test shell-lint ## Lint and test all components

fmt-all: go-fmt php-fmt python-fmt shell-fmt ## Format code across Go, PHP, Python, and Shell

fmt-check-all: go-fmt-check php-fmt-check python-fmt-check shell-fmt-check ## Check formatting without modifying files

# ------------------------------------------------------------------------------
# Tool Installation & Environment Verification
# ------------------------------------------------------------------------------
.PHONY: dev-go install-go-tools install-shell-tools install-golangci-lint install-gremlins install-gotestsum install-deadcode install-govulncheck install-shellcheck install-shfmt dev-tools dev-tools-install show-versions install-actionlint

install-actionlint: dev-go ## Install pinned actionlint into $(GOBIN_DIR)
	@if [ ! -x "$(ACTIONLINT)" ]; then \
		echo "[tools] installing actionlint@$(ACTIONLINT_VERSION)"; \
		$(GO) install github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION); \
	else \
		echo "[tools] actionlint already present at $(ACTIONLINT)"; \
	fi

dev-go: ## Verify Go toolchain is installed
	@command -v $(GO) >/dev/null 2>&1 || { echo "go is required"; exit 1; }
	@$(GO) version

install-golangci-lint: dev-go ## Install pinned golangci-lint into $(GOBIN_DIR)
	@if [ ! -x "$(GOLANGCI_LINT)" ]; then \
		echo "[tools] installing golangci-lint@$(GOLANGCI_LINT_VERSION)"; \
		$(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION); \
	else \
		echo "[tools] golangci-lint already present at $(GOLANGCI_LINT)"; \
	fi

install-gremlins: dev-go ## Install pinned gremlins mutation tester into $(GOBIN_DIR)
	@if [ ! -x "$(GREMLINS)" ]; then \
		echo "[tools] installing gremlins@$(GREMLINS_VERSION)"; \
		$(GO) install github.com/go-gremlins/gremlins/cmd/gremlins@$(GREMLINS_VERSION); \
	else \
		echo "[tools] gremlins already present at $(GREMLINS)"; \
	fi

install-gotestsum: dev-go ## Install gotestsum test runner into $(GOBIN_DIR)
	@if [ ! -x "$(GOTESTSUM)" ]; then \
		echo "[tools] installing gotestsum@$(GOTESTSUM_VERSION)"; \
		$(GO) install gotest.tools/gotestsum@$(GOTESTSUM_VERSION); \
	else \
		echo "[tools] gotestsum already present at $(GOTESTSUM)"; \
	fi

install-deadcode: dev-go ## Install Go deadcode analyzer into $(GOBIN_DIR)
	@if [ ! -x "$(DEADCODE)" ]; then \
		echo "[tools] installing deadcode@$(DEADCODE_VERSION)"; \
		$(GO) install golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION); \
	else \
		echo "[tools] deadcode already present at $(DEADCODE)"; \
	fi

install-govulncheck: dev-go ## Install govulncheck vulnerability scanner into $(GOBIN_DIR)
	@if [ ! -x "$(GOVULNCHECK)" ]; then \
		echo "[tools] installing govulncheck@$(GOVULNCHECK_VERSION)"; \
		$(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION); \
	else \
		echo "[tools] govulncheck already present at $(GOVULNCHECK)"; \
	fi

install-go-tools: install-golangci-lint install-gremlins install-gotestsum install-deadcode install-govulncheck ## Install all pinned Go developer tools
	@echo "[tools] Go toolset ready in $(GOBIN_DIR)"

install-shellcheck: ## Install pinned ShellCheck into $(GOBIN_DIR)
	@if [ ! -x "$(SHELLCHECK)" ]; then \
		echo "[tools] installing shellcheck@$(SHELLCHECK_VERSION)"; \
		set -eo pipefail; \
		_arch=$$(case "$$(uname -s)-$$(uname -m)" in \
			Linux-x86_64) echo linux.x86_64 ;; \
			Linux-aarch64) echo linux.aarch64 ;; \
			Linux-armv*) echo linux.armv6hf ;; \
			Darwin-x86_64) echo darwin.x86_64 ;; \
			Darwin-arm64) echo darwin.aarch64 ;; \
			*) echo "" ;; \
		esac); \
		if [ -z "$$_arch" ]; then echo "unsupported platform: $$(uname -s)-$$(uname -m)"; exit 1; fi; \
		mkdir -p "$(GOBIN_DIR)"; \
		tmp=$$(mktemp -d); \
		curl -fsSL "https://github.com/koalaman/shellcheck/releases/download/$(SHELLCHECK_VERSION)/shellcheck-$(SHELLCHECK_VERSION).$$_arch.tar.xz" | tar -xJ -C "$$tmp"; \
		install -m 0755 "$$tmp/shellcheck-$(SHELLCHECK_VERSION)/shellcheck" "$(SHELLCHECK)"; \
		rm -rf "$$tmp"; \
	else \
		echo "[tools] shellcheck already present at $(SHELLCHECK)"; \
	fi

install-shfmt: dev-go ## Install pinned shfmt into $(GOBIN_DIR)
	@if [ ! -x "$(SHFMT)" ]; then \
		echo "[tools] installing shfmt@$(SHFMT_VERSION)"; \
		$(GO) install mvdan.cc/sh/v3/cmd/shfmt@$(SHFMT_VERSION); \
	else \
		echo "[tools] shfmt already present at $(SHFMT)"; \
	fi

install-shell-tools: install-shellcheck install-shfmt ## Install pinned ShellCheck and shfmt into $(GOBIN_DIR)
	@echo "[tools] Shell toolset ready in $(GOBIN_DIR)"

install-php-pint: php-deps ## Install Laravel Pint from the backend lockfile

# Backward-compatible aliases from your original Makefile
dev-tools-install: install-golangci-lint install-gremlins
dev-tools: dev-tools-install

show-versions: ## Display installed versions of all Go, PHP, Python, and Shell tools
	@echo "=== Toolchain Versions ==="
	@echo "Go:            $$($(GO) version 2>/dev/null || echo 'not found')"
	@echo "golangci-lint: $$($(GOLANGCI_LINT) version --short 2>/dev/null || echo 'not installed')"
	@echo "gremlins:      $$($(GREMLINS) --version 2>/dev/null || echo 'not installed')"
	@echo "PHP:           $$($(PHP) -v 2>/dev/null | head -n1 || echo 'not found')"
	@echo "Composer:      $$($(COMPOSER) --version 2>/dev/null || echo 'not found')"
	@echo "Python:        $$($(PYTHON) --version 2>/dev/null || echo 'not found')"
	@echo "Ruff:          $$($(RUFF) --version 2>/dev/null || echo 'not found')"
	@echo "Black:         $$($(BLACK) --version 2>/dev/null | head -n1 || echo 'not found')"
	@echo "Mypy:          $$($(MYPY) --version 2>/dev/null || echo 'not found')"
	@echo "Pytest:        $$($(PYTEST) --version 2>/dev/null || echo 'not found')"
	@echo "ShellCheck:    $$($(SHELLCHECK) --version 2>/dev/null | grep '^version:' || echo 'not found')"
	@echo "shfmt:         $$($(SHFMT) --version 2>/dev/null || echo 'not found')"

# ------------------------------------------------------------------------------
# Go Targets (file-engine/)
# ------------------------------------------------------------------------------
.PHONY: go-fmt go-fmt-check go-vet go-lint go-lint-fix go-test go-test-race go-mutation go-deadcode go-vulncheck go-mod-tidy go-mod-tidy-check go-build go-clean go-lint-test

go-fmt: ## Format Go files in $(GO_DIR)
	@cd $(GO_DIR) && gofmt -w .

go-fmt-check: ## Check Go formatting in $(GO_DIR) (read-only)
	@set -euo pipefail; \
	cd "$(GO_DIR)"; \
	unformatted=$$(find . -name '*.go' -exec gofmt -l {} +); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt found unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi; \
	echo "[go-fmt-check] gofmt clean"

go-vet: ## Run go vet in $(GO_DIR)
	@cd $(GO_DIR) && $(GO) vet ./...

# Bound Go compiler and analyzer memory on small development machines.
# Environment or command-line values can override this default.
go-lint go-lint-fix: export GOMEMLIMIT ?= 900MiB

go-lint: install-golangci-lint ## Run golangci-lint in $(GO_DIR)
	@$(GOLANGCI_LINT) --version
	@cd $(GO_DIR) && $(GOLANGCI_LINT) run --verbose

go-lint-fix: install-golangci-lint ## Run golangci-lint with auto-fix in $(GO_DIR)
	@cd $(GO_DIR) && $(GOLANGCI_LINT) run --fix --verbose

go-test: ## Run Go unit tests in $(GO_DIR)
	@cd $(GO_DIR) && if [ -x "$(GOTESTSUM)" ]; then \
		$(GOTESTSUM) --format testname -- ./...; \
	else \
		$(GO) test ./...; \
	fi

# Limit peak compiler memory for go-redis on small development machines.
go-test-race: export GOMEMLIMIT ?= 900MiB
go-test-race: ## Run Go unit tests with race detector and coverage in $(GO_DIR)
	@cd $(GO_DIR) && $(GO) test -race -coverprofile=coverage.out ./...

go-mutation: install-gremlins ## Run gremlins mutation testing (Usage: make go-mutation PKG=./internal/authz)
	@cd $(GO_DIR) && "$(GREMLINS)" unleash "$(PKG)" --output=mutation-report.json --workers=4

go-deadcode: install-deadcode ## Check for unreachable functions in $(GO_DIR)
	@cd $(GO_DIR) && "$(DEADCODE)" -test ./...

go-vulncheck: install-govulncheck ## Scan $(GO_DIR) dependencies for reachable CVEs
	@cd $(GO_DIR) && "$(GOVULNCHECK)" ./...

go-mod-tidy: ## Tidy go.mod and go.sum in $(GO_DIR)
	@cd $(GO_DIR) && $(GO) mod tidy

go-mod-tidy-check: go-mod-tidy ## Verify go.mod and go.sum are up to date
	@git diff --exit-code $(GO_DIR)/go.mod $(GO_DIR)/go.sum

go-build: ## Build Go binaries in $(GO_DIR)
	@cd $(GO_DIR) && $(GO) build -v ./...

go-clean: ## Clean Go test caches and build artifacts
	@cd $(GO_DIR) && $(GO) clean -testcache && rm -f coverage.out mutation-report.json

go-lint-test: go-fmt-check go-vet go-lint go-test-race ## Run all Go checks and race-enabled tests

# Backward-compatible Go aliases
dev-fmt: go-fmt-check
dev-vet: go-vet
dev-mutation: go-mutation
dev:
	./file-engine/scripts/dev.sh

# ------------------------------------------------------------------------------
# PHP / Laravel Targets (backend/)
# ------------------------------------------------------------------------------
.PHONY: php-deps install-php-pint php-fmt php-fmt-check php-lint php-test php-audit php-lint-test

php-deps: ## Install locked backend dependencies including development tools
	@cd $(PHP_DIR) && $(PHP_COMPOSER) install --no-interaction --prefer-dist

php-fmt: php-deps ## Format PHP files with Laravel Pint in $(PHP_DIR)
	@cd $(PHP_DIR) && $(PHP) "$(PINT)"

php-fmt-check: php-deps ## Check PHP formatting with Laravel Pint (read-only)
	@cd $(PHP_DIR) && $(PHP) "$(PINT)" --test

php-lint: php-deps ## Run PHPStan static analysis in $(PHP_DIR)
	@cd $(PHP_DIR) && $(PHP) "$(PHPSTAN)" analyse --no-progress --memory-limit=512M

php-test: php-deps ## Run the backend PHPUnit suite
	@cd $(PHP_DIR) && $(PHP_COMPOSER) test

php-audit: php-deps ## Check Composer dependencies for known security advisories
	@cd $(PHP_DIR) && $(PHP_COMPOSER) audit

php-lint-test: php-fmt-check php-lint php-test php-audit ## Run all PHP formatting, PHPStan, tests, and audit

# ------------------------------------------------------------------------------
# Python Targets (scripts/)
# ------------------------------------------------------------------------------
.PHONY: python-fmt python-fmt-check python-lint python-lint-fix python-typecheck python-test python-audit python-lint-test

python-fmt: ## Format Python scripts with Ruff and Black
	@$(RUFF) format $(PY_DIR)
	@$(BLACK) $(PY_DIR)

python-fmt-check: ## Check Python formatting with Black (read-only)
	@$(BLACK) --check --diff $(PY_DIR)

python-typecheck: ## Static type-check Python scripts with Mypy
	@$(MYPY) $(PY_DIR)

python-lint: python-typecheck ## Lint Python scripts with Ruff | mypy scripts/ | ruff check --select E,F,W,I,UP,B,S,C90,SIM,RUF scripts/governance/verification_plan.py
	@$(RUFF) check --select E,F,W,I,UP,B,S,C90,SIM,RUF $(PY_DIR)

python-lint-fix: ## Auto-fix Python linting issues with Ruff | ruff check --select PT009,PT027 --unsafe-fixes --fix scripts/governance/
	@$(RUFF) check --fix $(PY_DIR)

python-test: ## Run Python unit tests with Pytest
	@$(PYTEST) $(PY_DIR)

python-audit: ## Audit Python environment/dependencies with pip-audit (if installed)
	@if command -v $(PIP_AUDIT) >/dev/null 2>&1; then \
		$(PIP_AUDIT); \
	else \
		echo "[python-audit] pip-audit not installed, skipping"; \
	fi

python-lint-test: python-fmt-check python-lint python-typecheck python-test ## Run all Python formatting, Ruff, Mypy, and Pytest checks

# ------------------------------------------------------------------------------
# Shell & Workflow Targets (scripts/, file-engine/scripts/, hack/, .github/)
# ------------------------------------------------------------------------------
.PHONY: shell-fmt shell-fmt-check shell-lint workflow-lint actionlint

shell-fmt: install-shfmt ## Format shell scripts with shfmt (2-space indent, switch case indent)
	@find $(SHELL_DIRS) -type f -name '*.sh' 2>/dev/null | xargs -r $(SHFMT) -w -i 2 -ci

shell-fmt-check: install-shfmt ## Check shell script formatting with shfmt (read-only)
	@find $(SHELL_DIRS) -type f -name '*.sh' 2>/dev/null | xargs -r $(SHFMT) -d -i 2 -ci

shell-lint: shell-fmt-check install-shellcheck install-shfmt ## Lint all shell scripts with ShellCheck and shfmt
	@find $(SHELL_DIRS) -type f -name '*.sh' 2>/dev/null | xargs -r $(SHELLCHECK) --severity=style

workflow-lint: ## Lint GitHub Actions workflows and inline shell blocks with actionlint
	@if command -v $(ACTIONLINT) >/dev/null 2>&1; then \
		$(ACTIONLINT) -verbose ; \
	else \
		echo "[workflow-lint] actionlint not installed, skipping"; \
	fi

actionlint: ## Lint GitHub Actions workflows and inline shell blocks with >
	@if command -v $(ACTIONLINT) >/dev/null 2>&1; then \
                $(ACTIONLINT) -verbose ; \
        else \
                echo "[workflow-lint] actionlint not installed, skipping"; \
        fi

# ------------------------------------------------------------------------------
# Container / Legacy Targets (Preserved from your original Makefile)
# ------------------------------------------------------------------------------
.PHONY: lint lint-local lint-backend lint-backend-local lint-ui lint-ui-local snyk-report

lint: test-tools-image
	$(call run-in-test-client,make lint-local)

lint-local: go-lint-fix

lint-backend: test-tools-image
	$(call run-in-test-client,make lint-backend-local)

lint-backend-local: php-lint

lint-ui: test-tools-image
	$(call run-in-test-client,make lint-ui-local)

lint-ui-local:
	cd ui && yarn lint

snyk-report: ## Generate Snyk security report (Usage: make snyk-report target_branch=main)
	./hack/snyk-report.sh $(target_branch)

# ------------------------------------------------------------------------------
# Governance, Docs & Demo Targets
# ------------------------------------------------------------------------------
.PHONY: bootstrap demo tree tree-check tree-open tree-commit tree-push tree-publish

bootstrap: ## Generate doc artifacts and validate architecture & drift gates
	@echo "[bootstrap] generating docs artifacts"
	@./scripts/generate-doc-artifacts.sh
	@echo "[bootstrap] validating architecture boundaries"
	@./scripts/governance/architecture-conformance-check.sh
	@echo "[bootstrap] validating baseline docs drift"
	@./scripts/governance/doc-drift-check.sh
	@echo "[bootstrap] done"

demo: ## Run deterministic 5-minute narrative demo
	@echo "[demo] running deterministic 5-minute narrative"
	@./scripts/e2e/demo_5_minute.sh --mode=mock
	@echo "[demo] evidence links"
	@echo "- Frontend thin-client guide: frontend/README.md"
	@echo "- Endpoint inventory: docs/generated/endpoint-inventory.md"
	@echo "- SDK examples inventory: docs/generated/sdk-examples.md"
	@echo "- Policy schema docs: docs/generated/policy-schema.md"

tree: ## Generate $(TREE_OUT) with current project directory structure
	@echo "Generating $(TREE_OUT)..."
	@tree $(TREE_FLAGS) > $(TREE_OUT)
	@echo "Wrote $(TREE_OUT)"

tree-check: ## Fail if $(TREE_OUT) is out-of-date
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

tree-open: ## Open $(TREE_OUT) in a pager
	@less -R $(TREE_OUT)

tree-commit: ## Commit $(TREE_OUT) if changed (Usage: make tree-commit MSG="Update tree")
	@msg="$${MSG:-Update project tree}"; \
	git add $(TREE_OUT); \
	if git diff --cached --quiet; then \
		echo "No changes to commit for $(TREE_OUT)."; \
	else \
		git commit -m "$$msg"; \
	fi

tree-push: ## Push current branch to origin
	@git push

tree-publish: tree tree-commit tree-push ## Regenerate tree, commit it, and push it
