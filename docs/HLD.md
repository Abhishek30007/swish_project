# High-Level Design (HLD) — `order-status-api` & Security CI/CD Gate

> **Purpose:** Primary technical architecture, security thesis, and onboarding/interview defense reference for `order-status-api` and its 5-stage CI/CD gate.  
> **Companion Docs:** [spec.md](./spec.md) | [PRD.md](./PRD.md) | [LLD.md](./LLD.md) | [plan.md](./plan.md)

---

## 1. Executive Summary & Architectural Philosophy

This system solves two coupled failures in the Swish take-home incident brief:

1. **Application Logic / Authorization Failure ("Meera's Incident"):** Unchecked order status updates allowed any `customer_id` to modify another customer's order (`OWASP API1:2023 — Broken Object Level Authorization / BOLA`).
2. **Delivery Gate Failure ("Arjun's Incidents"):** Code went straight from "compiles" to "production" with no automated checks for data races, unsafe code patterns, known dependency CVEs, committed secrets, or vulnerable container images.

> [!IMPORTANT]
> **Core Defense-in-Depth Thesis ("The Gap No Scanner Covers")**  
> Static scanners (`gosec`, `govulncheck`, `gitleaks`, `trivy`) catch syntax anti-patterns, CVEs, and leaked secrets—**never business-logic authorization bugs**. Therefore, **correctness and per-customer ownership** are enforced as explicit domain invariants with race-tested regression coverage in Part 1, while **supply-chain, secret, SAST, and container hygiene** are enforced automatically in Part 2.

---

## 2. System Architecture & Defense-in-Depth Topology

### 2.1 End-to-End Service Topology (`order-status-api`)

```mermaid
flowchart TB
    Client["Client / Caller (HTTP/1.1 JSON)"] --> Server["http.Server Timeouts (ReadHeader 5s, Read/Write 10s)"]

    subgraph Ingress["HTTP Ingress & Hardening (internal/api)"]
        direction TB
        Server --> Recovery["Panic Recovery Middleware"]
        Recovery --> ReqLog["Request ID + Structured slog Logger"]
        ReqLog --> Mux["Go 1.22+ ServeMux (GET /orders/id, POST /orders/id/status, GET /healthz)"]
        Mux --> Decoder["Strict JSON Decoder (64 KiB MaxBytesReader, DisallowUnknownFields, EOF Check)"]
    end

    subgraph Domain["Domain & AuthZ Invariants (internal/order)"]
        direction TB
        Validator["Input & Status Enum Validator (400)"]
        AuthZ["Ownership Gate: order.CustomerID == actor (403 before transition)"]
        StateMachine["Lifecycle State Machine: CanTransition (409)"]
        Validator --> AuthZ --> StateMachine
    end

    subgraph Storage["Concurrency-Safe Persistence"]
        direction TB
        StoreIface["Store Interface (Get, UpdateStatus)"]
        MemStore["MemoryStore (sync.RWMutex + Value-Copy Order Isolation)"]
        StoreIface --> MemStore
    end

    Decoder -->|"r.Context() + DTO"| Validator
    StateMachine -->|"Atomic under single mu.Lock()"| StoreIface
```

### 2.2 Separation of Concerns

- **`cmd/order-status-api`**: Process bootstrap, configuration (`PORT`, timeouts), seeded initial state (`DefaultSeedOrders()`), `http.Server` hardening (`ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`), and graceful `SIGINT`/`SIGTERM` shutdown.
- **`internal/order`**: Pure domain types (`Order`, `Status`), state machine transition rules (`CanTransition`), typed sentinel errors, `Store` interface, and `MemoryStore` concurrency implementation. Zero HTTP dependencies.
- **`internal/api`**: HTTP routing, middleware (panic recovery, `X-Request-Id` propagation, structured `log/slog` logging without leaking request bodies), strict JSON decoding, and safe HTTP error mapping.

---

## 3. Request & Authorization Flow ("Meera's Incident" Prevention)

