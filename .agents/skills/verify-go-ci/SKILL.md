---
name: verify-go-ci
description: Runs Go build, race detector tests, linters, security scans, and GitHub Actions workflow checks against the spec.
---

# Verify Go & CI

Run these checks in order and fix any failures before reporting done:
1. `go mod tidy` and verify `git diff go.mod go.sum` has no unexpected dependencies.
2. `go build ./...` and `go vet ./...`.
3. `go test -race -cover ./...` (ensure new API handlers, ownership rejection paths, and concurrent access paths are tested).
4. Run `golangci-lint run`, `gosec ./...`, `staticcheck ./...`, `govulncheck ./...`, `gitleaks detect`, and `actionlint` (whenever installed and/or whenever `.github/workflows/` changed). Note clearly any tool not installed locally that will run in GitHub Actions.
5. Output a brief verification table mapping each requirement in the current `docs/plan.md` step to the passing test or check that proves it works, and update the matching checkbox in `docs/PRD.md`.
