# Take-Home Task Specification — The Order That Changed Itself

> Source: Swish Internship Take-Home Brief (Nov 30, 2026)

## Problem Context
- **Customer Support Incident (Meera)**: Customers reported orders being cancelled without their action. Logs showed another account modified their order status; no crash or alert occurred because the system lacked per-customer ownership enforcement.
- **Platform & Security Incidents (Arjun)**: A live API key was previously committed publicly, and a dependency with a known CVE shipped to production because there was no automated security gate between compilation and deployment.

## Part 1 — `order-status-api` (Go HTTP Service)
1. **Two core endpoints**:
   - `GET /orders/{id}` — Returns an order's status by ID.
   - `POST /orders/{id}/status` — Updates an order's status. Request body includes `customer_id` (and the new status). The update MUST succeed **only if** `customer_id` owns the order; all other callers must be rejected.
2. **Concurrency-safe storage**:
   - In-memory store or embedded SQLite file (no full database layer required).
   - Concurrent reads and writes to the same order must not race.
   - `go test -race` must pass cleanly.
3. **Tests**:
   - Unit and integration tests covering happy path, ownership rejection, invalid inputs, and at least one test exercising concurrent access.
4. **Dockerfile**:
   - Containerizes `order-status-api`, builds cleanly in CI, and runs reliably.

## Part 2 — Security CI/CD Gate (`.github/workflows/ci.yml`)
Pipeline runs on every push (and pull request) and includes at least these stages:
1. **Build & Test**: Compile Go service and run tests with `-race`.
2. **Static Analysis (SAST)**: Run `gosec` or `staticcheck` (and fail build on high-severity findings).
3. **Dependency Scanning**: Run `govulncheck` or `trivy fs` against dependencies to catch known CVEs.
4. **Secret Scanning**: Run `gitleaks` to catch committed secrets or API keys.
5. **Container Image Scanning (Bonus)**: Run `trivy image` against the built Docker image for OS/package vulnerabilities.

## Required Proof & Write-Up Deliverables
1. **Repo Link**: Private GitHub repo (invited reviewers) or zip containing Go service, tests, `Dockerfile`, and `.github/workflows/ci.yml`.
2. **Prove the Gate Works ("Show me it bites")**:
   - Deliberately commit one real vulnerability (hardcoded API key, SQL injection if using SQL, or known-vulnerable dependency in `go.mod`).
   - Show CI catching it and failing (logs/screenshots/links).
   - Fix it properly and show CI passing.
   - Explain in write-up why the vulnerability is dangerous and which stage caught it.
3. **The Gap No Scanner Covers**:
   - Explain what happens if the `customer_id` ownership check is missing or inverted.
   - Explain why none of the 5 pipeline stages (SAST, dependency scan, secret scan, image scan) catch this authorization logic bug.
   - Explain what to add to close the gap (e.g., authorization-specific integration tests, dedicated authz/policy checks, or DAST).
4. **AI Reasoning & Review Note**:
   - Thought process / session summary showing investigation and reasoning.
   - 1–2 sentences on where an AI assistant got something wrong or would have without human review.
5. **High-Agency Enhancements (Optional / Noted)**:
   - What would be added with more time (linting, coverage thresholds, deploy stage, real auth middleware, audit logging).

## Judging Criteria (Weighted Roughly Evenly)
1. **Technical Correctness**: Fresh clone builds & runs, `go test -race` passes, ownership check enforced, planted vulnerability genuinely caught and genuinely fixed, maintainable Go & YAML.
2. **Security Judgment**: Reasoning about risk/impact beyond a checklist; treating the authorization check as seriously as scanner-caught bugs.
3. **High Agency**: Making and documenting sensible calls on underspecified points instead of stalling; going past the minimum where worthwhile; honest scoping of future work.
