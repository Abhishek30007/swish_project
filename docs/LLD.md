# Low-Level Design (LLD) — `order-status-api` & Security CI/CD Gate

> **Purpose:** Detailed implementation specification and engineering flowcharts for `docs/plan.md` milestones, Go code, tests, `Dockerfile`, and GitHub Actions CI.  
> **Companion Docs:** [spec.md](./spec.md) | [PRD.md](./PRD.md) | [HLD.md](./HLD.md) | [plan.md](./plan.md)

---

## 1. Repository & Package Layout

```text
swish_project/
├── AGENTS.md                         # Project workflow, Go, security & CI rules
├── .agents/skills/                   # plan-step, verify-go-ci, review-and-push
├── .github/
│   └── workflows/
│       └── ci.yml                    # 5-stage security & quality pipeline
├── cmd/
│   └── order-status-api/
│       └── main.go                   # Server entrypoint, config, seeding, graceful shutdown
├── internal/
│   ├── order/
│   │   ├── model.go                  # Status enum, Order struct, state transitions, sentinel errors
│   │   ├── store.go                  # Store interface, MemoryStore (sync.RWMutex), seed helper
│   │   └── store_test.go             # Unit, authz, state machine, and -race concurrency tests
│   └── api/
│       ├── server.go                 # Router, middleware (recovery, logging, request ID)
│       ├── handler.go                # GET /orders/{id}, POST /orders/{id}/status, GET /healthz
│       └── handler_test.go           # HTTP table-driven tests, BOLA/IDOR regression, concurrent HTTP
├── docs/
│   ├── spec.md                       # Raw take-home brief requirements
│   ├── PRD.md                        # Requirements & end-to-end milestone checklist
│   ├── HLD.md                        # High-level architecture, diagrams & interview defense
│   ├── LLD.md                        # This detailed engineering blueprint & flowcharts
│   ├── plan.md                       # Step-by-step milestone plan (created by plan-step)
│   └── WRITEUP.md                    # Submission report: gate proof, gap analysis, AI review notes
├── Dockerfile                        # Multi-stage non-root static build
├── .dockerignore
├── .golangci.yml                     # Linter & gosec configuration
├── .gitignore
├── go.mod
└── README.md                         # Quickstart, API examples, repo overview
```

---

## 2. Domain & Storage Design (`internal/order`)

### 2.1 Domain Types (`model.go`)

```go
type Status string

const (
    StatusPending   Status = "pending"
    StatusConfirmed Status = "confirmed"
    StatusShipped   Status = "shipped"
    StatusDelivered Status = "delivered"
    StatusCancelled Status = "cancelled"
)

type Order struct {
    ID         string
    CustomerID string
    Status     Status
    UpdatedAt  time.Time
}
```

### 2.2 Sentinel Errors (`model.go`)
- `ErrOrderNotFound` — Order ID does not exist in store (`404 Not Found`).
- `ErrUnauthorized` — Caller `customer_id` does not own `order.CustomerID` or stored owner is empty (`403 Forbidden`).
- `ErrInvalidInput` — Empty/whitespace `orderID` or `customerID`, or malformed JSON input (`400 Bad Request`).
- `ErrInvalidStatus` — Unrecognized `Status` enum value (`400 Bad Request`).
- `ErrInvalidTransition` — State machine rejects `from -> to` (`409 Conflict`).

All store/service functions wrap errors with `fmt.Errorf("...: %w", err)` and preserve sentinel matching via `errors.Is`.

### 2.3 Order Lifecycle State Machine (`CanTransition`)

```mermaid
stateDiagram-v2
    [*] --> pending: Seeded Order
    pending --> confirmed: Owner update
    pending --> cancelled: Owner cancel
    confirmed --> shipped: Owner update
    confirmed --> cancelled: Owner cancel
    shipped --> delivered: Owner update
    delivered --> [*]: Terminal state
    cancelled --> [*]: Terminal state
```

