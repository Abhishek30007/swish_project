# Project Rules (Go API + Multi-Step Tasks + CI)

## Core Workflow Rules
1. **Plan First**: Never edit `.go` or `.github/workflows/` files without an approved step in `docs/plan.md`.
2. **One Milestone at a Time**: Complete, test, and verify a single task step before starting the next. Update checkboxes in `docs/PRD.md` as milestones complete.
3. **Git Safety**: Never `git push` directly to `main` or `master`. Always work on a `feat/<step-name>` branch and open a PR. Never commit `.env` files, tokens, or secrets (except during the controlled "Prove the gate works" CI demonstration on a dedicated branch if using a fake/example key, which must be cleaned up/remediated in the subsequent fix commit).

## Go & API Standards
- Follow standard Go layout (`cmd/`, `internal/`, `pkg/`). Keep business, authorization, and storage logic inside `internal/` decoupled from HTTP handlers.
- Propagate `context.Context` across all API handlers, store/database calls, and background/shutdown operations for clean timeouts and cancellation.
- Wrap errors with context (`fmt.Errorf("step X failed: %w", err)`) and validate all incoming API payloads strictly (size limits, unknown fields, required non-empty fields, valid enum values).
- Never leak internal error details, stack traces, or unauthorized order details in HTTP error responses.
- Write table-driven tests (`*_test.go`) for every handler, service method, and edge case, including concurrent access tests verified with `go test -race`.

## Security & Authorization Standards
- Treat authorization/ownership checks (`order.CustomerID == req.CustomerID`) as first-class invariants with dedicated regression tests (missing, empty, mismatched, and concurrent updates).
- Document all assumptions and design tradeoffs in `docs/HLD.md` and `docs/WRITEUP.md` so reviewers understand why each decision was made.

## CI Pipeline Standards (`.github/workflows/`)
- Pin third-party GitHub Actions to major versions or commit SHAs.
- Set explicit minimal `permissions:` blocks (e.g., `contents: read`).
- CI must run on every push and pull request and include:
  1. Build & test (`go build ./...`, `go vet ./...`, `go test -race -cover ./...`)
  2. Static analysis / SAST (`gosec`, `staticcheck`, `golangci-lint`) failing on high-severity findings
  3. Dependency vulnerability scanning (`govulncheck`, `trivy fs`)
  4. Secret scanning (`gitleaks`)
  5. Container build & image scanning (`docker build`, `trivy image`)
