# stackyrd

**Language:** Go 1.27.5 — **Module:** `github.com/diameter-tscd/stackyrd`
**Purpose:** Modular service framework with auto-discovered services, middleware, and infrastructure.

## Quick Reference

```
go mod download         # Install deps
go run cmd/app/main.go  # Run (needs config.yaml in CWD)
go test ./...           # All tests
docker compose up       # Full dev stack (Redis, PG, Kafka, Mongo, Grafana, MinIO)
./scripts/yrd init # Create new project from template (non-project dir) + rename + onboarding menu
./scripts/yrd build # Build server binary (output: dist/stackyrd)
./scripts/yrd doctor # Check config, secrets, ports, and enabled backends
```

## Patterns

| Add | Where | Register via | Toggle in `config.yaml` |
|-----|-------|-------------|------------------------|
| Service | `internal/services/modules/{name}_service.go` | `init()` → `registry.RegisterService` | `services.{name}_service` |
| Middleware | `internal/middleware/{name}.go` | `init()` → `RegisterMiddleware` | `middleware.{name}` |
| Infrastructure | `pkg/infrastructure/{name}.go` | `init()` → `RegisterComponent` | _(managed by registry)_ |

**Interfaces:**
- `Service`: `Name()`, `WireName()`, `Enabled()`, `Endpoints()`, `RegisterRoutes(echo.Group)`, `Get()`
- `InfrastructureComponent`: `Name()`, `Close()`, `GetStatus()`
- `MiddlewareFactory`: `func(cfg, logger) (echo.MiddlewareFunc, error)`

**Naming:** `{name}_service.go`, `{name}.go` (infra), `{package}_test.go`

## Directory Layout

```
cmd/app/           # Entry point, CLI flags, bootstrap
config/            # Config structs (config.yaml is source of truth)
internal/
  middleware/      # HTTP middleware (auto-registered via init())
  server/          # HTTP server, health endpoints, graceful shutdown
  services/modules/ # Business logic services
pkg/
  assets/          # Embedded assets (banner.txt)
  interfaces/      # Service interface
  registry/        # Service factory registry, DI container
  infrastructure/  # Redis, PG, Mongo, Kafka, MinIO, Grafana, Cron, etc.
  logger/          # Structured logging
  response/        # API response helpers
  request/         # Request binding/validation
  tui/             # Terminal UI
  metrics/         # Prometheus
  cache/           # In-memory generic cache with TTL
  utils/           # System, HTTP, IO, image, broadcast
  websocket/       # WebSocket handler
scripts/           # Standalone CLI module (build/service/pkg/swagger/docker), independent go.mod
tests/             # Integration tests (mirrors src layout) — ONLY location for *_test.go files (CI-enforced; scripts/ module excepted)
docs/              # Auto-generated Swagger
docs_wiki/         # Hand-written docs (update README.md TOC when changed)
deployments/       # K8s manifests
```

## Config

`config.yaml` at repo root. Loaded from YAML with env overrides. Struct in `config/config.go` with typed sections: `App`, `Server`, `Services`, `Middleware`, `Auth`, `Redis`, `Kafka`, `Postgres`, `Mongo`, `Grafana`, `Minio`, `Cron`, `Encryption`.

**Never commit secrets in config.yaml** — use env vars in production.

## Boot Order

```
Infra async init → Dependencies → Middleware → AutoDiscoverServices
```

## Skills

Source of truth: `.agent/skills/<name>/SKILL.md` (Agent Skills spec: `name` matches dir, YAML frontmatter with `name` + `description`).

| Skill | Path | Use when |
|-------|------|----------|
| `stackyrd-dev` | `.agent/skills/stackyrd-dev/SKILL.md` | Go services, middleware, infra, config, tests |
| `stackyrd-cli-dev` | `.agent/skills/stackyrd-cli-dev/SKILL.md` | `scripts/yrd` CLI architecture, new subcommand |
| `scripts` | `.agent/skills/scripts/SKILL.md` | Specific subcommand reference (`BUILD/SERVICE/PKG/SWAGGER/DOCKER_SCRIPT.md`) |
| `stackyrd-docs-wiki` | `.agent/skills/stackyrd-docs-wiki/SKILL.md` | `docs_wiki/` updates |

Every other `*/skills` path in this repo is a symlink to `.agent/skills` so all CLIs discover the same files: `.agents/skills`, `.claude/skills`, `.codex/skills`, `.cursor/skills`, `.windsurf/skills`, `.gemini/skills`, `.github/skills` (Copilot/VSCode), `.opencode/skills`, `.cline/skills`, `.roo/skills`, `.vscode/skills`, `.kilo/skills` (gitignored local only). Edit only `.agent/skills/` — never edit through a symlink target copy. New skill = new dir under `.agent/skills/` with `SKILL.md`; it appears in all agents automatically.

## Never Commit

- `config.yaml` with real secrets
- `dist/` directory
- `.env` or credential files