> [!NOTE]
> **Idempotency & Rejection Rules:** For any valid `Status`, an owner updating an order to its *current* status (`from == to`) is allowed idempotently (`200 OK`). Every other cross-state edge (for example, `delivered -> cancelled`, `shipped -> cancelled`, or `cancelled -> confirmed`) returns `ErrInvalidTransition` (`409 Conflict`).

| Current Status | Allowed Next Statuses |
| :--- | :--- |
| `pending` | `pending` (idempotent), `confirmed`, `cancelled` |
| `confirmed` | `confirmed` (idempotent), `shipped`, `cancelled` |
| `shipped` | `shipped` (idempotent), `delivered` |
| `delivered` | `delivered` (idempotent only; terminal) |
| `cancelled` | `cancelled` (idempotent only; terminal) |

### 2.4 Store Interface & `MemoryStore.UpdateStatus` Flowchart (`store.go`)

```go
type Store interface {
    Get(ctx context.Context, orderID string) (Order, error)
    UpdateStatus(ctx context.Context, orderID, customerID string, next Status) (Order, error)
}
```

```mermaid
flowchart TD
    Start(["UpdateStatus(ctx, orderID, customerID, next)"]) --> CtxCheck{"ctx.Err() != nil?"}
    CtxCheck -->|"Yes"| RetCtx["Return wrapped ctx.Err()"]
    CtxCheck -->|"No"| TrimID{"Trimmed orderID empty?"}
    TrimID -->|"Yes"| RetIn1["Return ErrInvalidInput"]
    TrimID -->|"No"| TrimCust{"Trimmed customerID empty?"}
    TrimCust -->|"Yes"| RetIn2["Return ErrInvalidInput"]
    TrimCust -->|"No"| ValidSt{"next.IsValid()?"}
    ValidSt -->|"No"| RetSt["Return ErrInvalidStatus"]
    ValidSt -->|"Yes"| Lock["Acquire s.mu.Lock() + defer Unlock()"]
    Lock --> Lookup{"o, ok := s.orders[id]?"}
    Lookup -->|"!ok"| RetNF["Return ErrOrderNotFound"]
    Lookup -->|"ok"| OwnCheck{"o.CustomerID == '' or o.CustomerID != actor?"}
    OwnCheck -->|"Yes (AuthZ Fail)"| RetUnauth["Return ErrUnauthorized (checked BEFORE transition)"]
    OwnCheck -->|"No (Owner Verified)"| TransCheck{"CanTransition(o.Status, next)?"}
    TransCheck -->|"No"| RetTrans["Return ErrInvalidTransition"]
    TransCheck -->|"Yes"| Mutate["o.Status = next; o.UpdatedAt = s.now().UTC(); s.orders[id] = o"]
    Mutate --> RetOK(["Return Order value copy + nil"])
```

**`MemoryStore` Concurrency Invariants:**
1. **Internal State:** `MemoryStore` holds `mu sync.RWMutex`, `orders map[string]Order`, and `now func() time.Time`.
2. **Value-Copy Isolation:** `orders` stores `Order` values (not `*Order` pointers), and both `Get` and `UpdateStatus` return `Order` by value. Callers never hold a pointer into internal map memory, preventing post-unlock data races.
3. **Atomic Check-and-Update:** `UpdateStatus` holds a single `s.mu.Lock()` across lookup, ownership check, transition check, and map write—eliminating TOCTOU races.
4. **Seed Data (`DefaultSeedOrders()`):**
   - `ord-1001` (`cust-alice`, `pending`)
   - `ord-1002` (`cust-bob`, `confirmed`)
   - `ord-1003` (`cust-alice`, `shipped`)
   - `ord-1004` (`cust-carol`, `delivered`)

---

## 3. HTTP API & Middleware Design (`internal/api`)

### 3.1 Endpoints & Wire Contracts

