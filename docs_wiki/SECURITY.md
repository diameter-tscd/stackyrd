# Security Guide

## Middleware Flags

Enable in `config.yaml`:

| Flag | Purpose |
|------|---------|
| `security` | HTTP security headers |
| `apikey` | API-key auth. Active automatically when `auth.type: apikey` |
| `cors` | Cross-origin requests |
| `jwt` | JWT auth (`golang-jwt/jwt/v5`, `HS256`) |
| `ratelimit` | Request rate limiting (Redis) |
| `permission_check` | Block DELETE by default |

## API Key Auth

Set `auth.type: apikey` and provide the secret via env:

```yaml
auth:
  type: apikey
  secret: "${AUTH_SECRET}"
```

Clients send `Authorization: Bearer <secret>` or `X-Api-Key: <secret>`. Comparison is SHA-256 + constant-time. Exempt paths: `/health`, `/health/*`, `/livez`, `/readyz`, the configured MCP endpoint, `swagger.base_path` when `swagger.enabled` is true, and CORS `OPTIONS`. An empty secret fails closed (`503 AUTH_MISCONFIGURED`) instead of leaving routes open.

## JWT Auth

```yaml
auth:
  type: jwt
  secret: "${AUTH_SECRET}"
```

JWT middleware only activates when `auth.type: jwt`.

## CORS

Default allows all origins without credentials. Production example:

```go
cfg := middleware.CORSConfig{
    AllowOrigins: []string{"https://app.example.com"},
    AllowMethods: []string{"GET", "POST", "PUT", "DELETE"},
    AllowHeaders: []string{"Origin", "Content-Type", "Accept", "Authorization"},
    AllowCredentials: true,
}
```

Wildcard `*` never accompanies `Access-Control-Allow-Credentials: true`.

## Input Validation

Use `request.Bind(c, &req)` to bind and validate. Map fields to structs instead of raw map access.

## Secrets

Never hardcode. Use env vars:

```bash
export AUTH_SECRET="..."
```

Secret-bearing config fields (`auth.secret`, `mcp.token`, DB/cache passwords, MinIO keys, Grafana credentials, `webhook.secret`, `encryption.key`) are tagged `json:"-"`, so `GET /api/v1/config` never serializes them and also returns `secrets_redacted: true`.

## Encryption

`encryption.enabled: true` with AES-256-GCM. `encryption.key` is stretched via SHA-256; empty = random in-memory key (ephemeral).

## Rate Limiting

Fails open on Redis outage; tune for your deployment.

## Production Checklist

- Use HTTPS, non-root Docker user
- Restrict `/health`, `/livez`, `/readyz`, and `/health/dependencies` to internal networks
- Set `auth.type: apikey` (or `jwt`) and a non-empty secret; unauthenticated `/api/v1/config` is rejected
- Point liveness at `/livez` and readiness at `/readyz` (not `/health`)
- Enable `security`, `ratelimit`, `permission_check`
