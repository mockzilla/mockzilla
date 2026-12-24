# App Configuration

App-level configuration for Mockzilla server.

## File Location

`resources/data/app.yml`

For portable mode, put `app.yml` at the root of the data dir. See [Portable Mode](../usage/portable.md).

For Docker, mount your custom config:
```yaml
volumes:
  - ./app.yml:/app/resources/data/app.yml:ro
```

## Configuration Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `title` | string | `Mockzilla` | App title displayed in UI |
| `port` | int | `2200` | Server port |
| `host` | string | - | Address to listen on. See [Listen address](../usage/portable.md#listen-address) |
| `baseURL` | string | - | Public base URL (e.g., `https://api.example.com`) |
| `internalURL` | string | - | Internal URL for service-to-service calls |
| `homeURL` | string | `/` | URL for the UI home page (see [HomeURL and root-mounted services](#homeurl-and-root-mounted-services) below) |
| `serviceURL` | string | `/.services` | URL for service endpoints in UI |
| `contextAreaPrefix` | string | `in-` | Prefix for context area replacements |
| `disableUI` | bool | `false` | Disable the web UI (`/`, `/.ui/*`, docs, file assets) entirely |
| `editor.theme` | string | `chrome` | Code editor theme in UI |
| `editor.fontSize` | int | `16` | Code editor font size |
| `extra` | map | `{}` | User-defined key-value config (accessible in services) |

## HomeURL and root-mounted services

`homeURL` defaults to `/`. The UI landing page, docs, and static
assets all live under that prefix.

When a service mounts at the root (empty service name, or an explicit
`mount: /` in its `config.yml`), `/` is needed for the service's
content. Mockzilla detects this at startup and **automatically
relocates the UI from `/` to `/.ui`** so the two don't collide:

```text
GET /              → root-mounted service (e.g. your index.json)
GET /.ui/          → UI landing page
GET /.services/    → internal API (unchanged)
GET /<unmatched>   → falls through to the root service
```

A log line at startup makes the move visible:

```
INFO Service requested root mount; relocating UI from / to /.ui
```

The `--ready-stamp` JSON output also reflects the new UI URL.

If you set `homeURL` to something other than `/` yourself, no
relocation happens.

If `disableUI: true` is set, the UI isn't registered at all, and the
root mount is available without any relocation step.

## History Configuration

Configure request/response history recording and the History Explorer UI.

```yaml
history:
  enabled: true
  url: /.history
  duration: 60m
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `history.enabled` | bool | `true` | Record history and serve its API and UI tab |
| `history.url` | string | `/.history` | URL prefix for history API endpoints |
| `history.disableURL` | bool | `false` | Hide the history API and UI tab, and keep recording |
| `history.duration` | duration | `60m` | How long to keep request history in memory; a service's `history.duration` overrides it |

Setting `enabled: false` hides the History tab from the UI, disables the history API endpoints and stops recording for every service that does not set its own `history.enabled` in its [service configuration](service.md).

Setting `disableURL: true` hides the tab and the endpoints only. Recording is unchanged.

The `ROUTER_HISTORY_ENABLED`, `ROUTER_HISTORY_DISABLE_URL` and `ROUTER_HISTORY_DURATION` environment variables override `history.enabled`, `history.disableURL` and `history.duration`.

## Replay Configuration

Configure replay recording defaults and the Replay Explorer UI.

```yaml
replay:
  enabled: true
  url: /.replay
  duration: 24h
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `replay.enabled` | bool | `true` | Record and serve replays, and serve the replay explorer API and UI tab |
| `replay.url` | string | `/.replay` | URL prefix for the replay explorer API |
| `replay.disableURL` | bool | `false` | Hide the replay explorer API and UI tab, and keep recording and serving replays |
| `replay.duration` | duration | `24h` | Default recording TTL; a service's `replay.duration` overrides it |

Setting `enabled: false` hides the Replay tab from the UI, disables the replay explorer API endpoints and stops recording and serving replays for every service that does not set its own `replay.enabled`. Where it is on, recording is activated per request (via the `X-Mockzilla-Replay` header or a service's `auto-replay`); see [Replay](../replay.md).

Setting `disableURL: true` hides the tab and the endpoints only. Replays are still recorded and served.

The `ROUTER_REPLAY_ENABLED`, `ROUTER_REPLAY_DISABLE_URL` and `ROUTER_REPLAY_DURATION` environment variables override `replay.enabled`, `replay.disableURL` and `replay.duration`.

## Basic Auth

Put the API Explorer behind HTTP Basic Auth: the UI, the services list, history and replay. The mock endpoints never ask for it.

```yaml
basicAuth:
  user: admin
  password: change-me
```

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `basicAuth.user` | string | - | User name |
| `basicAuth.password` | string | - | Password, compared as given |
| `basicAuth.passwordHash` | string | - | Lowercase hex SHA-256 of the password with no trailing newline (the first field of `printf %s 'secret' \| sha256sum`), so the password itself is not stored; used instead of `password` when both are set |

Auth is on only when `user` and one of the two passwords are set. Without it, the explorer answers anyone who can reach the server, and its history shows the requests other callers sent. To keep recording history without serving it, set `history.disableURL: true` and `replay.disableURL: true`.

The `MOCKZILLA_BASIC_AUTH_USER`, `MOCKZILLA_BASIC_AUTH_PASSWORD` and `MOCKZILLA_BASIC_AUTH_PASSWORD_HASH` environment variables override the three fields.

## Storage Configuration

Configure shared storage for features like history persistence across restarts.

```yaml
storage:
  type: redis
  redis:
    address: localhost:6379
    password: ""
    db: 0
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `storage.type` | string | `memory` | Storage type: `memory` or `redis` |
| `storage.strict` | bool | `false` | Refuse to start when the backend cannot be opened, instead of falling back to memory |
| `storage.install` | bool | `true` | Let the backend create or migrate its schema on start. When `false` it only checks that the schema is there |
| `storage.redis.address` | string | - | Redis address (host:port) |
| `storage.redis.password` | string | - | Redis password |
| `storage.redis.db` | int | `0` | Redis database number |

## Upstream Configuration

```yaml
upstream:
  allowPrivate: false
  allowHosts:
    - api.stripe.com
    - "*.example.com"
    - "api:8080"
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `upstream.allowPrivate` | bool | `false` | Allow upstream requests to loopback, private, shared (`100.64.0.0/10`), unspecified, multicast and broadcast addresses. Cloud metadata addresses are refused either way. See [Upstream address restrictions](../how-it-works.md#upstream-address-restrictions) |
| `upstream.allowHosts` | list of strings | empty | When not empty, upstream requests are sent only to hosts that match an entry. Empty means no host restriction. A listed host may be on a private address even when `allowPrivate` is off. See [Host patterns](#host-patterns) |

This is an app setting, not a service setting. Service configs are written by whoever writes the mocks. This is the server operator's policy.

### When to turn `allowPrivate` on

Rule of thumb: on when only you and your team can call the server, off when people you do not trust can.

Turn it on when only you or your team can call the server and the upstream is meant to be on a private address. Examples:

- your own API on localhost (`http://localhost:3000`)
- another docker-compose container (`http://api:8080`, a private `172.x` address)
- a Kubernetes service (`http://payments.staging.svc`, a `10.x` address)
- an internal staging API on a company network or VPN

Leave it off (the default) when people you do not trust can call the server, for example a shared or public instance. Every upstream is then expected to be a public API.

Cloud metadata addresses are refused either way, so turning it on never exposes instance credentials.

When only a few private hosts are needed, list them in `allowHosts` instead and keep `allowPrivate` off. For example `allowHosts: ["api:8080"]` for a docker-compose container, or `"payments.staging.svc"` for a Kubernetes service. Nothing else is then reachable, private or public.

### Host patterns

Each entry in `upstream.allowHosts` is a host, optionally with a port. No regular expressions, no CIDR ranges.

| Entry | Matches |
|-------|---------|
| `api.stripe.com` | that host, on any port |
| `api:8080` | that host, on port 8080 only |
| `*.example.com` | any subdomain at any depth (`a.example.com`, `a.b.example.com`), not `example.com` itself |
| `*.example.com:8443` | the same, on port 8443 only |
| `10.0.0.5`, `10.0.0.5:8080` | that IPv4 address |
| `[::1]:8080`, `::1` | that IPv6 address (brackets are needed with a port) |

- A URL without a port uses its scheme's default: 80 for `http`, 443 for `https`. So `api.stripe.com:443` matches `https://api.stripe.com`.
- Matching is case-insensitive and ignores a trailing dot.
- An IP entry matches only a URL that uses that literal address. It does not match a name that resolves to it.
- `*` is allowed only as a leading `*.`.

An entry that is empty, `*` alone, has a `*` anywhere else, includes a scheme or a path, or has a bad port stops startup with an error that names the entry.

With `APP_UPSTREAM_ALLOW_HOSTS` set to a comma-separated list (spaces around commas are ignored), the variable replaces the list from the file.

### Upgrading to 2.12.0

- Upstreams on a private address (localhost, a docker-compose container, a Kubernetes service, an internal network) are now refused by default. Set `upstream.allowPrivate: true` in `app.yml`, or `APP_UPSTREAM_ALLOW_PRIVATE=true`, to keep them working.
- The `X-Mockzilla-Upstream-Url` header no longer switches upstream on for a service that has none. It only replaces the URL of an upstream that is already configured. See [Overriding the upstream per request](../how-it-works.md#overriding-the-upstream-per-request).

## Environment Variables

Environment variables override file values. Boolean variables take `true` or `false`.

If a variable has a value that cannot be parsed, the engine logs an error naming the variable, without its value, and ignores it. The rest of `app.yml` and the other variables still apply.

A bad `REDIS_*` value stops Redis storage from opening instead, because skipping it could connect without TLS or to the wrong database. The engine then falls back to memory, or refuses to start when `storage.strict` is set.

| Variable | Overrides |
|----------|-----------|
| `APP_TITLE` | `title` |
| `APP_PORT` | `port` |
| `APP_HOST` | `host` |
| `APP_BASE_URL` | `baseURL` |
| `APP_INTERNAL_URL` | `internalURL` |
| `APP_HOME_URL` | `homeURL` |
| `APP_SERVICE_URL` | `serviceURL` |
| `APP_ASSETS_URL` | `assetsURL` |
| `APP_DISABLE_UI` | `disableUI` |
| `APP_UPSTREAM_ALLOW_HOSTS` | `upstream.allowHosts` (comma-separated, replaces the file's list) |
| `APP_UPSTREAM_ALLOW_PRIVATE` | `upstream.allowPrivate` |
| `ROUTER_HISTORY_ENABLED` | `history.enabled` |
| `ROUTER_HISTORY_DISABLE_URL` | `history.disableURL` |
| `ROUTER_HISTORY_DURATION` | `history.duration` |
| `ROUTER_REPLAY_ENABLED` | `replay.enabled` |
| `ROUTER_REPLAY_DISABLE_URL` | `replay.disableURL` |
| `ROUTER_REPLAY_DURATION` | `replay.duration` |
| `MOCKZILLA_BASIC_AUTH_USER` | `basicAuth.user` |
| `MOCKZILLA_BASIC_AUTH_PASSWORD` | `basicAuth.password` |
| `MOCKZILLA_BASIC_AUTH_PASSWORD_HASH` | `basicAuth.passwordHash` |
| `STORAGE_TYPE` | `storage.type` |
| `STORAGE_STRICT` | `storage.strict` |
| `STORAGE_INSTALL` | `storage.install` |
| `REDIS_HOST` | `storage.redis.host` |
| `REDIS_PORT` | `storage.redis.port` (default `6379`) |
| `REDIS_USERNAME` | `storage.redis.username` |
| `REDIS_PASSWORD` | `storage.redis.password` |
| `REDIS_DB` | `storage.redis.db` |
| `REDIS_TLS` | `storage.redis.tls` |

## Example

```yaml
title: My API Mock Server
port: 8080
baseURL: https://api.example.com
internalURL: http://localhost:2200
disableUI: false

history:
  duration: 60m

editor:
  theme: monokai
  fontSize: 14

storage:
  type: redis
  redis:
    address: redis:6379

extra:
  apiKey: "secret123"
  maxRetries: 3
```

## Accessing Config in Services

When using scaffolded services, access config via `ServiceParams`:

```go
func newService(params *api.ServiceParams) *service {
    baseURL := params.AppConfig.BaseURL
    apiKey := params.AppConfig.Extra["apiKey"].(string)
    return &service{params: params}
}
```

