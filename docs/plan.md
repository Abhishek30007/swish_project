# Implementation Milestone Plan (`docs/plan.md`)

> Generated via `plan-step` from [spec.md](file:///c:/Users/BIT/swish_project/docs/spec.md), [PRD.md](file:///c:/Users/BIT/swish_project/docs/PRD.md), [HLD.md](file:///c:/Users/BIT/swish_project/docs/HLD.md), and [LLD.md](file:///c:/Users/BIT/swish_project/docs/LLD.md).  
> **Rule:** Never edit `.go`, `Dockerfile`, or `.github/workflows/` files without explicit user approval for the current milestone.

---

## Milestone Overview

- **Step 1 (Done — Verified & Pushed on `feat/order-store`):** Go Module, Domain Model & Concurrency-Safe Store (`internal/order/`)
- **Step 2 (Current — Awaiting Approval):** HTTP API, Middleware & Server Entrypoint (`internal/api/`, `cmd/order-status-api/`)
- **Step 3:** Multi-Stage Non-Root Container (`Dockerfile`, `.dockerignore`)
- **Step 4:** 5-Stage GitHub Actions Security CI Gate (`.github/workflows/ci.yml`, `.golangci.yml`)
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

## Step 2 (Current Milestone — Awaiting Approval): HTTP API, Middleware & Server Entrypoint

### 1. Exact Files to Create or Modify
1. `internal/api/server.go` — `Server` struct, Go 1.22+ `http.NewServeMux` route wiring, middleware chain (panic recovery, `X-Request-Id` propagation/generation, structured `log/slog` access logging).
2. `internal/api/handler.go` — Handlers for `GET /orders/{id}`, `POST /orders/{id}/status`, `GET /healthz`, strict JSON decoder (`http.MaxBytesReader` 64 KiB, `DisallowUnknownFields`, single-object check), and safe error-to-HTTP mapping.
3. `internal/api/handler_test.go` — Table-driven HTTP handler tests, Meera's bug BOLA/IDOR regression tests, `403` zero-leak & `GET` no-`customer_id` privacy tests, and concurrent `httptest.NewServer` `-race` tests.
4. `cmd/order-status-api/main.go` — Binary entrypoint reading `PORT` (default `8080`), initializing `MemoryStore(DefaultSeedOrders())`, configuring `http.Server` timeouts (`ReadHeaderTimeout: 5s`, `ReadTimeout: 10s`, `WriteTimeout: 10s`, `IdleTimeout: 60s`), and graceful `SIGINT`/`SIGTERM` shutdown.

### 2. API Routes, Schemas & Error Mapping Involved
- `GET /orders/{id}` -> `200 OK` `{"order_id":"...","status":"...","updated_at":"..."}` (intentionally omits `customer_id`).
- `POST /orders/{id}/status` -> requires `Content-Type: application/json`, body `{"customer_id":"...","status":"..."}` -> `200 OK` on valid owner & transition.
- `GET /healthz` -> `200 OK` `{"status":"ok"}`.
- Error mapping: `400` (bad JSON/unknown fields/missing fields/invalid status), `403` (`ErrUnauthorized` — generic body with zero owner/status leakage), `404` (`ErrOrderNotFound`), `409` (`ErrInvalidTransition`), `413` (`MaxBytesError`), `415` (non-JSON `Content-Type`), `500` (unexpected internal error/panic).

### 3. Edge Cases, Concurrency/Authorization Invariants & Failure Modes
- Reject unknown JSON fields, trailing JSON garbage, oversized bodies (> 64 KiB), and non-JSON `Content-Type`.
- Never log raw request bodies or leak internal error strings/stack traces in HTTP responses.
- Propagate `r.Context()` directly into `store.Get` and `store.UpdateStatus`.

### 4. Exact Tests to Add (`internal/api/handler_test.go`)
1. `TestGetOrder` (`200` omits `customer_id`, `404`, `400` whitespace ID).
2. `TestPostOrderStatus_Table` (`200`, `403`, `400` variants, `404`, `409`, `413`, `415`).
3. `TestPostOrderStatus_MeeraRegression` (`cust-attacker` tries to cancel `cust-alice`'s order -> `403`, order stays `pending`).
4. `TestHTTP_ConcurrentUpdates` (concurrent `httptest.NewServer` clients hitting `GET` and `POST .../status` under `-race`).

---

> **STOP:** Waiting for user approval (`"Approved for Step 2"`) before creating `internal/api/` or `cmd/` `.go` files.