#### `GET /orders/{id}`
- **Path Param:** `id` (trimmed; empty or whitespace -> `400`).
- **Response `200 OK`:**
  ```json
  {
    "order_id": "ord-1001",
    "status": "pending",
    "updated_at": "2026-12-01T16:00:00Z"
  }
  ```
  *Security note:* `customer_id` is intentionally omitted from `GET` responses so callers cannot harvest another customer's ID.

#### `POST /orders/{id}/status`
- **Request Headers:** `Content-Type: application/json` (parsed via `mime.ParseMediaType` so `application/json; charset=utf-8` succeeds cleanly).
- **Body Size Cap:** `64 KiB` via `http.MaxBytesReader(w, r.Body, 64<<10)`.
- **Request Body:**
  ```json
  {
    "customer_id": "cust-alice",
    "status": "cancelled"
  }
  ```
- **Strict Decoding:**
  - `dec := json.NewDecoder(r.Body)`
  - `dec.DisallowUnknownFields()` (rejects typos or extra injected fields)
  - Verify single JSON object (ensure a second `dec.Decode(&extra)` returns `io.EOF` with no trailing garbage).
  - Trim & validate `customer_id != ""` and `status != ""`.
- **Response `200 OK`:**
  ```json
  {
    "order_id": "ord-1001",
    "status": "cancelled",
    "updated_at": "2026-12-01T16:05:00Z"
  }
  ```

#### `GET /healthz`
- **Response `200 OK`:** `{"status":"ok"}`

### 3.2 `POST /orders/{id}/status` Handler Flowchart & Error Mapping

```mermaid
flowchart TD
    Req(["POST /orders/{id}/status"]) --> Media{"Media type == application/json?"}
    Media -->|"No"| E415["415 Unsupported Media Type"]
    Media -->|"Yes"| Cap["Wrap r.Body with MaxBytesReader 64 KiB"]
    Cap --> Decode{"Strict JSON Decode + Trailing EOF?"}
    Decode -->|"MaxBytesError"| E413["413 Request Entity Too Large"]
    Decode -->|"Syntax / Unknown Field / Trailing Data"| E400a["400 Bad Request"]
    Decode -->|"Valid JSON"| StoreCall["store.UpdateStatus(r.Context(), id, req.CustomerID, Status(req.Status))"]
    StoreCall --> ErrSwitch{"errors.Is(err, ...)"}
    ErrSwitch -->|"ErrInvalidInput or ErrInvalidStatus"| E400b["400 Bad Request"]
    ErrSwitch -->|"ErrUnauthorized"| E403["403 Forbidden (zero owner/status leak)"]
    ErrSwitch -->|"ErrOrderNotFound"| E404["404 Not Found"]
    ErrSwitch -->|"ErrInvalidTransition"| E409["409 Conflict"]
    ErrSwitch -->|"Unexpected / Context Error"| E500["500 Internal Server Error (safe message)"]
    ErrSwitch -->|"nil"| OK200(["200 OK (order_id, status, updated_at)"])
```

All errors return `Content-Type: application/json`:
```json
{
  "error": "human-safe message"
}
```

| Condition | HTTP Status | JSON `error` Message | Security Note |
| :--- | :--- | :--- | :--- |
| Oversized body (`*http.MaxBytesError`) | `413` | `"request body too large"` | Prevents memory exhaustion DoS |
| Wrong `Content-Type` | `415` | `"content-type must be application/json"` | Strict API hygiene |
| Malformed JSON / unknown field / trailing tokens / `ErrInvalidInput` / `ErrInvalidStatus` | `400` | Specific field validation reason (no stack trace) | Safe client feedback |
| `ErrUnauthorized` (`customer_id != order.CustomerID`) | `403` | `"forbidden: customer does not own this order"` | Zero leakage of owner or current status |
| `ErrOrderNotFound` | `404` | `"order not found"` | Safe lookup failure |
| `ErrInvalidTransition` | `409` | `"invalid order status transition"` | Protects state machine integrity |
| Context cancelled / unexpected internal error / panic | `500` (or `503` if shutting down) | `"internal server error"` | Internal details logged server-side only |