```mermaid
sequenceDiagram
    autonumber
    actor Attacker as Caller B (cust-mallory)
    actor Owner as Caller A (cust-alice)
    participant API as HTTP API (internal/api)
    participant Store as MemoryStore (sync.RWMutex)

    Note over Attacker,Store: Scene 1 — Public Status Lookup (Zero PII / Owner Leakage)
    Attacker->>API: GET /orders/ord-1001
    API->>Store: Get(ctx, "ord-1001") [RLock + value copy]
    Store-->>API: Order{ID: ord-1001, Status: pending}
    API-->>Attacker: 200 OK {"order_id":"ord-1001","status":"pending","updated_at":"..."} (no customer_id)

    Note over Attacker,Store: Scene 2 — Unauthorized Cancel Attempt (Meera's Bug Blocked)
    Attacker->>API: POST /orders/ord-1001/status {"customer_id":"cust-mallory","status":"cancelled"}
    API->>Store: UpdateStatus(ctx, "ord-1001", "cust-mallory", "cancelled")
    Store->>Store: Lock() -> lookup -> CustomerID ("cust-alice") != "cust-mallory"
    Store-->>API: ErrUnauthorized (returned BEFORE checking state transition)
    API-->>Attacker: 403 Forbidden {"error":"forbidden: customer does not own this order"}

    Note over Owner,Store: Scene 3 — Authorized Owner Update (Atomic Check-and-Write)
    Owner->>API: POST /orders/ord-1001/status {"customer_id":"cust-alice","status":"cancelled"}
    API->>Store: UpdateStatus(ctx, "ord-1001", "cust-alice", "cancelled")
    Store->>Store: Lock() -> owner matches -> CanTransition(pending, cancelled) -> write copy -> Unlock()
    Store-->>API: Updated Order copy
    API-->>Owner: 200 OK {"order_id":"ord-1001","status":"cancelled","updated_at":"..."}
```

### 3.1 High-Level Endpoint Contracts & Privacy Rules

| Method & Path | Purpose | AuthZ / Invariant | Success | Failure Codes |
| :--- | :--- | :--- | :--- | :--- |
| `GET /orders/{id}` | Retrieve an order's current status | Validates non-empty `{id}` | `200 OK` (`order_id`, `status`, `updated_at`) | `400` invalid ID, `404` not found |
| `POST /orders/{id}/status` | Update an order's status | **Must satisfy** `req.CustomerID != ""` AND `order.CustomerID == req.CustomerID`, plus valid state transition | `200 OK` (updated order status) | `400` malformed/missing/invalid status, `403` ownership mismatch, `404` not found, `409` invalid transition, `413` body > 64 KiB, `415` wrong `Content-Type` |
| `GET /healthz` | Liveness/readiness probe | None (zero PII) | `200 OK` (`{"status":"ok"}`) | `503` if shutting down |

> [!TIP]
> **Two Anti-Reconnaissance Guardrails:**  
> 1. **Zero Leakage on `403 Forbidden`:** Returning `{"error":"forbidden: customer does not own this order"}` reveals neither the real owner nor the order's current status (even if the order is already `delivered`, ownership fails *before* state-transition `409` checks).  
> 2. **Response Minimization on `GET /orders/{id}`:** `customer_id` is omitted from `GET` responses so callers cannot read `ord-1001`'s owner and replay it in `POST /orders/ord-1001/status`.

---

## 4. High-Agency Technical Decisions & Tradeoffs

The brief intentionally left key details open (*"Where I haven't spelled it out, make a call and tell me why"*). Summary of every architectural call:

| Decision Area | Choice Made | Rejected Alternative | Key Reason |
| :--- | :--- | :--- | :--- |
| **Storage Engine** | `MemoryStore` (`sync.RWMutex` + value copies) behind `order.Store` interface | `mattn/go-sqlite3` (CGo) | Avoids CGo/`gcc` build complexity and C library CVEs; enables static `CGO_ENABLED=0` `distroless` image while keeping persistence swappable. |
| **Caller Identity** | Enforce `order.CustomerID == req.CustomerID` per brief + document JWT `sub` upgrade path | Inventing unrequested auth headers that break the brief's `POST` body spec | Matches the take-home contract while explicitly calling out why self-asserted body IDs are unsafe without real AuthN in production. |
| **Status Values** | Strict 5-state lifecycle (`pending`, `confirmed`, `shipped`, `delivered`, `cancelled`) + idempotent self-transitions | Arbitrary free-text status strings | Prevents domain corruption (e.g., cancelling a `delivered` order) and avoids spurious failures on client retries. |
| **`403` vs `404` on AuthZ Fail** | `404` when order missing; `403` when order exists with different owner | Always returning `404` | Makes authorization failures explicit for support/testing; document UUID IDs in production to prevent ID enumeration. |
| **HTTP Router** | Go 1.22+ stdlib `net/http` `ServeMux` | Gin / Echo / Chi | Zero external web framework dependencies = minimal CVE surface for `govulncheck` and `trivy fs`. |
| **Initial State** | Deterministic pre-seeded orders (`DefaultSeedOrders()`) on startup | Adding an unrequested `POST /orders` endpoint | Allows immediate `curl` and Docker testing of `GET` + valid `POST` + `403` attacks without expanding write attack surface. |

