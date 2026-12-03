param(
    [ValidateSet("test", "test-unit", "test-chaos", "test-frontend", "eval", "load", "lint", "up", "down", "demo", "tokens")]
    [string]$Task = "test"
)

$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
Push-Location $RepoRoot

try {
    switch ($Task) {
        "test-unit" {
            go test -race -count=1 ./...
        }
        "test-chaos" {
            go test -race -count=1 ./test/chaos/...
        }
        "test-frontend" {
            Push-Location (Join-Path $RepoRoot "web")
            try {
                npm run build
                npm test
            } finally {
                Pop-Location
            }
        }
        "test" {
            go test -race -count=1 ./...
            Push-Location (Join-Path $RepoRoot "web")
            try {
                npm run build
                npm test
            } finally {
                Pop-Location
            }
        }
        "eval" {
            go run ./cmd/iq-eval
        }
        "load" {
            go run ./cmd/loadgen
        }
        "lint" {
            go vet ./...
            docker compose -f deploy/docker-compose.yml config -q
        }
        "up" {
            docker compose -f deploy/docker-compose.yml up -d --build
        }
        "down" {
            docker compose -f deploy/docker-compose.yml down
        }
        "demo" {
            & (Join-Path $RepoRoot "scripts\demo\run_all.ps1")
        }
        "tokens" {
            python scripts/track_tokens.py
        }
    }
} finally {
    Pop-Location
}
