# High-Level Design (HLD) — `order-status-api` & Security CI/CD Gate

> **Purpose:** Primary technical architecture and decision reference for downstream implementation agents (via `LLD.md` and `plan.md`) and for tomorrow's engineering/security interview defense.  
> **Companion Docs:** [spec.md](file:///c:/Users/BIT/swish_project/docs/spec.md) | [PRD.md](file:///c:/Users/BIT/swish_project/docs/PRD.md) | [LLD.md](file:///c:/Users/BIT/swish_project/docs/LLD.md)

---

## 1. Executive Summary & Architectural Philosophy

This system solves two coupled failures in the Swish incident brief:
1. **Application Logic / Authorization Failure ("Meera's Incident"):** Unchecked order status updates allowed any `customer_id` to modify another customer's order (`OWASP API1:2023 — Broken Object Level Authorization / BOLA`).
2. **Delivery Gate Failure ("Arjun's Incidents"):** Code went straight from "compiles" to "production" with no automated checks for data races, unsafe code patterns, known dependency CVEs, committed secrets, or vulnerable container images.

**Core Design Thesis:**  
Security scanners cannot detect business-logic authorization bugs ("The Gap No Scanner Covers"). Therefore, **correctness and authorization** are enforced as explicit domain invariants with deterministic race-tested coverage in Part 1, while **supply-chain, secret, SAST, and container hygiene** are enforced automatically in Part 2.

---

## 2. System Architecture

### 2.1 Service Architecture (`order-status-api`)

```mermaid
flowchart LR
    Client["Client / Caller"] -->|"HTTP/1.1 JSON"| MW["HTTP Middleware Chain<br/>(Recovery, RequestID, Logging, Timeout)"]
    MW --> Router["Go 1.22+ net/http ServeMux<br/>GET /orders/{id}<br/>POST /orders/{id}/status<br/>GET /healthz"]
    Router --> Handler["HTTP Handlers<br/>(Strict JSON Decode & Size Limit)"]
    Handler -->|"context.Context + DTO"| Service["Order Service / Domain Rules<br/>(Ownership Check + State Machine)"]
    Service -->|"Store Interface"| Store["Concurrency-Safe MemoryStore<br/>(sync.RWMutex + Value-Copy Isolation)"]
```

### 2.2 Separation of Concerns
- **`cmd/order-status-api`**: Process bootstrap, configuration (port, timeouts), seeded initial state, `http.Server` with safe timeouts, and graceful `SIGINT`/`SIGTERM` shutdown.
- **`internal/order`**: Pure domain types, state machine transition rules, typed sentinel errors, `Store` interface, and `MemoryStore` concurrency implementation. Zero HTTP dependencies.
- **`internal/api`**: HTTP routing, middleware (panic recovery, structured request logging without leaking sensitive fields), strict JSON parsing, and HTTP status mapping.

---

## 3. High-Level API Design

| Method & Path | Purpose | AuthZ / Invariant | Success | Failure Codes |
| :--- | :--- | :--- | :--- | :--- |
| `GET /orders/{id}` | Retrieve an order's current status | Validates non-empty `{id}` | `200 OK` (`id`, `status`, `updated_at`) | `400` invalid ID, `404` not found |
| `POST /orders/{id}/status` | Update an order's status | **Must satisfy** `req.CustomerID != ""` AND `order.CustomerID == req.CustomerID`, plus valid state transition | `200 OK` (updated order status) | `400` malformed/missing fields, `403` ownership mismatch, `404` not found, `409` invalid transition, `413` body > 64 KB |
| `GET /healthz` | Liveness/readiness probe for Docker/orchestrators | None (no PII) | `200 OK` (`{"status":"ok"}`) | `503` if shutting down |

### Key API Security & Privacy Decisions
1. **Zero Leakage on `403 Forbidden`:** When `customer_id` does not match `order.CustomerID`, return a generic `{"error":"forbidden"}` without returning the real owner, current order status, or timestamps.
2. **Response Minimization on `GET /orders/{id}`:** Return `order_id`, `status`, and `updated_at`—omit `customer_id` from `GET` responses!  
   *Why?* If `GET /orders/{id}` returned `customer_id` publicly, an attacker could call `GET /orders/123`, read the owner's `customer_id`, and replay it in `POST /orders/123/status`. Omitting `customer_id` from the public `GET` payload closes that trivial reconnaissance vector.

---

## 4. High-Agency Technical Decisions & Tradeoffs (Interview Defense)

The brief intentionally left several implementation details open ("Where I haven't spelled it out, make a call and tell me why"). Below are every call made and its engineering justification:

### Decision 1: In-Memory Store (`sync.RWMutex` + Value Copies) vs. Embedded SQLite
- **Choice:** `MemoryStore` protected by `sync.RWMutex` behind an `order.Store` interface (`Get`, `UpdateStatus`), seeded with realistic sample orders on startup.
- **Why:**
  1. **Zero CGo / Minimal Container Surface:** Popular SQLite Go drivers (`mattn/go-sqlite3`) require CGo, forcing `gcc`/libc into builds and expanding container CVEs. Pure Go (`CGO_ENABLED=0`) builds a tiny static binary runnable on `distroless/static:nonroot`.
  2. **Clean Concurrency Semantics:** Under `go test -race`, a single `sync.RWMutex` protecting a `map[string]Order` (returning **by value**, never pointers to internal map entries) guarantees zero data races, atomic check-and-update (`customer_id` check + state transition + write all happen under one write lock `Lock()`), and zero lock-ordering deadlocks.
  3. **Swappability:** Defining `type Store interface` lets us swap in SQLite (`modernc.org/sqlite`) or PostgreSQL later with zero handler changes.
- **Tradeoff:** State does not persist across container restarts—acceptable per brief ("An in-memory store or an embedded SQLite file is enough").

### Decision 2: Ownership Check vs. Real Authentication
- **Choice:** Enforce `order.CustomerID == req.CustomerID` strictly as specified in the brief (`customer_id` in request body), rejecting empty/whitespace strings (`400`) and mismatches (`403`).
- **Security Judgment Call (Critical for Interview):** Accepting `customer_id` in an unauthenticated JSON body trusts the caller's self-asserted identity. If `GET` or logs ever leak `customer_id`, or an attacker guesses `cust-001`, body-level `customer_id` alone is insufficient against an external attacker.
- **Production Remediation Path:** In production, identity must come from a verified authentication layer (e.g., JWT `sub` claim or signed session token extracted in auth middleware into `context.Context`), not a mutable request body field. We preserve the brief's exact API contract while isolating ownership verification so replacing `req.CustomerID` with `auth.CustomerIDFromContext(ctx)` is a 1-line service change.

### Decision 3: Order State Machine vs. Arbitrary Status Strings
- **Choice:** Restrict statuses to an explicit enum (`pending`, `confirmed`, `shipped`, `delivered`, `cancelled`) and enforce valid transitions (e.g., `delivered` and `cancelled` are terminal; `pending` -> `confirmed|cancelled`; `confirmed` -> `shipped|cancelled`; `shipped` -> `delivered`).
- **Why:** Prevents invalid business states (like cancelling an already delivered order or setting status to `"banana"`), returning `400` for unknown status values and `409 Conflict` for disallowed transitions.
- **Idempotency Consideration:** Updating an order to its *current* status by its valid owner can either be a safe `200 OK` no-op or `409`; treating same-status update by owner as an idempotent `200 OK` no-op avoids spurious retry failures while terminal cross-state transitions return `409`.

### Decision 4: `403 Forbidden` vs. `404 Not Found` on Ownership Mismatch
- **Choice:** Return `404` when the order ID does not exist, and `403` when the order exists but `customer_id` does not match.
- **Tradeoff:** Distinguishing `403` vs `404` allows order-ID existence probing (enumeration). In high-security external APIs, returning `404` for both hides existence; here `403` makes authorization failures explicit for customer/support debugging and testing, and order IDs in production should be non-sequential UUIDs rather than guessable integers.

### Decision 5: Standard Library `net/http` (Go 1.22+) vs. Third-Party Frameworks
- **Choice:** Pure stdlib `net/http` using Go 1.22 method+path routing (`GET /orders/{id}`, `POST /orders/{id}/status`).
- **Why:** Eliminates dozens of transitive dependencies from `go.mod`—fewer potential CVEs in `govulncheck` and `trivy fs`, faster builds, and idiomatic Go maintainability.

### Decision 6: Pre-Seeded Sample Orders on Startup
- **Choice:** Seed 3–5 realistic orders (e.g., `ord-1001` owned by `cust-alice`, `ord-1002` owned by `cust-bob`, etc.) at startup (overridable/injectable in tests).
- **Why:** The brief defines only two endpoints (`GET` and `POST .../status`). Seeding lets anyone run the Docker container and immediately test `GET` + valid `POST` + `403` unauthorized `POST` without adding an unrequested `POST /orders` endpoint.

---

## 5. CI/CD Security Gate Architecture (Part 2)

```mermaid
flowchart TD
    Push["Push / Pull Request<br/>(.github/workflows/ci.yml)"] --> S1["Stage 1: Build & Test<br/>go build, go vet, go test -race -cover"]
    Push --> S2["Stage 2: SAST<br/>gosec (fail HIGH), staticcheck, golangci-lint"]
    Push --> S3["Stage 3: Dependency Scan<br/>govulncheck ./... & trivy fs"]
    Push --> S4["Stage 4: Secret Scan<br/>gitleaks (full git history)"]
    S1 --> S5["Stage 5 (Bonus): Container Build & Scan<br/>docker build & trivy image (fail HIGH/CRITICAL)"]
```

### Stage-to-Incident Mapping

| Stage | Tool(s) | Failure Threshold | Incident Prevented |
| :--- | :--- | :--- | :--- |
| **1. Build & Test** | `go build`, `go vet`, `go test -race -cover` | Any compile error, vet warning, test failure, or **data race** | Broken code & concurrent read/write races on busy evenings |
| **2. SAST** | `gosec`, `staticcheck`, `golangci-lint` | Any high-severity `gosec` finding or linter error | SQL injection, weak crypto, unhandled errors, unsafe patterns |
| **3. Dependency Scan** | `govulncheck ./...`, `trivy fs .` | Any reachable/known CVE (`HIGH`/`CRITICAL`) | Vulnerable third-party libraries shipping to production |
| **4. Secret Scan** | `gitleaks` | Any detected key/token in commit or history | Live API keys committed to public/shared repos |
| **5. Container Scan** | `docker build` + `trivy image` | Any `HIGH`/`CRITICAL` OS or Go binary CVE | Vulnerable base OS packages in deployed images |

### CI Hardening Practices
- **Least-Privilege Permissions:** Explicit `permissions: contents: read` at workflow/job level (never `write-all`).
- **Pinned Actions:** All third-party actions pinned to specific major/minor versions (or commit SHAs) to mitigate supply-chain tag hijacking.
- **No Silent Bypass:** No `continue-on-error: true` on security gates.

---

## 6. "The Gap No Scanner Covers" (Security Judgment)

Why would all 5 CI stages pass green even if Meera's bug were still in the code?
1. **SAST (`gosec`, `staticcheck`)** inspects AST/syntax patterns (e.g., string concatenation in `db.Query`, hardcoded credentials, `math/rand`). An omitted `if order.CustomerID != req.CustomerID`—or an inverted `==` vs `!=`—is syntactically valid Go.
2. **Dependency Scanners (`govulncheck`, `trivy fs`)** match `go.mod` versions against CVE databases. Business logic flaws in first-party handlers have no CVE entry.
3. **Secret Scanners (`gitleaks`)** match entropy and token regexes. Missing authorization checks contain no secrets.
4. **Container Scanners (`trivy image`)** scan OS packages and compiled Go module metadata inside the image—blind to runtime authorization logic.

**How We Close the Gap:**
1. **Authorization-Specific Regression Tests (Built):** Dedicated table-driven tests (`TestUpdateStatus_AuthorizationMatrix`) verifying mismatched `customer_id`, empty `customer_id`, missing field, and concurrent authorized-vs-unauthorized writes—run in Stage 1 on every push.
2. **Policy / Integration / DAST Gate (Next Step):** Add an ephemeral container smoke/DAST test job in CI (spin up `order-status-api` container, execute cross-tenant negative authz assertions via script or OpenAPI/Nuclei/ZAP check) and enforce minimum coverage thresholds on `internal/order` and `internal/api`.

---

## 7. Alignment with Judging Criteria & Interview Talking Points

| Judging Criterion | How This Design Demonstrates It |
| :--- | :--- |
| **Technical Correctness** | `sync.RWMutex` atomic check-and-update + value copies; `go test -race` stress tests; strict JSON validation (`MaxBytesReader`, `DisallowUnknownFields`); multi-stage non-root Docker; working 5-stage CI verified by real planted-vuln fail -> fix pass runs. |
| **Security Judgment** | Recognizes BOLA/IDOR (`OWASP API1:2023`) as the highest-impact risk; hides `customer_id` from `GET` responses and `403` bodies; clearly distinguishes body-level `customer_id` (spec compliance) from real token-based AuthN (production); explains why scanners miss logic bugs. |
| **High Agency** | Made and documented 6 explicit calls on underspecified details (storage, state machine, error codes, seeded data, stdlib router, authz-test closure) rather than stalling; added `healthz`, graceful shutdown, `trivy image`, and structured backlog of next-step improvements. |

### What We Would Add With More Time (Scoped Roadmap)
1. **Real Authentication Middleware:** Verify JWT (`sub` claim) or API gateway header and derive `customer_id` from verified context rather than request body.
2. **Persistent Storage + Audit Trail:** SQLite/Postgres `Store` implementation with append-only `order_audit_events` table recording `(order_id, actor, old_status, new_status, allowed/denied, timestamp)`.
3. **Observability & Resilience:** Rate limiting per IP/actor, OpenTelemetry tracing, Prometheus `/metrics`, and coverage gate (`>= 85%`) in CI.
4. **CD / Artifact Signing:** Push image to GHCR, generate SBOM (`syft`), sign image (`cosign`), and deploy to staging with automated post-deploy DAST authz checks.
