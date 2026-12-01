---
name: plan-step
description: Breaks down docs/spec.md (alongside docs/HLD.md and docs/LLD.md) into small Go API, task, and CI milestones in docs/plan.md and pauses for user approval.
---

# Plan Step

1. Read `docs/spec.md`, `docs/PRD.md`, `docs/HLD.md`, and `docs/LLD.md`, and inspect the current Go repo structure.
2. Break the work into ordered, testable milestones in `docs/plan.md` (e.g., Step 1: Domain & Concurrency-Safe Store, Step 2: Go HTTP API & Ownership Enforcement, Step 3: Dockerfile & Container Smoke Check, Step 4: GitHub Actions Security CI Gate, Step 5: Security Gate Proof & Final Write-up).
3. For the **current milestone only**, list:
   - Exact files to create or modify
   - API routes/schemas, interfaces, or state transitions involved
   - Edge cases, concurrency/authorization invariants, and failure modes
   - Exact tests to add
4. **STOP and ask for approval** before writing any implementation code (`.go`, `Dockerfile`, or `.github/workflows/`).
