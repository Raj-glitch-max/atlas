# Engineering Foundation
# Stack: Go 1.24+. Go gates: build, vet,
# importlint (scripts/check-imports.sh — dependency rules R1-R7), test.

.DEFAULT_GOAL := help

PRECOMMIT := $(shell command -v pre-commit 2>/dev/null)
GITLEAKS  := $(shell command -v gitleaks 2>/dev/null)
GO        := $(shell command -v go 2>/dev/null)

.PHONY: help init lint format docs-lint secrets build vet fmtcheck race importlint test ci upgrade

help: ## list available targets
	@awk 'BEGIN {FS = ":.*##"; printf "Engineering Foundation targets:\n\n"} /^[a-zA-Z][a-zA-Z0-9_-]*:.*##/ { printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

init: ## first-time setup — install git hooks (pre-commit + commit-msg)
	@if [ -z "$(PRECOMMIT)" ]; then echo "pre-commit not found; install: pip install pre-commit (or brew/conda)"; exit 1; fi
	pre-commit install --install-hooks
	@echo "hooks installed (pre-commit + commit-msg)."

lint: ## run pre-commit on all files
	@if [ -z "$(PRECOMMIT)" ]; then echo "lint: pre-commit not found"; exit 1; fi
	pre-commit run --all-files

format: ## run auto-fixing hooks
	@if [ -z "$(PRECOMMIT)" ]; then echo "format: pre-commit not found"; exit 1; fi
	pre-commit run --all-files trailing-whitespace end-of-file-fixer mixed-line-ending || true

docs-lint: ## markdown lint (markdownlint-cli2 via npx)
	@if ! command -v npx >/dev/null 2>&1; then echo "docs-lint: npx not installed — SKIPPED (run in CI)"; else npx --yes markdownlint-cli2 '**/*.md' '!**/node_modules/**' '!ui/dist/**' '!.claude/**' '!.dossier/**' '!docs/audit/**'; fi

secrets: ## scan for secrets (gitleaks)
	@if [ -z "$(GITLEAKS)" ]; then echo "secrets: gitleaks not installed — SKIPPED (run in CI)"; else gitleaks detect --redact --config .gitleaks.toml --source .; fi

build: ## compile every package
	@if [ -z "$(GO)" ]; then echo "build: go toolchain not found"; exit 1; fi
	go build ./...

vet: ## run go vet over every package
	@if [ -z "$(GO)" ]; then echo "vet: go toolchain not found"; exit 1; fi
	go vet ./...

race: ## run the suite under the race detector (mirrors the CI gate)
	@if [ -z "$(GO)" ]; then echo "race: go toolchain not found"; exit 1; fi
	go test -race ./...

fmtcheck: ## fail if any Go file is not gofmt-clean (mirrors the CI gate)
	@if [ -z "$(GO)" ]; then echo "fmtcheck: go toolchain not found"; exit 1; fi
	@unformatted=$$(gofmt -l . || true); \
	if [ -n "$$unformatted" ]; then \
		echo "unformatted files (run 'gofmt -w .'):"; echo "$$unformatted"; exit 1; \
	fi
	@echo "gofmt: clean"

importlint: ## enforce dependency rules R1-R7 (PROJECT_MODULE_SPECIFICATION.md)
	@bash scripts/check-imports.sh --self-test
	@bash scripts/check-imports.sh

test: ## run Go tests for every package
	@if [ -z "$(GO)" ]; then echo "test: go toolchain not found"; exit 1; fi
	go test ./...

ci: ## run the local equivalent of CI (lint + docs-lint + secrets + build + vet + fmtcheck + importlint + test + race)
ci: lint docs-lint secrets build vet fmtcheck importlint test race
	@echo "ci: all gates passed."

upgrade: ## bump pre-commit hooks to latest (pre-commit autoupdate)
	@if [ -z "$(PRECOMMIT)" ]; then echo "pre-commit not found"; exit 1; fi
	pre-commit autoupdate
