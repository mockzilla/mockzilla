# How It Works

This page explains the request flow through Mockzilla and how different features interact.

## Request Flow

When a request arrives at Mockzilla, it passes through a middleware chain:

```
Request → Config Override → Latency/Error → Replay Read → Replay Write ──→ Cache Read → Upstream ──────────→ Response
                                                ↓                               ↓            ↓ (if failed)
                                            (if hit)                        (if hit)    Custom MW → Handler → Cache Write
                                                ↓                               ↓                                  ↓
                                             Response                        Response ←────────────────────────────┘
```

### Middleware Chain

1. **Config Override Middleware** - Applies per-request config overrides from `X-Mockzilla-*` headers
2. **Latency & Error Middleware** - Simulates network latency and injects errors
3. **Replay Read Middleware** - Returns a recorded replay if the request matches (short-circuits)
4. **Replay Write Middleware** - Wraps downstream to capture and record responses for replay
5. **Cache Read Middleware** - Returns cached response if available (short-circuits)
6. **Upstream Middleware** - Forwards to real backend; returns response if successful (short-circuits)
7. **Custom Middleware** - Your service-specific middleware (compiled services only)
8. **Handler** - Generates mock response from OpenAPI spec
9. **Cache Write Middleware** - Stores response in cache for future requests

## Per-Request Config Overrides

Override service configuration for individual requests using HTTP headers.
This is useful for testing, debugging, or handling special cases without modifying the config file.

### Supported Request Headers

