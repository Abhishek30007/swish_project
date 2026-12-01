# Implementation Milestone Plan (`docs/plan.md`)

> Generated via `plan-step` from [spec.md](file:///c:/Users/BIT/swish_project/docs/spec.md), [PRD.md](file:///c:/Users/BIT/swish_project/docs/PRD.md), [HLD.md](file:///c:/Users/BIT/swish_project/docs/HLD.md), and [LLD.md](file:///c:/Users/BIT/swish_project/docs/LLD.md).  
> **Rule:** Never edit `.go`, `Dockerfile`, or `.github/workflows/` files without explicit user approval for the current milestone.

---

## Milestone Overview

- **Step 1 (Done — Verified & Pushed on `feat/order-store`):** Go Module, Domain Model & Concurrency-Safe Store (`internal/order/`)
- **Step 2 (Done — Verified & Pushed on `feat/http-api`):** HTTP API, Middleware & Server Entrypoint (`internal/api/`, `cmd/order-status-api/`)
- **Step 3 (Done — Verified & Pushed on `feat/dockerfile`):** Multi-Stage Non-Root Container (`Dockerfile`, `.dockerignore`)
- **Step 4 (Done — Verified Green on GitHub Actions `#46716123852`):** 5-Stage GitHub Actions Security CI Gate (`.github/workflows/ci.yml`, `.golangci.yml`)
- **Step 5 (Current — Awaiting Approval):** "Show Me It Bites" Controlled Vulnerability Demo, Write-Up (`docs/WRITEUP.md`, `README.md`), & Final Audit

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

## Step 4 (Done): 5-Stage GitHub Actions Security CI Gate

### 1. Exact Files Created
1. `.golangci.yml`
2. `.github/workflows/ci.yml` — Verified live green on all 5 stages in [Run #46716123852](https://github.com/Abhishek30007/swish_project/actions/runs/46716123852).

---

## Step 5 (Current Milestone — Awaiting Approval): "Show Me It Bites" Proof, Write-Up & Final Audit

### 1. Exact Tasks & Files to Create or Modify
1. **Controlled Vulnerability Demo (`demo/prove-security-gate` branch):**
   - Deliberately pin a real known-vulnerable dependency in `go.mod` (e.g., an older `golang.org/x/net` or `golang.org/x/text` with a real reachable CVE or `trivy fs` CRITICAL/HIGH CVE) so Stage 3 (`govulncheck` / `trivy fs`) catches and fails the build—without polluting git history with fake secrets that trigger `gitleaks` on historical commits.
   - Push to `demo/prove-security-gate` and capture the **failing GitHub Actions run** URL and job breakdown.
   - Apply the real remediation commit (upgrade to the patched dependency version / tidy clean) on `demo/prove-security-gate`, push, and capture the **passing GitHub Actions run** URL.
2. **`docs/WRITEUP.md`** (submission deliverable for Arjun & interview):
   - Evidence of failing and passing CI runs (links, what the vulnerability was, why it is dangerous, which stage caught it, and how it was fixed).
   - **"The Gap No Scanner Covers"**: What happens if `customer_id` check is missing or inverted, why SAST/SCA/gitleaks/trivy stay green, and how authz regression tests + container smoke assertions + DAST close the gap.
   - AI thought-process summary + 1–2 concrete sentences on real AI/tooling catches during this task (e.g., `.gitignore` hiding `cmd/order-status-api`, stale `aquasecurity/trivy-action@0.36.0` 404, `golang:1.23` vs `1.27.4` stdlib CVEs).
   - High-agency roadmap ("What I'd add with more time").
3. **`README.md`**:
   - Project overview, local run & Docker quickstart, `curl` examples (`GET`, owner `POST`, unauthorized `403` `POST`), test commands, and links to `docs/`.
4. **Update `docs/PRD.md`** checking off Phase D (Actions 11–13) and push cleanly.

---

> **STOP:** Waiting for user approval (`"Approved for Step 5"`) before running the controlled vulnerability demo and finalizing the write-up.