### 3.3 Server Hardening (`cmd/order-status-api/main.go`)
- `http.Server` explicit timeouts (also enforced by `gosec` rule `G112`):
  - `ReadHeaderTimeout: 5 * time.Second`
  - `ReadTimeout: 10 * time.Second`
  - `WriteTimeout: 10 * time.Second`
  - `IdleTimeout: 60 * time.Second`
- Graceful shutdown using `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` with `10 * time.Second` shutdown deadline.
- Structured logging via `log/slog` JSON handler (logs `request_id`, `method`, `path`, `status`, `latency_ms`; never logs full request bodies).

---

## 4. Test Strategy, Concurrency Flow & Coverage Matrix

```mermaid
sequenceDiagram
    participant Readers as 25 Reader Goroutines
    participant Attackers as 12 Attacker Goroutines (cust-attacker)
    participant Owners as 13 Owner Goroutines (cust-owner)
    participant Store as MemoryStore (sync.RWMutex)

    par Concurrent -race Stress Test (50 workers x 50 iterations)
        Readers->>Store: Get(ctx, "ord-race") [RLock]
        Store-->>Readers: Value copy (never invalid status)
    and
        Attackers->>Store: UpdateStatus(..., "cust-attacker", cancelled) [Lock]
        Store-->>Attackers: Always ErrUnauthorized (never mutates)
    and
        Owners->>Store: UpdateStatus(..., "cust-owner", confirmed/shipped/delivered) [Lock]
        Store-->>Owners: Updated value copy OR ErrInvalidTransition
    end
```

Every PR must pass `go test -race -cover ./...`:

| Test File | Test Case | What It Proves |
| :--- | :--- | :--- |
| `internal/order/store_test.go` | `TestStatus_IsValidAndCanTransition` | All 5x5 `(from, to)` state transitions + invalid status strings |
| `internal/order/store_test.go` | `TestMemoryStore_Get` | Found returns value copy; missing returns `ErrOrderNotFound`; mutating copy does not mutate store |
| `internal/order/store_test.go` | `TestMemoryStore_UpdateStatus_Ownership` | Owner succeeds; wrong `customer_id` returns `ErrUnauthorized` and leaves status unchanged; empty `customer_id` returns `ErrInvalidInput`; stored empty `CustomerID` still rejects with `ErrUnauthorized` |
| `internal/order/store_test.go` | `TestMemoryStore_UpdateStatus_Transitions` | Invalid status returns `ErrInvalidStatus`; valid progression (`pending -> confirmed -> shipped -> delivered`); terminal transition returns `ErrInvalidTransition` |
| `internal/order/store_test.go` | `TestMemoryStore_ContextCanceled` | Cancelled `context.Context` returns `context.Canceled` before mutating state |
| `internal/order/store_test.go` | `TestMemoryStore_ConcurrentAccess` | 50 goroutines x 50 iterations hitting the same order ID; passes `-race` cleanly and `StatusCancelled` never slips through |
| `internal/api/handler_test.go` | `TestGetOrder` | `200` omits `customer_id`; `404` on unknown ID; `400` on whitespace/invalid ID |
| `internal/api/handler_test.go` | `TestPostOrderStatus_Table` | `200` happy path; `403` wrong customer (even on `delivered` order, verifying no owner/status leak); `400` missing `customer_id`, invalid status, unknown fields, malformed/trailing JSON; `404` missing order; `409` invalid transition; `413` oversized body; `415` wrong `Content-Type` |
| `internal/api/handler_test.go` | `TestPostOrderStatus_MeeraRegression` | Explicit scenario from brief: `cust-attacker` tries to cancel `cust-alice`'s `ord-1001` -> `403`, subsequent `GET /orders/ord-1001` remains `pending` |
| `internal/api/handler_test.go` | `TestHTTP_ConcurrentUpdates` | Live `httptest.NewServer` bombarded concurrently by authorized + unauthorized HTTP clients under `go test -race` |

