# Engineering & Security Write-Up — *The Order That Changed Itself*

> **Service:** `order-status-api` (Go) | **Pipeline:** 5-Stage GitHub Actions Security Gate  
> **Companion Docs:** [HLD.md](HLD.md) | [LLD.md](LLD.md) | [PRD.md](PRD.md) | [README.md](../README.md)

---

## 1. Evidence That the Security Gate Works ("Show Me It Bites")

To prove the CI pipeline genuinely blocks unsafe code rather than merely passing happy-path builds, I ran a controlled vulnerability demonstration on branch **`demo/prove-security-gate`**:

### The Planted Vulnerability (Commit `7abc70f`)
- **What was committed:** Pinned `golang.org/x/text@v0.3.7` in `go.mod` and added a live call to `language.ParseAcceptLanguage(r.Header.Get("Accept-Language"))` inside `handleHealthz` (`internal/api/handler.go`).
- **Why it is dangerous:** `golang.org/x/text@v0.3.7` carries **`GO-2022-1059` (`CVE-2022-32149`)** — an algorithmic complexity Denial-of-Service vulnerability where a crafted `Accept-Language` header causes excessive CPU consumption in `language.ParseAcceptLanguage`. Because `handleHealthz` parses unauthenticated incoming request headers, any remote caller could degrade service availability.
- **Which stage caught it:** **Stage 3 (`3. Dependency Vulnerability Scan` -> `Run govulncheck`)** caught `GO-2022-1059` with an exact reachable call trace (`api.Server.handleHealthz -> language.ParseAcceptLanguage`) and failed the build, while Stage 1 (`Build & Test`) and Stage 4 (`gitleaks`) passed—proving compilation and unit tests alone would have shipped this vulnerability.
- **Failing CI Run:** [GitHub Actions Run #46717228737](https://github.com/Abhishek30007/swish_project/actions/runs/46717228737) (Failed job: [3. Dependency Vulnerability Scan](https://github.com/Abhishek30007/swish_project/actions/runs/46717228737/job/142892552141))

![Failing CI Run #46717228737 — Stage 3 govulncheck rejecting golang.org/x/text v0.3.7](./assets/ci-failing-run-46717228737.png)

Local `govulncheck` trace captured on the vulnerable commit:
```text
Vulnerability #1: GO-2022-1059
    Denial of service via crafted Accept-Language header in
    golang.org/x/text/language
  More info: https://pkg.go.dev/vuln/GO-2022-1059
  Module: golang.org/x/text
    Found in: golang.org/x/text@v0.3.7
    Fixed in: golang.org/x/text@v0.3.8
    Example traces found:
      #1: internal/api/handler.go:36:40: api.Server.handleHealthz calls language.ParseAcceptLanguage
```

### The Fix & Passing Run (Commit `95d0088`)
- **How it was fixed:** Removed the vulnerable `golang.org/x/text@v0.3.7` call from `internal/api/handler.go` and cleaned `go.mod` / `go.sum` (`go mod tidy`), restoring a zero-external-dependency Go standard library build.
- **Passing CI Run:** [GitHub Actions Run #46717678473](https://github.com/Abhishek30007/swish_project/actions/runs/46717678473) — all 5 stages (`Build & Test`, `SAST`, `Dependency Vulnerability Scan`, `Secret Scanning`, and `Container Build, Smoke Test & Trivy Scan`) **completed with `success`** (also confirmed on merged default branch [Run #46722103002](https://github.com/Abhishek30007/swish_project/actions/runs/46722103002)).

![Passing CI Run #46717678473 — All 5 Security Stages Green After Fix](./assets/ci-passing-run-46717678473.png)

---

## 2. "The Gap No Scanner Covers" (Meera's Bug)

### What Happens If the `customer_id` Check Is Missing or Inverted
- **Missing check:** Any customer can send `POST /orders/{id}/status` with `"status":"cancelled"` and cancel someone else's order (`OWASP API1:2023 — Broken Object Level Authorization / BOLA`). Requests return `200 OK`, no panic or crash occurs, and no alert fires—Meera's exact Monday-morning incident.
- **Inverted check (`o.CustomerID == actor` instead of `!=`):** Even worse in a subtle way: legitimate owners get `403 Forbidden`, while **every attacker** succeeds (`200 OK`).
- **Secondary reconnaissance risk we closed:** If `GET /orders/{id}` returned `customer_id`, an attacker could read the owner's ID from `GET` and replay it in `POST`. We intentionally omit `customer_id` from `GET /orders/{id}` and return a zero-leak `{"error":"forbidden: customer does not own this order"}` on `403`.

### Why None of the 5 Pipeline Scans Would Catch It
1. **SAST (`gosec`, `staticcheck`, `golangci-lint`)** inspects syntax and known unsafe APIs (SQL concatenation, missing server timeouts, weak crypto, unchecked errors). An omitted or inverted `if o.CustomerID != actor` comparison is 100% valid, idiomatic Go syntax.
2. **Dependency Scanners (`govulncheck`, `trivy fs`)** match third-party packages against CVE databases—first-party business-logic bugs have no CVE entries.
3. **Secret Scanners (`gitleaks`)** detect high-entropy strings and token prefixes, not authorization flaws.
4. **Container Scanners (`trivy image`)** scan OS packages and compiled Go module metadata inside the image, with zero visibility into runtime tenant-isolation semantics.

### What Closes the Gap
1. **Authorization-Specific Regression Tests (Implemented):**
   - `TestMemoryStore_UpdateStatus_Ownership` (covers owner, wrong customer, empty/whitespace `customer_id`, and malformed zero-owner records so empty never matches empty).
   - `TestPostOrderStatus_MeeraRegression` (attacker `POST` -> `403`, verifies zero owner/status leakage in body, verifies `GET` order remains unchanged).
   - `TestHTTP_ConcurrentUpdates` (concurrent mixed readers, owners, and attackers under `go test -race`).
2. **Container Runtime Negative AuthZ Smoke Check (Implemented in CI Stage 5):**
   - CI boots the built Docker container and asserts live HTTP `403` for `cust-attacker` and `200` for `cust-alice` before scanning/promoting the image.
3. **Production Hardening Next Step:** Bind `customer_id` from a verified authentication token (`JWT sub` claim in middleware) rather than trusting a mutable JSON body field.

---

## 3. Reasoning Process & AI Review Catches

### How I Worked Through the Problem
1. **Spec -> Architecture -> Blueprint -> Milestones:** Captured all brief requirements in `docs/spec.md` and `docs/PRD.md`, documented high-agency tradeoffs in `docs/HLD.md` and exact contracts/locking invariants in `docs/LLD.md`, then built one milestone at a time (`internal/order` -> `internal/api` + `cmd` -> `Dockerfile` -> `.github/workflows/ci.yml` -> live gate proof) with `go test -race` verified at every step.
2. **High-Agency Calls on Underspecified Points:** Chose Go 1.22+ stdlib `net/http` (zero external CVEs), `sync.RWMutex` + value-copy isolation over CGo SQLite (clean `-race` + distroless non-root image), explicit order state machine transitions (`409 Conflict` on invalid transitions), and hiding `customer_id` from `GET` and `403` responses.

### Real Issues Caught During Review & Verification
- **AI / Tooling Catch #1 (`.gitignore` glob masking `cmd/`):** When staging Step 2, an unanchored `order-status-api` entry in `.gitignore` matched the directory `cmd/order-status-api/`, silently hiding `cmd/order-status-api/main.go` from the first commit until inspecting `git commit` file counts caught it and anchored the ignore rule to `/order-status-api` (`a7e7f51`).
- **AI / Tooling Catch #2 (Stale Base Images & Action Versions):** Initial scaffolding used `golang:1.23-alpine`, `aquasecurity/trivy-action@0.36.0` (which returned 404 on `action.yml`), and `govulncheck@v1.1.4` (incompatible with Go 1.27). Checking live Docker Hub and GitHub releases led to pinning `golang:1.27.4-alpine`, invoking the official `trivy v0.77.0` release binary directly (reducing third-party action surface), and upgrading to `govulncheck@v1.10.0`.
- **AI / Tooling Catch #3 (Broken Machine-Local Paths in Docs):** Cross-repo review caught hardcoded local Windows paths (`C:\Users\BIT\swish_project\docs\...`) in `PRD.md`, `HLD.md`, `LLD.md`, and `plan.md` that would 404 on GitHub or teammate clones, and replaced them with portable repo-relative links.

---

## 4. What I Would Add With More Time

1. **Verified AuthN Middleware:** Replace request-body `customer_id` trust with JWT/mTLS authentication extracting a verified `sub` claim into `context.Context` (1-line swap at the service boundary).
2. **Persistent Store + Immutable Audit Log:** Implement the `order.Store` interface on SQLite/PostgreSQL with an append-only `order_audit_log` table recording every allowed and denied status-change attempt.
3. **CI Coverage & Workflow Linting:** Enforce a minimum coverage gate (e.g., `>= 85%`) in CI, add `actionlint` for `.github/workflows/*.yml`, and run a scheduled/PR DAST authz check against an ephemeral container.
4. **Gated Staging -> Production Deploy Stage:** Push signed container images (`cosign`) + SBOM (`syft`) to GHCR, deploy automatically to staging, run automated post-deploy negative-authz smoke checks, and gate production promotion on approval, backed by rate limiting and OpenTelemetry metrics/tracing.
