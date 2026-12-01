# Low-Level Design (LLD) — `order-status-api` & Security CI/CD Gate

> **Purpose:** Detailed implementation specification for `docs/plan.md` milestones, Go code, tests, Dockerfile, and GitHub Actions CI.  
> **Companion Docs:** [spec.md](file:///c:/Users/BIT/swish_project/docs/spec.md) | [PRD.md](file:///c:/Users/BIT/swish_project/docs/PRD.md) | [HLD.md](file:///c:/Users/BIT/swish_project/docs/HLD.md)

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
│   ├── HLD.md                        # High-level architecture & interview defense
│   ├── LLD.md                        # This detailed engineering blueprint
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
- `ErrOrderNotFound` — Order ID does not exist in store.
- `ErrUnauthorized` — Caller `customer_id` does not own `order.CustomerID` (or stored owner is empty).
- `ErrInvalidInput` — Empty `orderID`, empty `customerID`, or unrecognized `Status`.
- `ErrInvalidTransition` — State machine rejects `from -> to`.

All store/service functions wrap unexpected errors with `fmt.Errorf("...: %w", err)` and preserve sentinel matching via `errors.Is`.

### 2.3 Order State Transition Matrix (`CanTransition`)

| Current Status | Allowed Next Statuses |
| :--- | :--- |
| `pending` | `pending` (idempotent), `confirmed`, `cancelled` |
| `confirmed` | `confirmed` (idempotent), `shipped`, `cancelled` |
| `shipped` | `shipped` (idempotent), `delivered` |
| `delivered` | `delivered` (idempotent only; terminal) |
| `cancelled` | `cancelled` (idempotent only; terminal) |

*Note:* Attempting to cancel a `delivered` or `shipped` order, or reactivate a `cancelled` order, returns `ErrInvalidTransition` (`409 Conflict`).

### 2.4 Store Interface & Concurrency Protocol (`store.go`)

```go
type Store interface {
    Get(ctx context.Context, orderID string) (Order, error)
    UpdateStatus(ctx context.Context, orderID, customerID string, next Status) (Order, error)
}
```

**`MemoryStore` Implementation & Race-Safety Invariants:**
1. **Internal State:**
   ```go
   type MemoryStore struct {
       mu     sync.RWMutex
       orders map[string]Order
       now    func() time.Time
   }
   ```
2. **Value-Copy Isolation:** `orders` stores `Order` values (not `*Order` pointers), and both `Get` and `UpdateStatus` return `Order` by value. Callers never hold a pointer into internal map memory, making read/write races impossible after the lock releases.
3. **Atomic Check-and-Update:** `UpdateStatus` acquires `s.mu.Lock()` once and performs:
   - `ctx.Err()` check (supports request cancellation/timeouts cleanly).
   - Input validation (`strings.TrimSpace(orderID) == ""`, `strings.TrimSpace(customerID) == ""`, `!next.IsValid()` -> `ErrInvalidInput`).
   - Lookup (`ok` check -> `ErrOrderNotFound`).
   - **Ownership invariant:** `if o.CustomerID == "" || o.CustomerID != customerID { return Order{}, ErrUnauthorized }` (defends against both mismatched caller IDs and malformed zero-owner records).
   - **Transition invariant:** `if !CanTransition(o.Status, next) { return Order{}, ErrInvalidTransition }`.
   - Mutate local copy `o.Status = next`, `o.UpdatedAt = s.now().UTC()`, store `s.orders[orderID] = o`, unlock, and return `o`.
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
- **Request Headers:** `Content-Type: application/json` (optional charset permitted).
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
  - Verify single JSON object (no trailing tokens after first object).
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

### 3.2 Error Envelope & Status Mapping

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
| Malformed JSON / unknown field / empty field / invalid `status` | `400` | Specific field validation reason (no stack trace) | Safe client feedback |
| `ErrUnauthorized` (`customer_id != order.CustomerID`) | `403` | `"forbidden: customer does not own this order"` | Zero leakage of owner or current status |
| `ErrOrderNotFound` | `404` | `"order not found"` | Safe lookup failure |
| `ErrInvalidTransition` | `409` | `"invalid order status transition"` | Protects state machine integrity |
| Context cancelled / unexpected internal error / panic | `500` (or `503` if shutting down) | `"internal server error"` | Internal details logged server-side only |

### 3.3 Server Hardening (`cmd/order-status-api/main.go`)
- `http.Server` explicit timeouts (also required by `gosec` rule `G112`):
  - `ReadHeaderTimeout: 5 * time.Second`
  - `ReadTimeout: 10 * time.Second`
  - `WriteTimeout: 10 * time.Second`
  - `IdleTimeout: 60 * time.Second`
- Graceful shutdown using `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` with `10 * time.Second` shutdown deadline.
- Structured logging via `log/slog` JSON handler (logs `request_id`, `method`, `path`, `status`, `latency_ms`; never logs full request bodies).

---

## 4. Test Strategy & Coverage Matrix

Every PR must pass `go test -race -cover ./...`:

| Test File | Test Case | What It Proves |
| :--- | :--- | :--- |
| `internal/order/store_test.go` | `TestMemoryStore_Get` | Found returns value copy; missing returns `ErrOrderNotFound`; mutating returned `Order` does not mutate store |
| `internal/order/store_test.go` | `TestMemoryStore_UpdateStatus_Ownership` | Owner succeeds; wrong `customer_id` returns `ErrUnauthorized` and leaves status unchanged; empty `customer_id` fails even if stored `CustomerID == ""` |
| `internal/order/store_test.go` | `TestMemoryStore_UpdateStatus_Transitions` | Table-driven coverage of all valid/invalid state transitions (`ErrInvalidTransition`) and invalid statuses (`ErrInvalidInput`) |
| `internal/order/store_test.go` | `TestMemoryStore_ContextCanceled` | Cancelled `context.Context` returns `context.Canceled` before mutating state |
| `internal/order/store_test.go` | `TestMemoryStore_ConcurrentAccess` | 50 goroutines × 50 iterations performing concurrent `Get` and `UpdateStatus` (authorized + unauthorized) on the same order ID; passes `-race`, final state remains valid |
| `internal/api/handler_test.go` | `TestGetOrder` | `200` omits `customer_id`; `404` on unknown ID; `400` on invalid ID |
| `internal/api/handler_test.go` | `TestPostOrderStatus_Table` | Happy path `200`; `403` wrong customer (verifies body contains no owner/status leak and state did not change); `400` missing `customer_id`, unknown JSON fields, malformed JSON, invalid status; `404` missing order; `409` invalid transition; `413` oversized body; `415` wrong content-type |
| `internal/api/handler_test.go` | `TestPostOrderStatus_MeeraRegression` | Explicit scenario from brief: `cust-attacker` tries to cancel `cust-alice`'s order `ord-1001` -> rejected `403`, subsequent `GET /orders/ord-1001` still `pending` |
| `internal/api/handler_test.go` | `TestHTTP_ConcurrentUpdates` | Live `httptest.NewServer` bombarded concurrently by authorized + unauthorized HTTP clients under `go test -race` |

---

## 5. Container & CI/CD Detailed Spec

### 5.1 `Dockerfile`
- **Stage 1 (`builder`):** `golang:1.23-alpine` — copy `go.mod` (and `go.sum` if present), `go mod download`, copy source, `CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-status-api ./cmd/order-status-api`.
- **Stage 2 (`runtime`):** `gcr.io/distroless/static-debian12:nonroot` — copy `/out/order-status-api`, `USER nonroot:nonroot`, `EXPOSE 8080`, `ENTRYPOINT ["/order-status-api"]`.
- **Why Distroless Non-Root:** Minimizes OS package count for `trivy image`, removes shell/package manager from runtime container, and drops root privileges.

### 5.2 `.github/workflows/ci.yml`
- **Triggers:** `on: push` and `on: pull_request`.
- **Top-level permissions:** `permissions: contents: read`.
- **Jobs:**
  1. `test`: `actions/checkout@v4`, `actions/setup-go@v5` (`go-version-file: go.mod`), `go build ./...`, `go vet ./...`, `go test -race -coverprofile=coverage.out ./...`.
  2. `sast`: `golangci/golangci-lint-action@v6` (includes `staticcheck`, `govet`, `errcheck`, `gosec` via `.golangci.yml`) + standalone `securego/gosec` (or `go run github.com/securego/gosec/v2/cmd/gosec@v2...` failing on high severity).
  3. `vuln-scan`: `golang/govulncheck-action@v1` (or `govulncheck ./...`) + `aquasecurity/trivy-action` (`scan-type: fs`, `severity: HIGH,CRITICAL`, `exit-code: 1`).
  4. `secret-scan`: `actions/checkout@v4` with `fetch-depth: 0` + `gitleaks/gitleaks-action@v2` (using `GITHUB_TOKEN` or `gitleaks detect --source . --verbose` CLI so it works cleanly without paid license issues on personal/private repos!).  
     *Important implementation note:* `gitleaks/gitleaks-action@v2` requires `GITLEAKS_LICENSE` for organization repos; running the official `gitleaks` binary directly (`gitleaks detect --source . --redact --exit-code 1`) works reliably on **any** personal, private, or org repo with zero license friction! We will verify this detail when writing `ci.yml`.
  5. `container-scan` (needs `test`): `docker/setup-buildx-action@v3`, `docker build -t order-status-api:ci .`, `aquasecurity/trivy-action` (`image-ref: order-status-api:ci`, `severity: HIGH,CRITICAL`, `exit-code: 1`, `ignore-unfixed: false`).

### 5.3 "Show Me It Bites" Controlled Demo Plan
1. Create a dedicated branch `demo/prove-security-gate` from `main` after Milestone 4 passes green.
2. Plant **one real vulnerability** — e.g., pin a known-vulnerable dependency in `go.mod` (such as an older `golang.org/x/net` or `gopkg.in/yaml.v3` with a real CVE, or a realistic fake AWS access key pattern `AKIA...` for `gitleaks`) — prefer a real known-CVE dependency in `go.mod` or `gosec` high-severity finding (e.g., `G402`/`G101`) so no fake secret ever lingers in git history on `main`!  
   - Actually, pinning a real vulnerable Go dependency in `go.mod` (e.g., `golang.org/x/crypto` or `golang.org/x/net` at an older CVE tag used in a harmless import) OR committing a test-only `AKIA...` on the demo branch (and **never merging the demo commit directly**, or squashing/fixing on the PR branch) cleanly proves the gate! Let's decide exact details in `docs/plan.md` Milestone 5.
3. Capture the **failing GitHub Actions run** URL, failing job logs, and screenshot.
4. Push the **real remediation commit** on that branch, wait for all 5 stages to go green, and capture the **passing GitHub Actions run** URL and screenshot.
5. Document both runs in `docs/WRITEUP.md`.