---

## 5. Container & CI/CD Detailed Spec

### 5.1 `Dockerfile`
- **Stage 1 (`builder`):** `golang:1.27.4-alpine` — copy `go.mod`, `go mod download`, copy `cmd/` and `internal/`, `CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-status-api ./cmd/order-status-api`.
- **Stage 2 (`runtime`):** `gcr.io/distroless/static-debian12:nonroot` — copy `/out/order-status-api`, `USER nonroot:nonroot`, `EXPOSE 8080`, `ENTRYPOINT ["/order-status-api"]`.

> [!WARNING]
> **Distroless `HEALTHCHECK` Trap:** `gcr.io/distroless/static-debian12:nonroot` has **no `/bin/sh`, `curl`, or `wget`**. Never add a shell-based `HEALTHCHECK CMD wget ...` in `Dockerfile` or container health checks will fail permanently. Either rely on HTTP `GET /healthz` from the orchestrator/smoke test or implement a `-healthcheck` flag in the Go binary itself.

### 5.2 `.github/workflows/ci.yml`
- **Triggers:** `on: push` and `on: pull_request`.
- **Top-level permissions:** `permissions: contents: read`.
- **Jobs:**
  1. `build-and-test`: `actions/checkout@v7`, `actions/setup-go@v7` (`go-version: "1.27.4"`), `go build ./...`, `go vet ./...`, `go test -v -race -coverprofile=coverage.out ./...`, `go tool cover -func=coverage.out`.
  2. `sast`: `golangci/golangci-lint-action@v9.3.0` (`staticcheck`, `govet`, `errcheck`, `gosec` via `.golangci.yml`) + standalone `gosec@v2.30.0` (`gosec -severity high -confidence medium ./...`).
  3. `dependency-scan`: `govulncheck@v1.10.0` (`govulncheck ./...`) + official `trivy v0.77.0` release binary (`trivy fs --severity HIGH,CRITICAL --exit-code 1 .`).
  4. `secret-scan`: `actions/checkout@v7` with `fetch-depth: 0` + official `gitleaks v8.30.1` binary (`gitleaks detect --source . --verbose --redact --exit-code 1`) so it runs reliably without `GITLEAKS_LICENSE` friction on any repo type.
  5. `container-scan` (`needs: [build-and-test]`): `docker build -t order-status-api:ci .`, live container smoke test (`/healthz` readiness loop, unauthorized `POST` asserting `403`, authorized `POST` asserting `200`), and `trivy v0.77.0` binary (`trivy image --severity HIGH,CRITICAL --exit-code 1 order-status-api:ci`).

### 5.3 "Show Me It Bites" Controlled Demo Plan

> [!WARNING]
> **Full-History `gitleaks` Trap:** Because Stage 4 runs `gitleaks` with `fetch-depth: 0` (scanning **all commits** in the branch history), committing a fake API key in Commit 1 and deleting it in Commit 2 on the same branch will **still fail `gitleaks` on Commit 2**!  
> **Recommended Strategy:** Plant a **known-vulnerable dependency pinned in `go.mod`** (explicitly listed in the brief) on `demo/prove-security-gate` so Commit 1 genuinely fails Stage 3 (`govulncheck` / `trivy fs`) and Commit 2 (upgrading `go.mod` to the patched version) genuinely turns all 5 CI stages green.

1. Create a dedicated branch `demo/prove-security-gate` from `main` after Milestone 4 passes green.
2. Commit 1: Plant one real vulnerability (recommended: pin a known-CVE Go dependency in `go.mod` with a tiny benign usage so `govulncheck` flags it as reachable).
3. Push and capture the **failing GitHub Actions run** URL, failing job logs, and screenshot.
4. Commit 2: Push the **real remediation** (upgrade dependency in `go.mod`), wait for all 5 stages to pass green, and capture the **passing GitHub Actions run** URL and screenshot.
5. Document both runs, root cause, and which stage caught it in `docs/WRITEUP.md`.
