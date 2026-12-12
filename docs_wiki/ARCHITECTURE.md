# Architecture

How stackyrd is organized, and what happens at boot and on each request.

The framework is built around three core concepts, all auto-discovered at boot and wired by the `registry` package:

1. **Services** – business logic, registered via `registry.RegisterService` or `RegisterServiceWithDeps`.
2. **Infrastructure** – redis, postgres, kafka, etc., installed in `pkg/infrastructure`.
3. **Middleware** – request/response interceptors registered in `internal/middleware`.

## Project Layout

| Directory | Purpose |
|-----------|---------|
| `cmd/app/` | Entry point: CLI flags, config loading, bootstrap |
| `config/` | Config structs; `config.yaml` at repo root is the source of truth |
| `internal/services/modules/` | Business logic services (one file per service) |
| `internal/middleware/` | HTTP middleware (one file per middleware) |
| `internal/server/` | HTTP server, health endpoints, graceful shutdown |
| `pkg/infrastructure/` | Redis, Postgres, Kafka, Mongo, MinIO, Grafana, MCP server, cron |
| `pkg/registry/` | Service factory registry + `Dependencies` DI container |
| `pkg/interfaces/` | The `Service` interface |
| `pkg/response/`, `pkg/request/` | JSON response helpers, request binding/validation |
| `pkg/tui/` | Terminal dashboard |
| `tests/` | Integration tests (mirrors source layout) |

## Boot Order

```
CLI flags (-c, -port, -env)
  → load & validate config
  → async infrastructure init (parallel health checks)
  → populate Dependencies, seal DI container
  → register middleware (sorted by order)
  → discover services, mount routes under /api/v1
  → start Echo server + config hot-reload watcher
  → graceful shutdown on SIGINT/SIGTERM
```

Each service ends up in one of three states after boot:

| State | Meaning |
|-------|---------|
| running | Enabled in config, factory succeeded, instance created |
| failed | Enabled in config but a required dependency is missing |
| disabled | Explicitly turned off in `config.yaml` |

## Request Flow

```mermaid
flowchart LR
    A[Client] --> B[Middleware chain]
    B --> C[Service handler]
    C --> D[JSON response]
```

Every JSON response carries a `correlation_id`; errors additionally carry `error.details.trace`. See TROUBLESHOOTING.md for tracing an exception end to end.

Core APIs are kept minimal; see DEVELOPMENT.md for extension patterns.