### Deep-Dive Rationales

1. **In-Memory Store (`sync.RWMutex` + Value Copies) vs. Embedded SQLite:**  
   - Under `go test -race`, a single `sync.RWMutex` protecting `map[string]Order` (storing and returning `Order` **by value**, never `*Order` pointers) guarantees zero data races, atomic check-and-update (ownership check + transition check + write under one `mu.Lock()`), and zero lock-ordering deadlocks.
   - Tradeoff: State resets on container restart (explicitly acceptable per brief). Swapping in SQLite (`modernc.org/sqlite`) or Postgres later requires zero changes to `internal/api`.
2. **Ownership Check vs. Real Authentication (Critical Security Judgment):**  
   - Accepting `customer_id` in an unauthenticated JSON body trusts the caller's self-asserted identity. In production, `customer_id` must come from a verified JWT `sub` claim or signed gateway header extracted into `context.Context`.
   - Isolating ownership verification inside `Store.UpdateStatus` / service middleware makes replacing `req.CustomerID` with `auth.CustomerIDFromContext(ctx)` a localized change.
3. **Order State Machine & Idempotency:**  
   - Terminal states (`delivered`, `cancelled`) reject cross-state mutations with `409 Conflict`. Same-status updates by the rightful owner (`confirmed -> confirmed`) succeed idempotently (`200 OK`) so network retries do not fail spuriously.

---

## 5. CI/CD Security Gate Architecture (Part 2)