| Header | Values | Description |
|--------|--------|-------------|
| `X-Mockzilla-Cache-Requests` | `true` / `false` | Enable/disable request caching |
| `X-Mockzilla-Latency` | Duration (e.g., `100ms`, `1s`) | Override latency |
| `X-Mockzilla-Upstream-Url` | URL or empty string | Replace the upstream URL for this request, only when an upstream is already configured for it (empty disables upstream). See [Overriding the upstream per request](#overriding-the-upstream-per-request) |
| `X-Mockzilla-Replay` | `body:f1,f2;query:f3` or `f1,f2` (or empty) | Activate replay; optionally override match fields |

### Response Headers

Mockzilla adds headers to responses indicating how they were processed:

| Header | Values | Description |
|--------|--------|-------------|
| `X-Mockzilla-Source` | `generated`, `cache`, `upstream`, `replay` | Where the response came from |
| `X-Mockzilla-Duration` | Duration (e.g., `5.123ms`) | Total request processing time |

### Using Config Overrides in the UI

The web UI provides a **Config Overrides** accordion in the generator view. This allows you to override settings without writing curl commands:

1. Navigate to a service and select a resource
2. Expand the **Config Overrides** accordion
3. Check the box next to any setting you want to override:
   - **Upstream URL**: Enter a URL to send requests to instead of the configured upstream (needs an upstream already configured), or leave empty to disable upstream (forces mock response)
   - **Cache Requests**: Select `true` to enable caching or `false` to disable
   - **Latency**: Enter a duration like `100ms` or `2s`
4. Click refresh to send the request with your overrides

Only checked options are sent as headers. Unchecked options use the server's default configuration.

### curl Examples

```bash
# Disable caching for this request
curl -H "X-Mockzilla-Cache-Requests: false" http://localhost:2200/petstore/pets

# Add 500ms latency
curl -H "X-Mockzilla-Latency: 500ms" http://localhost:2200/petstore/pets

# Disable upstream proxy (force mock response)
curl -H "X-Mockzilla-Upstream-Url: " http://localhost:2200/petstore/pets

# Use a different upstream (only when the service or endpoint already has one)
curl -H "X-Mockzilla-Upstream-Url: https://api.example.com" http://localhost:2200/petstore/pets

# Combine multiple overrides
curl -H "X-Mockzilla-Latency: 200ms" -H "X-Mockzilla-Cache-Requests: true" http://localhost:2200/petstore/pets
```

### Case Insensitivity

Headers are case-insensitive. These are all equivalent:

- `x-mockzilla-cache-requests: false`
- `X-Mockzilla-Cache-Requests: false`
- `X-MOCKZILLA-CACHE-REQUESTS: false`

## Latency Simulation

Simulate real-world network conditions to test how your application handles delays.

### Fixed Latency

```yaml
# config.yml
latency: 100ms
```

Every request will be delayed by 100ms.

### Percentile-Based Latency

```yaml
# config.yml
latencies:
  p25: 10ms   # 25% of requests: 10ms
  p50: 50ms   # 25% of requests: 50ms  
  p90: 100ms  # 40% of requests: 100ms
  p99: 500ms  # 9% of requests: 500ms
  p100: 1s    # 1% of requests: 1s
```

This creates a realistic latency distribution where most requests are fast, but some experience higher latency.

## Error Injection

Test error handling by injecting HTTP errors at configurable rates.

```yaml
# config.yml
errors:
  p5: 500   # 5% return 500 Internal Server Error
  p10: 400  # 5% return 400 Bad Request (p10 - p5)
  p15: 429  # 5% return 429 Too Many Requests
```

Percentiles are cumulative - `p10: 400` means requests between p5 and p10 (5%) return 400.

**Flow:**

1. Request arrives
2. Random number generated (0-100)
3. If number ≤ 5 → return 500
4. If number ≤ 10 → return 400
5. If number ≤ 15 → return 429
6. Otherwise → proceed to next middleware

## Upstream Proxy

Forward requests to a real backend service.

```yaml
# config.yml
upstream:
  url: https://api.example.com
  timeout: 5s
```

### How It Works

1. Request arrives at Mockzilla
2. Upstream middleware forwards request to `https://api.example.com`
3. If successful -> return upstream response
4. If failed and status matches `fail-on` -> return upstream error directly
5. If failed otherwise -> proceed to mock handler (fallback)

By default, `400-499` (except `401`, `403`) are returned directly. This is configurable via `fail-on`,
which also supports response body matching to refine when to fail or fall through to the generator.
See [Service Config - Fail-On](config/service.md#fail-on) for details.

### Overriding the upstream per request

`X-Mockzilla-Upstream-Url` only works on a request that already has an upstream. The upstream for a request
is the matched endpoint's `upstream` if it has one, else the service-level `upstream`.

- Non-empty header, upstream configured: the header's URL replaces that upstream's URL for this request only.
  Its timeout and `fail-on` stay. Its `headers` are sent only when the new URL has the same host and port as the
  configured one, written the same way, and does not go from https to http. For another host, send the headers with
  the request. The UI does not forward `Authorization`. This works for endpoint-level upstreams too.
- Non-empty header, no upstream configured: ignored, as if the header were absent.
- Empty header: upstream is off for this request.

The shared config is never changed. The new URL is subject to the [upstream address restrictions](#upstream-address-restrictions).

### Upstream address restrictions

The address Mockzilla actually connects to is checked at connect time, so redirects and
host names that resolve to a blocked address are covered too. A refused address is logged as
`upstream address not allowed: <ip> (<reason>)` and the request falls back to the mock handler.

Always refused, with no option to turn it off. These are cloud metadata addresses
(logged as `upstream address not allowed: 169.254.169.254 (cloud metadata address)`):

- `169.254.0.0/16` and `fe80::/10` (link-local)
- `fd00:ec2::/32` (AWS instance services over IPv6)
- `100.100.100.200`

IPv4-mapped and similar IPv6 forms (such as `::ffff:169.254.169.254`) are matched as the IPv4 address.

Refused by default, unless `upstream.allowPrivate: true` is set in `app.yml` (or `APP_UPSTREAM_ALLOW_PRIVATE=true`,
which wins over the file): loopback (`127.0.0.0/8`, `::1`), private (`10.0.0.0/8`, `172.16.0.0/12`,
`192.168.0.0/16`, `fc00::/7`), shared (`100.64.0.0/10`), unspecified (`0.0.0.0/8`, `::`), multicast and broadcast.
The log line names the fix: `upstream address not allowed: 127.0.0.1 (private address; set upstream.allowPrivate: true to allow it)`.
Turn it on when only you or your team can call the server. See [when to turn it on](config/app.md#when-to-turn-allowprivate-on).

Proxy environment variables (`HTTP_PROXY` and friends) are honoured in both modes. The target of a proxied
request is checked before the request goes to the proxy, using a local lookup, with the same rules as above.
A name that only the proxy can resolve is not checked. The proxy address itself may be private.
It comes from the server's environment, so it is trusted.

#### Allowing only some hosts

`upstream.allowHosts` in `app.yml` (or `APP_UPSTREAM_ALLOW_HOSTS`, comma-separated, which replaces the file's list)
limits upstream requests to the hosts it lists. Empty means no host restriction. The entry syntax is in
[Host patterns](config/app.md#host-patterns).

When the list is not empty, a request goes out only if its URL host matches an entry. This covers service and
endpoint upstreams, the `X-Mockzilla-Upstream-Url` header, every redirect hop and requests sent through a proxy.
A refused request is logged as `upstream host not allowed: <host> (not in upstream.allowHosts)` and falls back to the
mock handler. Like an address refusal, it never matches `fail-on`.

A host that matches an entry may be on a private or loopback address even when `allowPrivate` is off, so
`allowHosts: ["api:8080"]` is the narrow alternative to `allowPrivate: true`. This holds for direct connections and for
proxied targets. Cloud metadata addresses are refused even when listed. A name that matches an entry but resolves to a
metadata address is refused too.

`X-Mockzilla-*` request headers are never forwarded upstream, even when listed in `X-Mockzilla-Upstream-Headers`.

## Response Caching

Cache GET request responses to improve performance and consistency.

```yaml
# config.yml
cache:
  requests: true
```

### How It Works

1. **Cache Read**: Before processing, check if response exists in cache
2. **Cache Write**: After generating response, store in cache

Cached responses are keyed by `METHOD:URL` and cleared periodically (configurable via `history.duration` in app settings).

### Cache Behavior

| Request | Cache State | Result |
|---------|-------------|--------|
| GET /pets | Empty | Generate response, cache it |
| GET /pets | Has entry | Return cached response |
| POST /pets | Any | Always generate new response |
| GET /pets/1 | Empty | Generate response, cache it |

## Request Validation

Requests can be validated against the OpenAPI specification at run time.

Validation checks:
- Required parameters
- Parameter types and formats
- Request body schema
- Content-Type headers

Invalid requests return `400 Bad Request` with validation details.

## Response Generation

When no cached or upstream response is available, Mockzilla generates a mock response:

1. **Find matching operation** in OpenAPI spec
2. **Select response** (prefer 200, then 2xx, then first defined)
3. **Generate response body** - values are resolved in this order:
   - Replace from request headers
   - Replace from path parameters
   - Replace from context files
   - Use schema `example` values
   - Generate based on schema `format` (email, uuid, date, etc.)
   - Generate based on schema primitive type (string, integer, etc.)
   - Fallback to default values

### Static Responses

Override generated responses with static files:

```
static/{service}/{path}/{method}/index.json
```

Example: `static/petstore/pets/get/index.json` overrides `GET /petstore/pets`

An optional `meta.json` in the same directory sets the status code and
headers: `{"status": 404, "headers": {"Content-Type": "application/problem+json"}}`.

### x-static-response Extension

Define static responses directly in your OpenAPI spec:

```yaml
paths:
  /pets:
    get:
      responses:
        '200':
          content:
            application/json:
              x-static-response: |
                [{"id": 1, "name": "Fluffy"}]
```

The same extension on a response header fixes that header's value:

```yaml
      responses:
        '201':
          headers:
            Location:
              schema: {type: string}
              x-static-response: /pets/42
```

A response without a body carries the marker on the response object:

```yaml
      responses:
        '204':
          x-static-response: true
```

## Replay

Record API responses and replay them on subsequent requests that match specific request fields. 
See [Replay](replay.md) for full documentation.

### How It Works

1. Request arrives with `X-Mockzilla-Replay` header (or hits an `auto-replay` endpoint)
2. Replay Read checks for a stored recording matching the request body fields
3. If found → return immediately with `X-Mockzilla-Source: replay`
4. If not found → Replay Write captures the downstream response and stores it for future matches

Replay sits before the cache in the middleware chain, so content-addressed replay lookups take priority over URL-based cache lookups.

## Combining Features

Features can be combined for realistic testing scenarios:

```yaml
# config.yml
latencies:
  p50: 50ms
  p99: 200ms

errors:
  p5: 500

upstream:
  url: https://api.example.com

cache:
  requests: true

replay:
  upstream-only: true
  endpoints:
    /search:
      POST:
        match:
          body:
            - query
```

This configuration:
1. Adds realistic latency distribution
2. Injects 5% server errors
3. Tries upstream first, falls back to mock
4. Caches successful GET responses
5. Records and replays upstream POST responses matched by request body fields
