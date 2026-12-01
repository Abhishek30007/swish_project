# Product Requirements Document (PRD) — `order-status-api` & Security CI Gate

**Project:** Swish Take-Home Task ("The Order That Changed Itself")  
**Target Submission:** Tomorrow (1-day / ~8h working-day timebox)  
**Primary Goal:** Deliver a concurrency-safe, ownership-enforced Go HTTP service (`order-status-api`), a 5-stage security CI/CD gate (`.github/workflows/ci.yml`), live proof that the gate catches real vulnerabilities, and an interview-ready technical write-up.

---

## 1. Problem Statement & Business Context

1. **Broken Object Level Authorization (Meera's Incident):**  
   Customers saw their orders cancelled by other users. No crash occurred because the API processed valid syntax without verifying `order.CustomerID == request.CustomerID`.
2. **Missing CI/CD Security Gates (Arjun's Incidents):**  
   A live API key was committed publicly and a dependency with a known CVE reached production because the pipeline only checked whether code compiled.
3. **Core Insight ("The Gap No Scanner Covers"):**  
   Static scanners (`gosec`, `govulncheck`, `gitleaks`, `trivy`) catch syntax/pattern issues, CVEs, and secrets—**never business-logic authorization bugs**. Therefore, Part 1 (correctness & authz) and Part 2 (CI security gate) must be engineered together as one cohesive defense-in-depth system.

---

## 2. Scope & Key Product / Engineering Decisions

Because the brief intentionally leaves several details underspecified to test **high agency**, we lock in clear decisions here (detailed further in [HLD.md](file:///c:/Users/BIT/swish_project/docs/HLD.md) and [LLD.md](file:///c:/Users/BIT/swish_project/docs/LLD.md)):

| Area | Decision | Rationale |
| :--- | :--- | :--- |
| **Go Version & Router** | Go 1.22+ standard library `net/http` (`GET /orders/{id}`, `POST /orders/{id}/status`) | Zero external web framework bloat, smaller CVE surface, native path parameter `{id}` routing. |
| **Storage Layer** | Thread-safe in-memory store (`sync.RWMutex` + deep-copy returns) behind a `Store` interface | Deterministic under `go test -race`, zero CGo dependency in minimal Docker builds, easily swappable for SQLite/Postgres. |
| **Seeded Data vs Creation** | Pre-seed realistic sample orders on startup + clean constructor for tests | Brief specifies two endpoints (`GET` + `POST .../status`); seeding makes `curl`/Docker demos work immediately without inventing extra unrequested write surface. |
| **Ownership Model** | Strict `order.CustomerID == req.CustomerID` with non-empty validation; `403 Forbidden` on mismatch | Matches brief API contract exactly while explicitly documenting in HLD/Write-up why production requires authenticated identity (JWT `sub`) instead of trusting a raw JSON field. |
| **State Machine** | Explicit statuses (`pending`, `confirmed`, `shipped`, `delivered`, `cancelled`) with valid transitions (`409 Conflict` on invalid transitions, e.g. cancelling a `delivered` order) | Prevents nonsensical state corruption and demonstrates domain rigor beyond bare string overwriting. |
| **Error Hygiene** | Standardized JSON error envelope; never leak internal errors or current order owner/status on `403` | Prevents information disclosure to unauthorized callers. |
| **Containerization** | Multi-stage `Dockerfile` (`golang:1.23-alpine` builder -> `gcr.io/distroless/static-debian12:nonroot` or `alpine` non-root) | Minimal attack surface for `trivy image`, non-root execution, fast reproducible builds. |
| **CI Platform** | GitHub Actions (`.github/workflows/ci.yml`) with pinned actions & minimal `permissions` | Matches Arjun's team preference; includes all 4 core stages + bonus stage 5 (`trivy image`) + `golangci-lint`. |

---

## 3. End-to-End Execution Checklist (Action Items)

> **Rule:** Solve one milestone at a time. Check off items as they are verified (`- [x]`). Never edit `.go` or `.github/workflows/` before approving the corresponding step in `docs/plan.md`.

### Phase A — Architecture, Planning & Environment Setup
- [x] **Action 1: Set up Workspace Rules & Skills** (`AGENTS.md`, `.agents/skills/{plan-step,verify-go-ci,review-and-push}/SKILL.md`)
- [x] **Action 2: Capture Raw Spec & PRD** (`docs/spec.md`, `docs/PRD.md`)
- [x] **Action 3: Draft High-Level Design (`docs/HLD.md`)** — Architecture, API overview, all high-agency decisions, security judgment, judging-factor alignment, and interview talking points.
- [x] **Action 4: Draft Low-Level Design (`docs/LLD.md`)** — Package layout, structs/interfaces, locking protocol, validation rules, error table, test matrix, and CI job specs.
- [ ] **Action 5: Local Toolchain & Git Repo Setup**
  - [x] Initialize Git repository (`git init -b main`, `.gitignore`, pushed baseline docs/rules/skills on `feat/docs-and-workflow-setup` to `origin`; `main` to be set/merged via GitHub).
  - [x] Install/verify Go toolchain (`go1.27.4`), 64-bit `gcc` (`x86_64-w64-mingw32-gcc 16.2.0` for `go test -race`), and GitHub CLI (`gh 2.106.0`) locally.
  - [ ] Install/verify Docker Desktop locally (optional if container build/scan runs in GitHub Actions, needed for local `docker build` smoke test).
  - [x] Configure GitHub remote (`origin` -> `https://github.com/Abhishek30007/swish_project.git`).
- [x] **Action 6: Generate & Approve Milestone Plan (`docs/plan.md`)**
  - [x] Generate ordered milestones and Step 1 details in `docs/plan.md` via `plan-step`.
  - [x] User approval for Step 1 (`"Approved for Step 1"`).

### Phase B — Part 1: Build `order-status-api` (One Milestone at a Time)
- [x] **Action 7: Milestone 1 — Domain Model & Concurrency-Safe Store (`internal/order/`)**
  - [x] Define `Order`, `Status` enum & transition rules, typed domain errors (`ErrOrderNotFound`, `ErrUnauthorized`, `ErrInvalidInput`, `ErrInvalidStatus`, `ErrInvalidTransition`).
  - [x] Implement `MemoryStore` with `sync.RWMutex`, `context.Context` checks, value-copy isolation, and deterministic seeding.
  - [x] Write table-driven unit tests + high-concurrency `go test -race` stress tests (`96.5%` statement coverage).
  - [x] Verify with `verify-go-ci`, review, and push `feat/order-store` branch to GitHub.
- [x] **Action 8: Milestone 2 — HTTP API, Middleware & Binary Entrypoint (`internal/api/`, `cmd/order-status-api/`)**
  - [x] Implement `GET /orders/{id}`, `POST /orders/{id}/status`, and `GET /healthz`.
  - [x] Enforce strict JSON decoding (`MaxBytesReader`, `DisallowUnknownFields`, required fields), safe error mapping (`400`/`403`/`404`/`409`/`413`/`415`), request logging, panic recovery, and graceful shutdown.
  - [x] Write handler table-driven tests, authorization regression suite ("Meera's Bug" guard), and concurrent HTTP `httptest` + `-race` tests (`88.3%` statement coverage).
  - [x] Verify with `verify-go-ci`, review, and push `feat/http-api` branch to GitHub.

### Phase C — Part 2: Container & Security CI/CD Gate
- [x] **Action 9: Milestone 3 — Containerization (`Dockerfile`, `.dockerignore`)**
  - [x] Multi-stage static Go build (`golang:1.27.4-alpine` -> `gcr.io/distroless/static-debian12:nonroot`, `USER nonroot:nonroot`, `EXPOSE 8080`).
  - [x] Verify Linux static binary build (`CGO_ENABLED=0 GOOS=linux`, ~6.5 MB) and `go test -race ./...`; full `docker build` + `trivy image` smoke test executes in GitHub Actions Stage 5 (Docker Desktop not installed locally).
  - [x] Review and push `feat/dockerfile` branch to GitHub.
- [x] **Action 10: Milestone 4 — GitHub Actions 5-Stage Security Gate (`.github/workflows/ci.yml`)**
  - [x] Stage 1: Build, `go vet`, `go test -race -cover ./...`
  - [x] Stage 2: SAST (`gosec` failing on high severity + `staticcheck` / `golangci-lint`)
  - [x] Stage 3: Dependency scan (`govulncheck v1.10.0 ./...` + `trivy v0.77.0 fs`)
  - [x] Stage 4: Secret scan (`gitleaks v8.30.1` across full git history)
  - [x] Stage 5 (Bonus): `docker build` + live container authz smoke test + `trivy image` (fail on CRITICAL/HIGH CVEs)
  - [x] Push `feat/ci-pipeline` and verify all 5 stages pass green live on GitHub Actions ([Run #46716123852](https://github.com/Abhishek30007/swish_project/actions/runs/46716123852)).

### Phase D — Proof of Gate, Write-Up & Interview Readiness
- [ ] **Action 11: Milestone 5 — "Show Me It Bites" Controlled Vulnerability Demo**
  - [ ] On a dedicated branch/PR (e.g., `demo/prove-security-gate`), introduce one real planted vulnerability (e.g., a fake AWS/Stripe-format secret or a known-vulnerable dependency in `go.mod`, cleanly scoped and documented).
  - [ ] Push and capture the **failing CI run** URL/logs/screenshots showing the exact stage rejecting the unsafe commit.
  - [ ] Apply the real fix in a follow-up commit, push, and capture the **passing CI run** URL/logs/screenshots.
- [ ] **Action 12: Write-Up & Interview Package (`docs/WRITEUP.md` + `README.md`)**
  - [ ] Document setup, endpoints, and architecture clearly for teammates.
  - [ ] Document the "Show Me It Bites" evidence (failing + passing run links/screenshots, why the vulnerability is dangerous, which stage caught it, how it was fixed).
  - [ ] Document **"The Gap No Scanner Covers"** (missing/inverted `customer_id` check impact, why SAST/SCA/secret/image scanners stay green, and how authz tests + DAST/policy checks close the gap).
  - [ ] Include AI thought-process summary + 1–2 sentences on an AI mistake/catch during review + "What I'd add with more time".
- [ ] **Action 13: Final Pre-Submission Audit**
  - [ ] Test fresh `git clone` -> `go test -race ./...` -> `docker build`.
  - [ ] Confirm repo access (invite reviewers / package clean zip if needed) and review HLD talking points for tomorrow's interview.
