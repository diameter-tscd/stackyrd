
<div align="center">
  <img src=".github/assets/stackyrd-banner.png" alt="stackyrd" style="width: 100%; max-width: 700px;"/>
</div>
<div align="center">
  <img src="https://www.shieldcn.dev/github/license/diameter-tscd/stackyrd.svg?variant=secondary&size=xs" alt="License"/>
  <img src="https://shieldcn.dev/badge/Go-00ADD8.svg?logo=go&logoColor=fff&variant=branded&size=xs" alt="Go Version"/>
  <img src="https://www.shieldcn.dev/github/ci/diameter-tscd/stackyrd.svg?variant=secondary&size=xs" alt="Build Status"/>
  <img src="https://shieldcn.dev/github/diameter-tscd/stackyrd/ci.svg?variant=secondary&size=xs&logo=lu%3AShield&label=Security+scan&name=security.yml" alt="Security Status"/>
  <img src="https://www.shieldcn.dev/github/release/diameter-tscd/stackyrd.svg?size=xs&variant=secondary" alt="Release"/>
  <img src="https://www.shieldcn.dev/badge/Agent--friendly-AGENTS.md-D97757.svg?variant=secondary&size=xs" alt="Agents Friendly"/>
</div>
<br>

**stackyrd** is an open-source, modular service framework for Go. It provides a layered architecture with auto-discovered services, middleware, and infrastructure components - so you can focus on business logic while the framework handles wiring, observability, and lifecycle.

### Core Architecture

| Layer | What it does |
|-------|-------------|
| **Services** | Business logic modules auto-registered via `init()`, toggled via config |
| **Middleware** | Pluggable HTTP middleware chain (JWT, CORS, rate-limit, audit, security headers) |
| **Infrastructure** | Managed clients for Redis, PostgreSQL, Kafka, MongoDB, MinIO, Grafana - with async init and health checks |
| **TUI / Console** | Interactive terminal dashboard or console fallback |

### What you can build

- **Microservices** with standardized routing, config, and observability out of the box
- **Data pipelines** with Kafka, batch processing, and cron scheduling
- **Multi-tenant APIs** with per-tenant Postgres/MongoDB connection management

## Quick Start

### Installation & Run

```bash
# Clone the repository
git clone https://github.com/diameter-tscd/stackyrd.git
cd stackyrd

# Install dependencies
go mod download

# Run the application
go run cmd/app/main.go

# To run the CLI tools
./scripts/yrd      # Linux/macOS - auto-selects dist binary
.\scripts\yrd.cmd  # Windows

./scripts/yrd pkg        # package manager
./scripts/yrd service    # service generator
./scripts/yrd swagger    # swagger docs
./scripts/yrd docker     # docker builder
./scripts/yrd build      # compile app
./scripts/yrd doctor     # config/connectivity diagnostics
./scripts/yrd init       # rename project + onboarding
```

## Preview

![Console](.github/assets/console.png)

## Documentation

Guides and reference live in [docs_wiki/](docs_wiki/):

| Guide | Description |
|-------|-------------|
| [Getting Started](docs_wiki/GETTING_STARTED.md) | Install, run, configure; first service |
| [Architecture](docs_wiki/ARCHITECTURE.md) | Project layout, boot sequence, request flow |
| [Development Guide](docs_wiki/DEVELOPMENT.md) | Add services, middleware, infrastructure |
| [Security](docs_wiki/SECURITY.md) | Auth, CORS, rate limiting, secrets |
| [Troubleshooting](docs_wiki/TROUBLESHOOTING.md) | Common issues, health endpoints, tracing |

- **[Full Documentation](docs_wiki/)** - All guides and references
- **[Contributing Guide](CONTRIBUTING.md)** - Development workflow and guidelines

## License

Distributed under the Apache License Version 2.0. See `LICENSE` for full information.