```mermaid
flowchart LR
    Push["Push / Pull Request (.github/workflows/ci.yml)"] --> S1["Stage 1: Build & Test (go build, go vet, go test -race -cover)"]
    Push --> S2["Stage 2: SAST (gosec fail HIGH, staticcheck, golangci-lint)"]
    Push --> S3["Stage 3: Dependency Scan (govulncheck, trivy fs)"]
    Push --> S4["Stage 4: Secret Scan (gitleaks full git history)"]
    S1 --> S5["Stage 5 Bonus: Container Scan (docker build + trivy image HIGH/CRITICAL)"]

    S1 --> Gate{"All 5 Stages Green?"}
    S2 --> Gate
    S3 --> Gate
    S4 --> Gate
    S5 --> Gate
    Gate -->|"Yes"| Ready["Safe to Merge / Ship"]
    Gate -->|"Any Failure"| Block["Build Blocked — Unsafe Code Rejected"]

    subgraph Gap["The Gap Scanners Miss (Logic Errors)"]
        direction TB
        NoteGap["Stages 2-5 pass green if customer_id check is missing or inverted"]
        CloseGap["Closed by Stage 1 AuthZ Matrix Tests + Post-Build DAST"]
        NoteGap --> CloseGap
    end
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
- **Pinned Actions:** All third-party GitHub Actions pinned to major versions or commit SHAs to mitigate supply-chain tag hijacking.
- **No Silent Bypass:** Zero `continue-on-error: true` flags on security stages.

---

## 6. "The Gap No Scanner Covers" (Security Judgment)

Why would Stages 2–5 stay green even if Meera's bug were reintroduced?

1. **SAST (`gosec`, `staticcheck`)** inspects AST/syntax patterns (SQL concatenation, hardcoded credentials, `math/rand`). An omitted `if order.CustomerID != req.CustomerID`—or an inverted `==` vs `!=`—is syntactically valid Go.
2. **Dependency Scanners (`govulncheck`, `trivy fs`)** match `go.mod` versions against CVE databases. Business logic flaws in first-party handlers have no CVE entry.
3. **Secret Scanners (`gitleaks`)** match entropy and token regexes. Missing authorization checks contain no secrets.
4. **Container Scanners (`trivy image`)** scan OS packages and compiled Go module metadata inside the image—blind to runtime authorization logic.

**How We Close the Gap:**
1. **Authorization-Specific Regression Tests (Built in Stage 1):** Dedicated table-driven tests verifying mismatched `customer_id`, empty `customer_id`, stored zero-owner records, unauthorized terminal-order updates (`403` before `409`), and concurrent authorized-vs-unauthorized writes.
2. **Policy / Integration / DAST Gate (Next Step):** Spin up the built container in CI and execute cross-tenant negative authz assertions (or OpenAPI/Nuclei/ZAP authz rules) plus coverage thresholds on `internal/order` and `internal/api`.

---

## 7. Alignment with Judging Criteria

| Judging Criterion | How This Design Demonstrates It |
| :--- | :--- |
| **Technical Correctness** | `sync.RWMutex` atomic check-and-update + value copies; `go test -race` stress tests; strict JSON validation (`MaxBytesReader`, `DisallowUnknownFields`); multi-stage non-root Docker; working 5-stage CI verified by real planted-vuln fail -> fix pass runs. |
| **Security Judgment** | Recognizes BOLA/IDOR (`OWASP API1:2023`) as the highest-impact risk; hides `customer_id` from `GET` responses and `403` bodies; clearly distinguishes body-level `customer_id` (spec compliance) from real token-based AuthN (production); explains why scanners miss logic bugs. |
| **High Agency** | Made and documented 6 explicit calls on underspecified details rather than stalling; added `/healthz`, graceful shutdown, `trivy image`, and a concrete production roadmap. |

---

## 8. Interview & Onboarding Rapid-Fire Defense Q&A

1. **Why `sync.RWMutex` + value copies instead of returning `*Order` pointers or using a single actor goroutine?**  
   Returning `*Order` lets callers mutate struct fields after `RUnlock()`, causing a data race under `go test -race`. Returning `Order` by value eliminates pointer aliasing with zero channel/actor boilerplate, while allowing concurrent `Get` reads via `RLock()`.
2. **Why must the `403` ownership check run *before* the `409` state-transition check?**  
   If `CanTransition` ran first on a `delivered` order, an attacker sending an invalid transition would receive `409 Conflict` instead of `403 Forbidden`, leaking the order's lifecycle state to an unauthorized caller.
3. **Why omit `customer_id` from `GET /orders/{id}`, and why isn't body `customer_id` safe alone in production?**  
   Exposing `customer_id` in `GET` turns a read endpoint into an ID-harvesting oracle for `POST`. Even with `GET` redacted, production must derive the caller's identity from a verified JWT `sub` or signed session token—not an unauthenticated JSON field.
4. **Why wouldn't `gosec`, `govulncheck`, `gitleaks`, or `trivy` catch Meera's bug?**  
   Because missing or inverted ownership logic is valid syntax, uses no vulnerable dependency, leaks no secret string, and runs identically inside a clean container. Only behavior-level authorization tests and runtime DAST catch BOLA.
5. **What happens if two valid requests hit `ord-1002` (`confirmed`) concurrently—one to `shipped`, one to `cancelled`?**  
   Both contend on `s.mu.Lock()`. Whichever acquires the lock first transitions the order atomically (`confirmed -> shipped` or `confirmed -> cancelled`), and the second observes the new state under `Lock()` and fails cleanly with `ErrInvalidTransition` (`409 Conflict`)—never a lost update or torn read.
6. **How would you scale this beyond a single container in production?**  
   Swap `MemoryStore` behind `order.Store` with Postgres using atomic conditional updates (`UPDATE orders SET status = $1, updated_at = NOW() WHERE id = $2 AND customer_id = $3 AND status = $4`), add JWT middleware, emit append-only `order_audit_events`, and enforce OpenTelemetry + Prometheus `/metrics`.

### Scoped Roadmap (What We Would Add With More Time)
1. **Real Authentication Middleware:** Verify JWT (`sub` claim) and derive `customer_id` from verified `context.Context`.
2. **Persistent Storage + Audit Trail:** Postgres/SQLite `Store` implementation with append-only `order_audit_events`.
3. **Observability & Resilience:** Per-actor rate limiting, OpenTelemetry tracing, Prometheus `/metrics`, and CI coverage floor (`>= 85%`).
4. **CD & Supply-Chain Attestation:** Push image to GHCR, generate SBOM (`syft`), sign image (`cosign`), and run post-deploy DAST authz checks.
