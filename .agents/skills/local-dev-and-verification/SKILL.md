---
name: local-dev-and-verification
description: >-
  Guides local development, testing without Docker Desktop, Docker Compose stack operations,
  demo scripts S1-S7, load benchmarks, audit verification, and regenerating TOKEN_CONSUMPTION.md.
  Use when running test suites, validating Compose files, running benchmarks, or updating token reports.
---

# Local Development, Testing & Verification

Reference: `docs/PROJECT_SPECIFICATION.md` Sections 14, 16.2, 16.3.

## 1. Fast Offline Verification (No Docker Daemon Required)

```bash
go test -race -count=1 ./...
go test -fuzz=Fuzz -fuzztime=5s ./internal/transform ./internal/rules ./internal/iq
go run ./cmd/iq-eval
go run ./cmd/loadgen
docker compose -f deploy/docker-compose.yml config -q
cd web && npm ci && npm run build && npm test
```

## 2. Full Docker Compose Verification (When Docker Desktop is Running)

```bash
make up        # Starts all 15 services + seeds demo entity/rules/users
make demo      # Executes scenarios S1-S7
make test-int  # go test -tags=integration ./test/integration/...
make down
```

## 3. Token Consumption Accounting

Run `python scripts/track_tokens.py` (or `make tokens`) after major build phases or InvoiceIQ eval runs to update `TOKEN_CONSUMPTION.md` directly from observed Antigravity transcript logs and eval telemetry. Never fabricate or estimate unprinted numbers as observed counts.

## 4. Pre-Release Honesty Audit (Section 16.3)

Verify before publishing or pushing:
- Attribution says *"inspired by VivaSoft's published case study"*.
- 3M actual testimonial vs 10M capacity distinction is clear.
- Mock LHDN & synthetic data disclaimers are visible in `README.md` and UI footer.
- `docs/benchmarks.md` clearly separates our measured local benchmarks from published VivaSoft claims.
