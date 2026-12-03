SHELL := /bin/bash

.PHONY: up down demo test test-unit test-integration test-chaos test-frontend eval load lint vuln tokens clean

up:
	docker compose -f deploy/docker-compose.yml up -d --build

down:
	docker compose -f deploy/docker-compose.yml down

demo:
	bash scripts/demo/run_all.sh

test: test-unit test-frontend
	@echo "All offline unit, property, contract, and frontend checks passed."

test-unit:
	go test -race -count=1 ./...

test-integration:
	go test -tags=integration -race -count=1 ./test/integration/...

test-chaos:
	go test -race -count=1 ./test/chaos/...

test-frontend:
	cd web && npm ci && npm run build && npm test

eval:
	go run ./cmd/iq-eval

load:
	go run ./cmd/loadgen

lint:
	go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else echo "golangci-lint not installed, skipping"; fi
	cd web && npm run lint

vuln:
	@if command -v govulncheck >/dev/null 2>&1; then govulncheck ./...; else echo "govulncheck not installed, skipping"; fi

tokens:
	python3 scripts/track_tokens.py

clean:
	rm -rf bin tmp web/dist
