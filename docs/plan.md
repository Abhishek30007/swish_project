# Implementation Milestone Plan (`docs/plan.md`)

> Generated via `plan-step` from [spec.md](file:///c:/Users/BIT/swish_project/docs/spec.md), [PRD.md](file:///c:/Users/BIT/swish_project/docs/PRD.md), [HLD.md](file:///c:/Users/BIT/swish_project/docs/HLD.md), and [LLD.md](file:///c:/Users/BIT/swish_project/docs/LLD.md).  
> **Rule:** Never edit `.go`, `Dockerfile`, or `.github/workflows/` files without explicit user approval for the current milestone.

---

## Milestone Overview

- **Step 1 (Done — Verified & Pushed on `feat/order-store`):** Go Module, Domain Model & Concurrency-Safe Store (`internal/order/`)
- **Step 2 (Done — Verified & Pushed on `feat/http-api`):** HTTP API, Middleware & Server Entrypoint (`internal/api/`, `cmd/order-status-api/`)
- **Step 3 (Done — Verified & Pushed on `feat/dockerfile`):** Multi-Stage Non-Root Container (`Dockerfile`, `.dockerignore`)
- **Step 4 (Current — Awaiting Approval):** 5-Stage GitHub Actions Security CI Gate (`.github/workflows/ci.yml`, `.golangci.yml`)
- **Step 5:** "Show Me It Bites" Controlled Vulnerability Demo, Write-Up (`docs/WRITEUP.md`, `README.md`), & Final Audit

---

## Step 1 (Done): Go Module, Domain Model & Concurrency-Safe Store

### 1. Exact Files to Create or Modify
1. `go.mod` — Initialize module `github.com/Abhishek30007/swish_project` targeting Go `1.22`+ (stdlib only, zero third-party dependencies).
2. `internal/order/model.go` — `Status` enum, `IsValid()`, `CanTransition(from, to Status) bool`, `Order` struct, and typed sentinel errors.
3. `internal/order/store.go` — `Store` interface (`Get`, `UpdateStatus`), `MemoryStore` implementation with `sync.RWMutex`, `NewMemoryStore(seed []Order)`, and `DefaultSeedOrders()`.
4. `internal/order/store_test.go` — Table-driven unit tests, authorization regression tests, state transition matrix tests, context cancellation tests, and high-concurrency `-race` stress tests.

*(Note: After verification, we will also update `docs/PRD.md` Action 7 checkboxes and push on branch `feat/order-store`.)*

### 2. Interfaces, Types & State Transitions Involved
- **`Status` values:** `pending`, `confirmed`, `shipped`, `delivered`, `cancelled`
- **Allowed state transitions (`CanTransition`):**
  - Idempotent self-transition (`from == to`) is allowed for any valid status.
  - `pending` -> `confirmed` | `cancelled`
  - `confirmed` -> `shipped` | `cancelled`
  - `shipped` -> `delivered`
  - `delivered` -> *(terminal)*
  - `cancelled` -> *(terminal)*
- **Typed sentinel errors:**
  - `ErrOrderNotFound`
  - `ErrUnauthorized`
  - `ErrInvalidInput`
  - `ErrInvalidStatus`
  - `ErrInvalidTransition`
- **`Store` interface:**
  ```go
  type Store interface {
      Get(ctx context.Context, orderID string) (Order, error)
      UpdateStatus(ctx context.Context, orderID, customerID string, next Status) (Order, error)
  }
  ```

### 3. Edge Cases, Concurrency/Authorization Invariants & Failure Modes
- **Value-Copy Isolation:** `MemoryStore` stores `Order` structs by value in `map[string]Order` and returns `Order` by value—never pointers—so callers cannot race on shared memory after locks release.
- **Atomic Ownership + Transition Check:** `UpdateStatus` holds a single `s.mu.Lock()` across lookup, ownership validation, state transition check, and map write, preventing TOCTOU races between concurrent status updates on the same order.
- **Empty / Whitespace Inputs & Zero-Owner Defense:**
  - `strings.TrimSpace(orderID) == ""` or `strings.TrimSpace(customerID) == ""` -> returns `ErrInvalidInput`.
  - Even if a stored `Order` ever had `CustomerID == ""`, `UpdateStatus` checks `o.CustomerID == "" || o.CustomerID != customerID` -> returns `ErrUnauthorized` (so empty cannot match empty).
- **Context Cancellation:** Both `Get` and `UpdateStatus` check `if err := ctx.Err(); err != nil { return Order{}, fmt.Errorf("...: %w", err) }` before touching state.
- **Nil Seed Safety:** `NewMemoryStore(nil)` initializes a non-nil map safely and skips entries with empty `ID`.

### 4. Exact Tests to Add (`internal/order/store_test.go`)
1. `TestStatus_IsValidAndCanTransition` — Table-driven test across all 5×5 `(from, to)` pairs plus invalid status strings.
2. `TestMemoryStore_Get` — Found order returns accurate copy; mutating returned copy does not affect subsequent `Get`; missing ID returns `ErrOrderNotFound`; empty ID returns `ErrInvalidInput`.
3. `TestMemoryStore_UpdateStatus_Ownership` — Table-driven authorization matrix: valid owner succeeds (`200`-equivalent), wrong `customer_id` returns `ErrUnauthorized` and leaves status unchanged, empty `customer_id` returns `ErrInvalidInput`, stored empty `CustomerID` still rejects with `ErrUnauthorized`.
4. `TestMemoryStore_UpdateStatus_Transitions` — Verifies valid progression (`pending -> confirmed -> shipped -> delivered`), idempotent same-status update, and rejected transitions (`delivered -> cancelled`, `cancelled -> confirmed`, `shipped -> cancelled`) returning `ErrInvalidTransition`.
5. `TestMemoryStore_ContextCanceled` — Canceled context aborts `Get` and `UpdateStatus` with `context.Canceled` without mutating state.
6. `TestMemoryStore_ConcurrentAccess` — Spawns 50 goroutines × 50 iterations hitting the same `orderID` with mixed `Get`, authorized `UpdateStatus`, and unauthorized `UpdateStatus`; passes `go test -race` cleanly with zero races and consistent final state.

---

---

## Step 2 (Done): HTTP API, Middleware & Server Entrypoint

### 1. Exact Files Created
1. `internal/api/server.go`
2. `internal/api/handler.go`
3. `internal/api/handler_test.go`
4. `cmd/order-status-api/main.go`

---

## Step 3 (Done): Multi-Stage Non-Root Container

### 1. Exact Files Created
1. `Dockerfile`
2. `.dockerignore`

---

## Step 4 (Current Milestone — Awaiting Approval): 5-Stage GitHub Actions Security CI Gate

### 1. Exact Files to Create or Modify
1. `.golangci.yml` — Configure `golangci-lint` v2/v1 linters (`govet`, `errcheck`, `staticcheck`, `ineffassign`, `unused`, `gosec`).
2. `.github/workflows/ci.yml` — Runs on every `push` and `pull_request` with minimal top-level `permissions: contents: read` and pinned action versions:
   - **Stage 1 (`test`):** `go build ./...`, `go vet ./...`, `go test -race -coverprofile=coverage.out ./...`
   - **Stage 2 (`sast`):** `golangci-lint` (includes `staticcheck` + `govet` + `errcheck`) + standalone `gosec` failing on high-severity findings (`-severity high -confidence medium ./...`)
   - **Stage 3 (`dependency-scan`):** `govulncheck ./...` + `trivy fs` (`severity: HIGH,CRITICAL`, `exit-code: 1`)
   - **Stage 4 (`secret-scan`):** `gitleaks` CLI against full git history (`fetch-depth: 0`, `gitleaks detect --source . --redact --exit-code 1`)
   - **Stage 5 (`container-scan`, bonus):** `docker build -t order-status-api:ci .` + container runtime smoke test (`/healthz`, `GET`, authorized `POST`, unauthorized `403` `POST`) + `trivy image` (`severity: HIGH,CRITICAL`, `exit-code: 1`)

### 2. CI Security & Hardening Invariants
- Explicit minimal `permissions: contents: read` (never `write-all`).
- Pin all third-party actions (`actions/checkout@v4`, `actions/setup-go@v5`, `golangci/golangci-lint-action@v6`, `aquasecurity/trivy-action@0.29.0` or latest pinned v0.x, etc.) and verify `actionlint` / live GitHub Actions execution.
- Zero `continue-on-error: true` on any security gate.

### 3. Verification Checks for Step 4
- Validate workflow YAML syntax and run all stages live on GitHub Actions by pushing `feat/ci-pipeline`!
- Confirm every job (Stage 1–5) passes green on GitHub Actions.

---

> **STOP:** Waiting for user approval (`"Approved for Step 4"`) before creating `.github/workflows/ci.yml` or `.golangci.yml`.
