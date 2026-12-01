# `order-status-api` — Swish Take-Home Task ("The Order That Changed Itself")

A concurrency-safe, ownership-enforced Go HTTP service (`order-status-api`) paired with a 5-stage GitHub Actions security CI/CD gate.

---

## Architecture & Design Docs

- [docs/PRD.md](docs/PRD.md) — Requirements & end-to-end milestone checklist
- [docs/HLD.md](docs/HLD.md) — High-level architecture, high-agency decisions, security judgment & interview talking points
- [docs/LLD.md](docs/LLD.md) — Detailed package design, locking protocol, validation rules & test matrix
- [docs/WRITEUP.md](docs/WRITEUP.md) — Security gate proof (*"Show Me It Bites"*), *"The Gap No Scanner Covers"*, AI review notes & future roadmap

---

## API Endpoints

| Method & Path | Description | AuthZ / Validation |
| :--- | :--- | :--- |
| `GET /orders/{id}` | Fetch order status & `updated_at` | Intentionally omits `customer_id` to prevent owner harvesting |
| `POST /orders/{id}/status` | Update order status | Enforces `order.CustomerID == req.CustomerID` (`403` on mismatch) + state machine (`409` on invalid transition) |
| `GET /healthz` | Liveness/readiness probe | Returns `200 {"status":"ok"}` (`503` while draining) |

### Pre-Seeded Orders (Local / Demo Startup)

| Order ID | Owner (`customer_id`) | Initial Status |
| :--- | :--- | :--- |
| `ord-1001` | `cust-alice` | `pending` |
| `ord-1002` | `cust-bob` | `confirmed` |
| `ord-1003` | `cust-alice` | `shipped` |
| `ord-1004` | `cust-carol` | `delivered` |

---

## Quickstart

### Run Locally (Go 1.23+ / 1.27.4)

```bash
go run ./cmd/order-status-api
```

Test ownership enforcement with `curl`:

```bash
# 1. Read order status (note: customer_id is not exposed)
curl -s http://localhost:8080/orders/ord-1001

# 2. Unauthorized update attempt -> 403 Forbidden (zero order details leaked)
curl -i -X POST http://localhost:8080/orders/ord-1001/status \
  -H "Content-Type: application/json" \
  -d '{"customer_id":"cust-attacker","status":"cancelled"}'

# 3. Authorized owner update -> 200 OK
curl -i -X POST http://localhost:8080/orders/ord-1001/status \
  -H "Content-Type: application/json" \
  -d '{"customer_id":"cust-alice","status":"confirmed"}'
```

### Run Tests (With Race Detector)

```bash
go build ./...
go vet ./...
go test -v -race -cover ./...
```

### Run via Docker

```bash
docker build -t order-status-api:local .
docker run --rm -p 8080:8080 order-status-api:local
```

---

## 5-Stage Security CI Gate (`.github/workflows/ci.yml`)

Runs automatically on every `push` and `pull_request` with minimal `permissions: contents: read`:
1. **Build & Test (`-race`):** `go build`, `go vet`, `go test -race -coverprofile=coverage.out ./...`
2. **SAST:** `golangci-lint` (`staticcheck`, `govet`, `errcheck`, `gosec`) + `gosec -severity high`
3. **Dependency Scan:** `govulncheck ./...` + `trivy fs` (`HIGH,CRITICAL`)
4. **Secret Scan:** `gitleaks` against full git history (`fetch-depth: 0`)
5. **Container Build, Smoke Test & Scan (Bonus):** `docker build`, live `/healthz` + `403` attacker + `200` owner HTTP assertions, and `trivy image` (`HIGH,CRITICAL`)
