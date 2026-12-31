<img align="right" src="https://images.luminyra.dev/luminyra/github/quay/logo-v5.webp" alt="A coral paper ribbon folding as it passes through a stone arch." width="96" height="96">

# quay

A gRPC-first API gateway assembled from the [Luminyra](https://github.com/luminyra) libraries. One binary and one TOML file give you:

- reverse proxying of gRPC, HTTP, WebSocket and Server-Sent Events with load balancing, health checks, outlier ejection and retries ([lane](https://github.com/luminyra/lane));
- HTTP/JSON and gRPC-Web in front of gRPC services, from their `google.api.http` annotations, with no code generation;
- JWT, API key (listed in the file or looked up in the service that issues them), HMAC and mutual TLS authentication, with a verified identity passed to backends;
- rate limits (per replica or shared between them), concurrency caps, circuit breakers, response caching and CORS per route;
- minimum client versions: apps that are too old are told to upgrade, with 426 or a gRPC status, before any backend sees them ([Client versions](#client-versions));
- gradual rollouts: canary releases by weight, kept per user, organization or session that quay authenticated, and canary rules by role, organization, auth method, platform or header ([Gradual rollout](#gradual-rollout));
- TLS termination with SNI and certificate reload or ACME, and mTLS to backends;
- TCP forwarding for what is not HTTP;
- its own errors in the client's language, for HTTP and gRPC, by `Accept-Language`;
- discovery by DNS, Consul or Kubernetes EndpointSlices;
- hot reload, graceful shutdown, zero-downtime binary upgrade, metrics and tracing;
- a control plane, `quay control`, that keeps the providers, client policies, clusters, routes and site sets of a fleet of gateways in PostgreSQL, lets people edit them in a web console, over its API or with `quay ctl`, and publishes them as numbered revisions that every gateway follows, reports on and can be rolled back from ([Control plane](#control-plane)).

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/quay/cover-v4.webp" alt="A lighthouse guides a paper boat." width="640"></p>

## Status

Before 1.0, the configuration format and the admin API may still change. Install the binary with:

```sh
go install github.com/luminyra/quay/cmd/quay@latest
```

## Quickstart

<p align="center"><a href="https://images.luminyra.dev/luminyra/github/quay/demo-v4.webp"><img src="https://images.luminyra.dev/luminyra/github/quay/demo-v4.webp" alt="quay extracts hello from the HTTP path /v1/echo/hello and passes it to Echo.Say." width="760"></a></p>

In two terminals, from the `quay` directory:

```sh
go run ./examples/backend                      # a gRPC service on 127.0.0.1:50051
go run ./cmd/quay -config examples/quay.toml   # quay on 127.0.0.1:8080
```

Start the backend first. A backend that fails its first health check gets traffic again after two successful checks, 4 seconds with the example's settings.

Then:

```sh
# HTTP/JSON, transcoded to gRPC
curl localhost:8080/v1/echo/hello
curl localhost:8080/v1/echo -H 'Content-Type: application/json' -d '{"text":"posted"}'
curl -N localhost:8080/v1/count/3              # a server stream, one JSON object per line

# the route allows 10 requests at once and 5 a second per client, then answers 429
for i in $(seq 14); do curl -s -o /dev/null -w '%{http_code} ' localhost:8080/v1/echo/x; done; echo

# native gRPC needs an API key; without one the status is 16, UNAUTHENTICATED
curl -si --http2-prior-knowledge -X POST localhost:8080/test.v1.Echo/Say -H 'Content-Type: application/grpc'

# the admin address
curl localhost:9901/readyz
curl localhost:9901/status
curl localhost:9901/metrics
```

`examples/quay.toml` contains a demo API key that is public knowledge. Make your own with `quay apikey`.

The [Go control-plane SDK](sdk/README.md) supports administrative automation and gateway synchronization.

## Commands

| Command | Does |
| --- | --- |
| `quay -config quay.toml` | serves |
| `quay check -config quay.toml` | validates the file and loads the certificates, keys and descriptor sets it names, without serving or contacting anything; exit status 2 on error |
| `quay apikey -prefix name` | prints a new API key, shown once, and its record for the configuration |
| `quay apikey -role publisher -name ci` | prints a new [control plane](#control-plane) key and its record |
| `quay control -config control.toml` | serves the [control plane](#control-plane) |
| `quay ctl <command>` | drives a control plane from the command line, see [quay ctl](#quay-ctl) |
| `quay version` | prints the version |

## Configuration

The file is [TOML](https://toml.io). Durations are strings such as `"500ms"`, `"5s"` or `"2m"`. Decoding is strict: an unknown key, an unknown plugin and a route without an `auth` plugin are all errors, and every problem is reported at once with its field, such as `routes[2].plugins.auth.providers[0]`.

`${NAME}` in the file is replaced from the environment, which is the way to keep secrets out of it. `QUAY_CONFIG` names the file when `-config` does not. Some settings can also be overridden by `QUAY_` variables; `quay -h` lists them, for example `QUAY_LOG_LEVEL` and `QUAY_ADMIN_ADDRESS`.

### Top level

| Key | Reload | Meaning |
| --- | --- | --- |
| `listeners` | partial | public addresses and [HTTP sites](#http-sites), at least one listener |
| `site_sets` | yes | named HTTP rules and body limits |
| `admin` | restart | administration address |
| `log.level` | yes | `debug`, `info` (default), `warn`, `error` |
| `log.format` | restart | `json` (default) or `text` |
| `access_log.disabled` | restart | turns the request log off |
| `access_log.refused_per_second` | restart | lines a second for refused requests, 4xx and 503, 10 by default, after a burst of ten times as many; the others are counted in one line a minute, so that nobody outside fills the disk. `0` logs them all. Metrics count every request |
| `telemetry` | restart | tracing and metrics |
| `lifecycle` | restart | startup and shutdown times |
| `upgrade` | restart | binary upgrade on `SIGUSR2` |
| `trusted_proxies` | yes | addresses or CIDRs whose `X-Forwarded-For` names the client |
| `limits` | yes | what clients may do at the gateway as a whole, see [Limits](#limits) |
| `load_shedding.cpu_threshold` | restart | above 0, at most 1: shed requests with 503 when the process runs short of CPU |
| `i18n.default_language`, `i18n.directory` | yes | the language of quay's [error messages](#error-messages) |
| `discovery` | yes | named sources of endpoints |
| `registration` | restart | list this gateway in [Consul](#registration) |
| `shared_store` | restart | where the counters of shared rate limits live |
| `auth.providers` | yes | named ways to authenticate |
| `auth.identity` | yes | `secret` or `secret_file` (base64 of 32 bytes or more, the file read again on each reload): signs the [identity headers](#identity-headers) |
| `client_policies` | yes | named sets of [client versions](#client-versions) that may call |
| `clusters` | yes | backends |
| `routes` | yes | which requests go where, under which policies |
| `control` | restart | take `auth.providers`, `client_policies`, `clusters`, `routes` and `site_sets` from a [control plane](#control-plane) instead |

A change to a `restart` section is logged and held until the next start or binary upgrade. Other changes in the same revision can still apply. See `GET /status` for the effective changes and outstanding restart fields.

Listeners are matched by name. Existing HTTP listeners reload `sites`, `site_set` and `max_body_bytes`. File-based TLS listeners reload certificate paths, the SNI list and the polling interval for subsequent handshakes. Changing an existing address, protocol, TLS policy, ACME settings, TCP target, connection limits or timeouts requires a restart.

You can add and remove named HTTP and TCP listeners unless binary upgrade or Consul registration is enabled. New addresses must be free. A failed bind rejects the update and releases newly bound ports. Removed listeners stop accepting and drain within `lifecycle.shutdown_timeout`. To move traffic live, add a new name and address, switch clients, then remove the old listener.

Changing discovery sources or trusted proxies rebuilds the upstream connection pools. Forwarding headers are evaluated per request and connection limits use the trust rules at accept time.

### listeners

| Key | Default | Meaning |
| --- | --- | --- |
| `name`, `address` | required | a name and `host:port` |
| `tcp` | none | forward connections to a cluster instead of serving HTTP, see [TCP](#tcp-listeners) |
| `tls` | none | terminate TLS; without it the listener speaks HTTP/1.1 and h2c |
| `read_header_timeout` | `10s` | time to read request headers |
| `idle_timeout` | `2m` | keep-alive idle time |
| `max_header_bytes` | 1 MiB | |
| `max_body_bytes` | 0 (unlimited) | HTTP request body limit in bytes. Oversized bodies receive 413. With a limit, unknown-length requests are buffered in memory before dispatch. |
| `sites` | none | ordered HTTP rules evaluated before gateway routes |
| `site_set` | none | name of a [managed set](#managed-http-sites), exclusive with inline rules and body limit |
| `max_connections` | none | open connections; one beyond it is closed at once |
| `max_connections_per_ip` | none | those of one peer that is not in `trusted_proxies`: an IPv4 address or an IPv6 /64, of which a /56 has three times as many |

There is no server read or write timeout, which would cut streams; routes have their own limits. A body that nobody waits for has one: once a request is answered, its client has 2 seconds to send the rest before the connection is closed, so that a refused request does not hold one. A proxy of `trusted_proxies` on this machine that left, or did not send the rest, has its connection reset, which leaves no port taken. A client that did send its body keeps the connection. A body of at most 16 KiB with a `Content-Length` is read before the backend is asked, for 30 seconds at most, after which the answer is 408. Larger bodies, those of unknown length and those of gRPC pass on as they come, for as long as the route allows; over HTTP/1, a client that sends nothing more of one for `limits.body_idle_timeout` is disconnected. That says nothing about answers: a stream may be silent for as long as it likes, and a slow upload may go on.

### Limits

```toml
[limits]
max_requests = 4000                    # requests and streams in progress; beyond it 503
max_requests_per_ip = 400              # those of one client; beyond it 429
per_ip = { rate = 200, burst = 2000 }  # how often one client may ask; beyond it 429
body_idle_timeout = "1m"               # how long a client may send nothing of a body; the default, and "-1s" turns it off
```

The first three are off by default, and reload; `body_idle_timeout` takes effect at the start. They hold for every request, whatever its route and before one is looked for, so that paths without a route count too; the limits of a route apply besides. A WebSocket or another stream counts for as long as it is open. A client is the address that `trusted_proxies` report, an IPv4 address or an IPv6 /64, and a /56 has three times as much. Leave room for the people behind the one address of a company or a carrier, and for web pages: opening one may ask for some hundred files at once. `quay_limits_refusals_total` counts what was refused here.

Behind a proxy on the same machine, count ports: a connection takes one at each end that opens it, and keeps it for a while after it ends, 30 seconds on macOS, which has 16,384, and 60 on Linux, which has 28,232.

`tls`:

| Key | Default | Meaning |
| --- | --- | --- |
| `cert_file`, `key_file` | | the default certificate (PEM) |
| `certificates` | | further `{cert_file, key_file}` pairs, chosen by SNI |
| `acme` | | obtain certificates instead, see [ACME](#acme) |
| `reload_interval` | `10s` | how often the files are checked; new certificates apply to new connections |
| `expiry_warning` | `720h` | warn this long before a certificate expires |
| `client_ca_file` | | verify client certificates against these authorities |
| `client_auth` | `require` | with `client_ca_file`: `require` or `optional` |
| `min_version` | `"1.2"` | `"1.2"` or `"1.3"` |

#### ACME

```toml
[[listeners]]
name = "public"
address = ":443"
tls.acme.domains = ["api.example.com"]
tls.acme.cache_dir = "/var/lib/quay/acme"   # keep it between restarts
tls.acme.accept_tos = true                  # you agree to the authority's terms
tls.acme.email = "ops@example.com"          # optional
```

Certificates are requested at the first handshake for a domain and renewed before they expire, from Let's Encrypt unless `directory_url` names another authority. quay answers the TLS-ALPN-01 challenge, so the authority must reach this listener on port 443 of each domain. There are no wildcard names, and `acme` excludes certificate files and client certificates. Replicas need a shared `cache_dir`, or each requests its own certificates, which authorities limit.

#### HTTP sites

```toml
[[listeners]]
name = "web"
address = ":8080"
max_body_bytes = 16777216

[[listeners.sites]]
host = "app.example.com"
path = "^/api(/|$)"
action = "gateway"

[[listeners.sites]]
host = "app.example.com"
action = "static"
root = "/srv/web/current"
spa = true
```

The first matching rule wins. Hosts match exactly ignoring case and port.
Anchor path regular expressions explicitly. Omitted fields match any host or path.
When sites are configured, unmatched requests and `deny` rules return 404.
Only `gateway` enters the gateway routes and their authentication plugins.
It can set the host with `target` and prepend a path with `prefix`.
A site can require an exact HTTP `method` and use `max_body_bytes` to tighten
the listener limit. A `deny` can set a 4xx or 5xx `status` (default 404).
A `redirect` sends a 302 to `target` by default. Set `status` to 301, 302,
303, 307 or 308. With `append_path = true`, use an origin without a trailing
slash or omit the target for a local redirect. This preserves the escaped
path and query. Set `strip` to remove a leading path prefix before appending. Use `trim_slash` to remove the final slash on non-root paths
and `drop_query` to discard the query. A `local_proxy` requires loopback
addresses for both the listener and its destination.

For static sites, `strip` removes the mount prefix before file lookup.
Use `directory_index = true` to serve index.html inside directories.
A relative `fallback` file serves missing non-asset paths with 200, while
`not_found` provides an HTML error page with 404 when no fallback applies.
Static sites serve GET and HEAD from an absolute root. With `spa = true`,
missing paths fall back to index.html except under /assets/. Use versioned
filenames under /assets/ because these files are cached for one year.

#### Managed HTTP sites

A node opts in to a set by name in its local file.

```toml
[[listeners]]
name = "public"
address = ":8080"
site_set = "edge"
```

Add this resource to the control plane draft alongside the routes and clusters, then publish. Without a control plane the same table goes in the local file.

```toml
[[site_sets]]
name = "edge"
max_body_bytes = 16777216
sites = [{action = "deny", path = "^/private(/|$)"}, {action = "gateway"}]
```

A missing set returns 404, including after deletion or rollback. Sets support `gateway`, `deny` and `redirect`. Keep `static` and `local_proxy` inline on the node. Upgrade the control plane and all nodes before publishing the first `site_set`. Migration `0002_site_sets.sql` extends the resource kind constraint.

#### TLS passthrough on an HTTPS listener

To share TCP 443 with a TLS service such as TURN, add an exact lowercase
DNS name to the HTTPS listener. Keep the usual HTTPS certificate and sites.

```toml
# Inside the existing [[listeners]] table
tls_passthrough = { "turn.example.com" = "turn" }

[[clusters]]
name = "turn"
endpoints = [{ address = "127.0.0.1:5349" }]
```

Quay reads the ClientHello within the listener's read header timeout.
A matching SNI forwards the original TLS stream to a raw TCP cluster.
Other names and clients without SNI continue to HTTPS. The backend sees
Quay's address and must provide the certificate, authenticate clients and
enforce its own access policy. HTTP routes, plugins and frontend mTLS do
not apply to passthrough connections. Listener connection limits still apply.
Restart to change the mapping. UDP on the same port is independent.

#### TCP listeners

```toml
[[listeners]]
name = "database"
address = ":5432"
tcp = { cluster = "postgres", idle_timeout = "1h", max_connections = 1000 }
# tls = {...}   terminate TLS and forward the plaintext

[[clusters]]
name = "postgres"
endpoints = [{ address = "10.0.0.5:5432" }, { address = "10.0.0.6:5432" }]
```

Each connection is balanced over the cluster's endpoints, and another is tried when one refuses; `upstream_tls` or `tls = true` on the cluster encrypts it. A side that closes its sending direction is passed on, so the answer still arrives. A connection past `max_connections` is closed at once, with a warning in the log at most every 10 seconds that counts the refused ones. **Route policies do not apply**: there is no authentication or rate limit, so expose such a listener only as far as the service behind it may be. A `health_check` of a cluster speaks HTTP or gRPC; use `outlier` for other protocols. Listeners change at the next start; their clusters reload.

### admin

| Key | Default | Meaning |
| --- | --- | --- |
| `address` | `127.0.0.1:9901` | |
| `allow_remote` | `false` | serve `/status`, `/config` and `/reload` to peers that are not on loopback |
| `disabled` | `false` | no admin listener |
| `write_token` | none | at least 16 characters; enables `PUT /config` for callers that send it as a bearer token |

| Endpoint | Peers | Returns |
| --- | --- | --- |
| `GET /livez`, `GET /readyz` | any | liveness; readiness, which fails while draining |
| `GET /metrics` | any | Prometheus metrics |
| `GET /status` | loopback | generation, `identity_signing`, clusters and endpoint health, transcode routes, last reload error, `changed` and `restart_required` field names when nonempty |
| `GET /config` | loopback | the applied configuration, secrets masked, and so are the user, password and query values of every address |
| `POST /reload` | loopback | reloads; 422 with the reason when the new configuration is rejected |
| `POST /config/preview` | loopback, with `write_token` | checks a candidate TOML file (up to 1 MiB) and returns `changed` and `restart_required` without writing or applying it. Does not bind ports or test backend connectivity. |
| `PUT /config` | loopback, with `write_token` | replaces the `-config` file with the body and applies it; 422 leaves the file as it was, 409 when there is no file |

The loopback endpoints also require a loopback `Host`, and cross-origin browser requests are refused. With `allow_remote`, protect the address with the network: apart from `PUT /config` and `POST /config/preview` it has no authentication.

Whoever holds the write token controls the gateway, and `${NAME}` in what they send reads quay's environment. The admin listener has no TLS, so do not send the token over a network you do not trust. A file mounted read-only, such as from a ConfigMap, cannot be replaced, and with several replicas each has its own file.

### discovery

Each entry has a name and exactly one of:

| Kind | Keys |
| --- | --- |
| `dns` | `host` (DNS name, `{service}` replaced; default `{service}`), `port` (default `"9090"`), `srv` (use SRV records), `srv_name` (default `grpc`), `interval` (`15s`) |
| `consul` | `addr` (`http://127.0.0.1:8500`), `token`, `datacenter`, `wait_time`, `zone_meta` |
| `k8s` | `namespace` (the pod's own), `port` (Service port name; empty for a single port), `host`, `token_file`, `ca_file`, `watch_timeout` (`5m`); in a pod none is needed |

### registration

`discovery` finds the backends; `registration` lists the gateway itself in Consul, as `quay`, while it is ready, for monitoring and for callers inside the network. The [control plane](#control-plane) lists itself apart, as `quay-control`.

```toml
[registration]
enabled = true
address = "10.0.0.5:8080"                                    # where others reach this gateway
consul = { addr = "http://127.0.0.1:8500", token = "${CONSUL_HTTP_TOKEN}" }
```

| Key | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | register in Consul |
| `address` | required | `host:port` at which others reach this gateway: a host they can reach, not a wildcard, and usually the port of a listener |
| `name` | `quay` | the service name |
| `zone` | none | locality of the instance, for balancers that prefer nearby ones |
| `consul` | | `addr` (`http://127.0.0.1:8500`), `token`, `ttl` (`15s`), `deregister_after` (`1m`), `zone_meta` (`zone`) |
| `announce.timeout` | `2s` | time limit of each registration and withdrawal |

`QUAY_REGISTRATION_` variables set the same, such as `QUAY_REGISTRATION_ENABLED`, `QUAY_REGISTRATION_ADDRESS` and `QUAY_REGISTRATION_CONSUL_TOKEN`. With ACLs, the token needs `service:write` on the name.

- **Instances.** All gateways share the name. Each entry's ID is `quay-<host name>-<port>-<process ID>`, so gateways on one host, and the two processes of a binary upgrade, stay apart. Its metadata has `node`, which is `control.node` or else the host name, as the control plane lists the gateway; `version`; and `protocol`: `https` or `tcp` when the listener on the address's port has `tls` or `tcp`, else `http`.
- **Health.** The entry has a TTL check that the gateway renews every third of `ttl`. It registers once every listener accepts, and withdraws before the listeners close. A gateway that is killed fails its check after `ttl` and is removed `deregister_after` later; the one started in its place has an entry of its own.
- **Without Consul.** Nothing that quay serves waits for Consul: the gateway starts, is ready and forwards without it, logs a warning, and retries with pauses of up to 30 seconds until it is registered, also after Consul restarts empty. Stopping without Consul logs a warning and exits cleanly. An agent that accepts connections but never answers holds up the exit by 3 seconds, or 6 while a registration is under way, during which the listeners still serve. Requests in flight drain after that, so where the platform kills a process after a grace period, as `docker stop` does after 10 seconds, give it more time (`stop_grace_period` in Compose), or shorten the wait with `announce.timeout` or `lifecycle.withdraw_timeout`, which allows each step a third of itself.
- **Binary upgrade.** The new process tries to register before the old one leaves, so Consul lists a gateway throughout. When Consul does not take the registration within `announce.timeout`, the upgrade goes on without it.
- **Off.** Without `enabled`, nothing in the section is checked.

### auth.providers

Each provider has a `name` and exactly one of `jwt`, `ward`, `api_key`, `hmac` and `mtls`.

`forward_credential` says whether the backend also receives the verified credential. It defaults to `true` for `jwt` and `ward`, so that services can verify the token again, and `false` for `api_key` and `hmac`. It does not apply to `mtls`.

| Provider | Keys |
| --- | --- |
| `jwt` | `issuer`, `audience` (list), and one of `jwks_url`, `oidc = true` (discover from the issuer) or `public_keys = [{kid, file}]`; `types` (accepted `typ` headers, such as `[at+jwt]`; empty accepts any), `algorithms` (`RS256`, `ES256`, `EdDSA`), `leeway`, `jwks = {ttl, min_refresh, max_stale, allow_http}` |
| `ward` | `issuer` (ward's `issuer` setting), `apps` (the app IDs whose users may call), `jwks_url` (default `<issuer>/.well-known/jwks.json`), `algorithms`, `leeway`, `jwks`, `jwks_tls = {ca_file, cert_file, key_file}` (fetch the keys from a ward that serves its platform's services over mutual TLS: the https URL's host is the name its certificate must hold; reloaded from the files) |
| `api_key` | `prefix`, `header` (`X-API-Key`), `bearer` (also accept as a bearer token), and either `keys = [{id, sha256, subject, tenant, scopes, expires_at}]` or a `store` that issues them, see [API keys from a service](#api-keys-from-a-service); `cache_ttl` (`1m`) |
| `hmac` | `keys = [{id, secret or secret_file, subject, tenant, scopes}]`, `headers` (additional signed headers), `skew`, `max_body`, `allow_replay` |
| `mtls` | `allow` (identities such as `dns:*.internal` or `spiffe://prod/ns/*/sa/orders`), `scopes` (map from an `allow` entry to scopes); needs a listener with `client_ca_file` |

A token's claims become the identity as [`seal/pass`](https://github.com/luminyra/seal/tree/main/pass) reads them: `sub`, `iss`, the first `aud` as the app, `sid`, `device_id` (else `sid`), `platform`, `roles`, `org_id` (else `tid`), `org_roles` and `scp`/`scope`. HMAC callers sign with [`seal.HMACSigner`](https://github.com/luminyra/seal); nonces are required unless `allow_replay`. API keys are not accepted in query parameters, which end up in logs. The subjects, tenants and scopes of `api_key` and `hmac` records are printable ASCII, as gRPC metadata requires.

#### API keys from a service

Keys listed under `keys` change only with the configuration. When a service issues and revokes keys itself, as one that hands keys to AI agents does, give the provider a `store` instead, and quay asks the service for each key's record:

```toml
[[auth.providers]]
name = "agents"
api_key.prefix = "agt"           # keys made by seal.GenerateAPIKey("agt")
api_key.bearer = true            # also Authorization: Bearer agt_...
api_key.cache_ttl = "30s"        # how long a revoked key keeps working; negative asks every time
api_key.store.url = "http://agents:8080/internal/api-keys/{id}"
api_key.store.token_file = "/run/secrets/agents-store-token"   # or token = "${AGENTS_STORE_TOKEN}"
api_key.store.timeout = "2s"
```

The key is a [seal API key](https://github.com/luminyra/seal#api-keys), and quay verifies it with seal's `APIKeyVerifier`, the store being the service. A key with another prefix or a wrong checksum is rejected without asking. Otherwise quay sends `GET` to `url` with `{id}` replaced by the key's public ID, `Accept: application/json` and the token as `Authorization: Bearer`; the key itself never leaves quay. The service answers:

| Status | Meaning |
| --- | --- |
| 200 | the record: `{"id", "sha256", "subject", "tenant", "scopes", "expires_at"}`, the fields of `keys` (`sha256` is the hex of `seal.HashAPIKey`, the hash seal's `APIKey` record keeps; `expires_at` RFC 3339 or absent; other fields are ignored) |
| 404, 410 | no such key, or revoked: 401 |
| anything else, no answer within `timeout`, a record without a subject, with another `id` or an unreadable `sha256` | the key cannot be checked: 503, and a warning in the log |

quay compares the hash in constant time and checks `expires_at`. Records and the absence of one are cached for `cache_ttl` in each quay process (at most `10000`), and concurrent requests with the same key share one lookup. A revoked key therefore works for up to `cache_ttl`; set it negative to ask on every request. The token file is read again on every reload, which also empties the cache. Use `https` or a private network to the service: the records name your callers.

**ward.** A `ward` provider accepts [ward](https://github.com/luminyra/ward)'s access tokens alone:

```toml
[[auth.providers]]
name = "users"
ward.issuer = "https://auth.example.com"
ward.apps = ["01J9ZQ4M3V6B7N8P9R0S1T2U3W"]
ward.jwks_url = "http://ward:8080/.well-known/jwks.json"   # optional: ward inside the network
ward.jwks = { allow_http = true }
```

It is a `jwt` provider with ward's settings: the keys of `/.well-known/jwks.json`, which are those of access tokens alone, `types = ["at+jwt"]`, and the apps as the audience. A plain `jwt` provider with `oidc = true` against ward would find `/oauth2/jwks.json` through discovery, which also holds the keys of ID tokens; if you use one, set `types = ["at+jwt"]`, or an ID token passes for an access token. [examples/platform](examples/platform) puts quay in front of ward, lark and pier.

### clusters

The keys are [lane](https://github.com/luminyra/lane)'s, plus `upstream_tls`.

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | required | |
| `protocol` | `http1` | `http1`, `h2` (TLS) or `h2c` (HTTP/2 cleartext, usual for gRPC) |
| `endpoints` | | `[{address, weight, zone}]` |
| `discovery` | | `{discoverer, service}` instead of `endpoints` |
| `tls` | `false` | TLS for `http1`; implied by `h2` and `upstream_tls` |
| `server_name` | the endpoint's host | name verified and sent as SNI; required with `upstream_tls.ca_file` |
| `upstream_tls` | system roots | `{ca_file, cert_file, key_file}`: private authorities and a client certificate, reloaded from the files |
| `load_balancing` | round robin | `{policy: round_robin\|random\|least_request\|peak_ewma\|ring_hash, hash_header, hash_cookie, hash_client_ip}` |
| `health_check` | none | `{type: http\|grpc, path, service, host, interval (10s), timeout (2s), unhealthy_threshold (3), healthy_threshold (2)}` |
| `outlier` | none | `{consecutive_failures, failure_rate, min_requests, interval, base_ejection, max_ejection, max_ejected_fraction}` |
| `panic_threshold` | `0` | share of available endpoints below which health is ignored |
| `max_requests` | unlimited | requests in flight, then 503 |
| `retry_budget` | 20% + 10/s | `{ratio, min_per_second, window}` |
| `connection` | | `{connect_timeout (5s), idle_timeout (90s), max_idle_per_endpoint (1024), max_per_endpoint}` |

### routes

| Key | Meaning |
| --- | --- |
| `name` | required, unique; labels logs and metrics |
| `match` | `{hosts, path or prefix, methods, headers: [{name, value or prefix}]}`; `{param}` matches one segment |
| `priority` | higher first; otherwise the [most specific route wins](https://github.com/luminyra/lane#route-precedence) |
| `cluster` or `split` | `split = [{cluster, weight}]` divides traffic |
| `split_by` | `{header}`, `{cookie}`, `{client_ip: true}` or `{identity: subject\|org\|app\|session}`: requests that share the value stay on the same share; see [Gradual rollout](#gradual-rollout) |
| `canary` | `[{cluster, when: {subjects, orgs, apps, roles, org_roles, auth_methods, platforms, headers}}]`: requests that a rule matches go to its cluster; see [Gradual rollout](#gradual-rollout) |
| `rewrite` | `{prefix, host, endpoint_host}` |
| `request_headers`, `response_headers` | `{set, add, remove}`; `Identity-*` and `X-Quay-*` request headers cannot be set |
| `timeout` | plain HTTP and transcoded unary calls |
| `stream_timeout` | gRPC calls, WebSocket, SSE |
| `idle_timeout`, `response_header_timeout` | |
| `retry` | `{attempts, per_try_timeout, statuses, grpc_codes, allow_non_idempotent, buffer_bytes, backoff}`; no retries without it. Every gRPC call is a POST, so retrying one needs `allow_non_idempotent` |
| `plugins` | policies, below; `auth` is required |
| `transcode` | serve HTTP/JSON from a gRPC cluster, below |

### plugins

They run in this order: CORS, `client_policy`, `max_concurrency`, `per_ip`, `global`, authentication, `per_subject`, `max_concurrency_per_subject`, `external_auth`, then the route's [rollout](#gradual-rollout) (`canary` and `split_by.identity`), `cache`, `circuit_breaker`. So preflight requests need no credentials, and `per_ip` also limits attempts to guess them.

```toml
[[routes]]
name = "orders"
cluster = "orders"

[routes.plugins]
client_policy = "apps"           # which client versions may call, see Client versions
max_concurrency = 200            # requests and streams in progress
max_concurrency_per_subject = 20 # those of one caller, so that one cannot use up max_concurrency
external_auth = { url = "http://authz:9000/check", headers = ["Authorization"], upstream_headers = ["X-User-Role"] }
circuit_breaker = { failure_rate = 0.5, window = "30s", min_requests = 20, cooldown = "10s" }   # or failures = 5
cache = { ttl = "30s", vary = ["X-Tenant"], max_bytes = 67108864, max_body_bytes = 1048576 }

[routes.plugins.auth]
providers = ["users", "partners"]   # any one of them admits the caller
scopes = ["orders.read"]            # the caller needs all of them
roles = ["support"]                 # and all of these roles in the app
org_roles = ["owner"]               # and these in the organization it acts in
# or, for an open route:  public = true

[routes.plugins.rate_limit]         # any of the three
global = { rate = 1000, burst = 100 }
per_ip = { rate = 10, burst = 20 }
per_subject = { rate = 600, per = "1m", burst = 50, max_wait = "100ms", max_keys = 100000 }

[routes.plugins.cors]
allowed_origins = ["https://app.example.com"]
allowed_methods = ["GET", "POST"]
allowed_headers = ["Authorization", "Content-Type"]
exposed_headers = ["X-Request-Id"]
allow_credentials = false
max_age = "10m"
```

`roles` and `org_roles` come from a token's `roles` and `org_roles` claims, which ward issues; `org_roles` also needs an organization (`org_id`). A caller without one of them gets 403. API keys, HMAC and mTLS carry no roles.

A rejection is 401, 403, 426 or 429 (503 when credentials cannot be checked) as `application/problem+json`, and a gRPC status for gRPC and gRPC-Web callers. A rejected request never reaches the backend. A route that limits `match.methods` must include `OPTIONS` for preflight requests to reach CORS.

`per_ip` counts IPv6 clients by /64, and gives the /56 around them, which one home or office commonly has, three times the `rate` and `burst`.

### Client versions

An app that is too old for its services can be told to upgrade at the gateway, so that no backend has to check. A **client policy** names the versions that may call, and any number of routes name the policy, as they name auth providers:

```toml
[[client_policies]]
name = "apps"
unversioned = "allow"            # requests that name no platform or no readable version; or "refuse"
unknown_platform = "allow"       # platforms not listed below; or "refuse"
upgrade_url = "https://example.com/get"   # for platforms without their own

[client_policies.platforms]
ios = { minimum = "2.3.0", recommended = "2.6.0", upgrade_url = "https://apps.apple.com/app/id0000000000" }
android = { minimum = "2.4.0" }
web = { minimum = "0" }          # every version

[[routes]]
name = "orders"
cluster = "orders"
plugins.auth.providers = ["users"]
plugins.client_policy = "apps"
```

**This is compatibility, not security.** A client says about itself what it likes, so a policy keeps out nobody who wants in. Nothing is stored, and no user is told from another.

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | required | what routes name |
| `platforms` | required | up to 32, by name in lower case; clients may write them in any case |
| `platforms.<name>.minimum` | required | the oldest version admitted; `"0"` admits all |
| `platforms.<name>.recommended` | none | below it, a request passes and its response tells of the update; not below `minimum` |
| `platforms.<name>.upgrade_url` | `upgrade_url` | where to get the update, an http or https URL |
| `unversioned` | `allow` | `allow` or `refuse` requests without a platform, or without a version that can be read |
| `unknown_platform` | `allow` | `allow` or `refuse` platforms that `platforms` lacks |
| `platform_header`, `version_header` | `X-Client-Platform`, `X-Client-Version` | the request headers, or gRPC metadata, in which a client names itself |
| `platform_query`, `version_query` | `client_platform`, `client_version` | the query parameters that stand in for a missing header, see below |

**Versions** compare by the precedence of [Semantic Versioning](https://semver.org/#spec-item-11), numbers as numbers, so 2.10 is above 2.9. What clients send, at most 64 bytes, may also have these forms:

| Written | Read as |
| --- | --- |
| `2`, `2.3`, `2.3-beta` | `2.0.0`, `2.3.0`, `2.3.0-beta` |
| `v2.3.1`, `2026.01.05` | `2.3.1`, `2026.1.5`: a leading `v` and leading zeros do not count |
| `2.3.1+456`, `2.3.1.456`, `2.3.1 (456)` | `2.3.1`: a build number, also as a fourth number or in parentheses, never counts |
| anything else, such as `latest`, `2.x` or `2.3.1_4` | no version: `unversioned` decides |

Two builds of one version are therefore equal, and `minimum` and `recommended` may not have a build number. A prerelease comes before its release: `2.3.0-beta.1` is refused by `minimum = "2.3.0"` and admitted by `"2.3.0-0"`. Whatever follows a `-` is a prerelease, so name a build flavor with `+`, as in `2.3.0+play`.

**A refused request** gets 426 Upgrade Required and never reaches the backend:

```json
{
  "type": "https://quay.luminyra.dev/problems/client-outdated",
  "title": "Upgrade Required",
  "status": 426,
  "detail": "this version is no longer supported; update to continue",
  "code": "FAILED_PRECONDITION",
  "details": [{
    "@type": "type.googleapis.com/google.rpc.ErrorInfo",
    "reason": "CLIENT_OUTDATED",
    "domain": "quay.luminyra.dev",
    "metadata": {"platform": "ios", "minimumVersion": "2.3.0", "recommendedVersion": "2.6.0", "upgradeUrl": "https://apps.apple.com/app/id0000000000"}
  }]
}
```

| `reason` | When |
| --- | --- |
| `CLIENT_OUTDATED` | the version is below `minimum` |
| `CLIENT_VERSION_REQUIRED` | no platform or no readable version, with `unversioned = "refuse"` |
| `CLIENT_PLATFORM_UNSUPPORTED` | a platform that is not listed, with `unknown_platform = "refuse"` |

Decide by `reason`, which does not change; `detail` is in the [client's language](#error-messages), under the keys `quay/` and the reason. `metadata` has what the policy sets and quay knows: without a known platform, `upgradeUrl` at most. gRPC and gRPC-Web callers get `FAILED_PRECONDITION`, the code for calls not to be retried until something else has changed, with the same `ErrorInfo` in `grpc-status-details-bin`.

RFC 9110 requires a 426 to name a protocol in `Upgrade`, since the status was made for changing the connection's protocol. Here the app is what needs upgrading, so over HTTP/1.1 quay sends `Upgrade: HTTP/1.1` with `Connection: Upgrade`, the protocol already in use: the response is well-formed, and no client or proxy is led to switch. HTTP/2 forbids both headers, and there quay leaves them out.

**An available update.** Between `minimum` and `recommended` the request passes, and the response, or a gRPC call's header metadata, carries `X-Client-Update-Available` with the recommended version, and `X-Client-Upgrade-Url` when there is a URL. Neither is sent otherwise.

**Browsers.** Preflights are never refused. As with other headers, a route's `cors` must list the ones that pages use, and refusals are readable by the origins it allows:

```toml
plugins.cors.allowed_headers = ["Authorization", "Content-Type", "X-Client-Platform", "X-Client-Version"]
plugins.cors.exposed_headers = ["X-Client-Update-Available", "X-Client-Upgrade-Url"]
# for gRPC-Web also "Grpc-Status", "Grpc-Message" and "Grpc-Status-Details-Bin"
```

Pages cannot set headers for `WebSocket` and `EventSource`. In a WebSocket handshake, and in a `GET` that accepts `text/event-stream`, quay therefore also reads the query, as in `wss://api.example.com/ws?client_platform=web&client_version=7.1.0`; elsewhere it ignores these parameters. It passes them on to the backend, and the access log has them; rename them if a backend has parameters of these names. A handshake is refused before the upgrade, but a page's `WebSocket` only sees that the connection failed, without status or reason: let the page make an ordinary request to learn why.

**Order and caches.** The policy runs right after CORS, before every limit and authentication: a refusal uses up nobody's limit, and an old app learns to upgrade rather than to sign in. The [response cache](#response-cache) comes later and stores neither refusals nor the news of an update, so clients of different versions can share an entry; if a backend itself answers by version, list the header in the cache's `vary`. For caches in front of quay, every response of the route has the two headers in `Vary`.

**Raising a minimum.** Set `recommended` first and `minimum` once most users have moved. Versions of an app from before it named itself are only stopped by `unversioned = "refuse"`, which also stops scripts, webhooks and other callers of the route that are no app. `quay_client_refusals_total` counts refusals by route (`http_route`), `quay_client_platform` (a platform of the policy, `unknown`, or `none`) and `quay_client_refusal` (`outdated`, `unversioned` or `unknown_platform`), never by version. The access log has `client.platform` and `client.refused`.

### Shared limits

A limit is counted by each quay process on its own, so with N replicas a client can get N times the rate. With `shared = true` the replicas count together, in NATS JetStream (2.12 or later):

```toml
shared_store.nats = { url = "nats://nats:4222" }   # also stream, replicas, memory, max_window (1h)

[[routes]]
name = "api"
cluster = "api"
plugins.auth.providers = ["users"]
plugins.rate_limit.per_subject = { rate = 600, per = "1m", shared = true }
```

A shared limit admits at most `rate` requests, a whole number, in any window of `per`; it has no `burst` or `max_wait`. Each admitted request costs a round trip to the store. While the store is unreachable every replica enforces the whole limit on its own.

### External authorization

Signatures are withheld by default. Enable `external_auth.forward_signature` only for trusted authorizers that may replay the identity during the signature lifetime.

`external_auth` is how you extend quay with a rule of your own, such as permissions per resource. After quay's policies, it sends your service a `GET` to `url` with the identity headers, the request headers listed in `headers`, and `X-Forwarded-Method`, `-Uri`, `-Host` and `-Proto`; the body is not sent.

A 2xx admits the request, and the answer's headers listed in `upstream_headers` are added to it, replacing whatever the client sent under those names, also with `_` for `-`. A 3xx or 4xx is passed to the client with its body, so the service can redirect to a sign-in page. Anything else, or no answer within `timeout` (2s), rejects the request with 503.

### Circuit breaker

A route's breaker opens when its upstream keeps failing: a 500, 502, 503 or 504, or a gRPC status `UNKNOWN`, `DEADLINE_EXCEEDED`, `INTERNAL`, `UNAVAILABLE` or `DATA_LOSS`. While open, requests get 503 without reaching the upstream, with the rest of the cooldown in `Retry-After`; after `cooldown` one probe decides. A gRPC upstream that hangs counts with `response_header_timeout`; `stream_timeout` alone does not tell it from a stream that is only quiet. While a probe runs for longer than `cooldown`, others follow it. A client that leaves in the middle of a response counts for nothing, and neither does what a client brings about: a deadline that it set with `Grpc-Timeout` or `Connect-Timeout-Ms`, a request body so slow that the route's time or the upstream's patience ran out, a response that it does not take, or a request that is invalid or has headers too large for the upstream. The breaker counts for each quay process on its own. Outlier ejection, on the [cluster](#clusters), removes single bad endpoints; the breaker stops a route whose whole upstream is failing.

### Response cache

Responses stay local even with `shared_store.nats`. Each replica records a live HTTP exchange after streaming it and applies the shorter of the route TTL and upstream freshness limit. A shared read-through loader cannot replay that exchange from its hashed key. Refilling a full local TTL from an older shared response could exceed its remaining lifetime. Keeping entries local also ensures a route change discards responses from its previous policy, including identity-dependent variants.

`cache` answers repeated `GET` requests from memory, marked `X-Quay-Cache: hit`. The key is the host, path, query, `Accept`, `Accept-Encoding`, `Accept-Language`, the headers in `vary` and, on authenticated routes, the caller's identity, so callers never share each other's entries.

A request is not served from the cache when it has a `Cookie`, a range or a condition, asks `no-cache`, or carries `Authorization` to a public route. A response is stored only if it is a 200 without `Set-Cookie` or trailers, is not `private`, `no-store` or `no-cache`, is not an event stream, is no larger than `max_body_bytes`, and varies only on headers in the key. A shorter `max-age` or `s-maxage` wins over `ttl`.

Public responses must explicitly allow shared caching with `Cache-Control: public` or a positive `s-maxage`. On a public route, a backend that answers differently by any other request header must get it listed in `vary` or send `Cache-Control: private`. A change to the route empties its cache; there is no other purge.

## Identity headers

quay tells backends who called in the headers of [`seal/pass`](https://github.com/luminyra/seal/tree/main/pass), the contract that Luminyra services read:

| Header | Value |
| --- | --- |
| `Identity-Issuer` | the token issuer, if any |
| `Identity-Subject` | the authenticated subject |
| `Identity-App` | the app the token was issued for: its first `aud` |
| `Identity-Session`, `Identity-Device`, `Identity-Platform` | the token's `sid`, `device_id` (else `sid`) and `platform` |
| `Identity-Roles` | its roles in the app, separated by spaces |
| `Identity-Org`, `Identity-Org-Roles` | the organization it acts in (`org_id`, else `tid`; an API key's or HMAC key's `tenant`), and its roles there |
| `Identity-Scopes` | its scopes, separated by spaces |
| `Identity-Auth-Method` | `jwt` (also for `ward`), `api_key`, `hmac` or `mtls`; it tells callers that hold an API key, such as agents, from people signed in with ward |
| `Identity-Client-Ip` | the client address, behind `trusted_proxies` the one they report; on public routes too, alone and unsigned so backends can verify bearer credentials |
| `Identity-Signature` | `t=<Unix seconds>,v1=<HMAC-SHA256>` over all of them, with `auth.identity`'s secret |

With identity signing disabled, startup and successful reloads log a warning.

Every request header starting with `identity-` or `x-quay-` (in any case, with `-` or `_`) that a client sends is removed, from headers and trailers, also on public routes. gRPC backends read the headers as metadata in lower case (`identity-subject`). A value that is not printable ASCII cannot travel in gRPC metadata, so a token that would put one there is rejected with 401 and a warning in the log.

**Signing.** With `auth.identity.secret` or `secret_file`, each request's identity is signed, and a backend checks it with the same secret, within a minute of quay's clock. The secret is base64 (standard or URL-safe, padded or not) of at least 32 bytes, such as `openssl rand -base64 32` makes; the decoded bytes are the HMAC key. It is the same convention as the `gateway_secrets` of [ward's SDK](https://github.com/luminyra/ward/tree/main/sdk), pier's `auth.identity.secret` and lark's `auth.gateway_secrets`, so one string configures all of them:

```toml
[auth.identity]
secret_file = "/run/secrets/quay-identity"   # base64 of 32 bytes or more; or secret = "${QUAY_IDENTITY_SECRET}"
```

A Go backend on ward's tokens gives the same string to the SDK, `ward.VerifierConfig{GatewaySecrets: []string{secret}}`, whose `HTTP` and `ReadIdentity` then accept what quay signed. With [seal/pass](https://github.com/luminyra/seal/tree/main/pass) alone, decode it first:

```go
key, err := base64.StdEncoding.DecodeString(secret)
v, err := pass.NewVerifier(pass.VerifierConfig{Secrets: [][]byte{key}})
handler = v.HTTP(handler) // 401 without a valid signature; pass.FromContext(ctx) has the identity
```

When signing is configured, every authenticated route signs the identity, including mTLS without a mapped subject. Public routes forward the client IP unsigned. Reload applies the route and upstream certificate snapshot together through lane.ApplyWithTLS.

To rotate the secret, give the backends the old and the new one, switch quay to the new one (the file is read again on every reload), then drop the old one. Without a secret the headers go unsigned, and backends may trust them only if nothing but quay can reach them: restrict them with network policy, or require quay's client certificate (`upstream_tls`). Even signed, keep the backends on a private network: a signature is valid for any request within the minute.

On an authenticated route, only the verified credential is forwarded, and only if its provider sets `forward_credential`; the headers of the route's other providers are removed. **On a public route, the client's `Authorization` and cookies pass through unchecked.** A backend must not treat them as verified by quay.

quay 0.2 and earlier sent `X-Quay-Subject`, `-Tenant`, `-Scopes`, `-Issuer`, `-Auth` and `-Client-Ip`. quay no longer sets them, but still removes them from requests, so that a backend that has not moved to `Identity-*` cannot be deceived by a client that sends them.

An API key's identity is its record's `subject`, `tenant` (as `Identity-Org`) and `scopes`, with `Identity-Auth-Method: api_key` and no issuer, app, session or roles. A backend that serves both people and agents decides by the method, which the signature covers:

```go
id, _ := pass.FromContext(ctx)
if id.AuthMethod == "api_key" {
    // an agent: id.Subject is the record's subject, such as the agent's ID
}
```

The key's ID is not among the headers; make the record's `subject` name what the backend needs, such as the agent.

## Proxying HTTP services

A route without `transcode` passes requests to its cluster as they are, through [lane](https://github.com/luminyra/lane): REST, Server-Sent Events, long polling, chunked streams and WebSocket. Nothing but a [small request body](#listeners) is buffered: an event stream (`Content-Type: text/event-stream`), a body of unknown length and a gRPC call are flushed to the client as the upstream writes them, and an upgrade (`Connection: Upgrade`) becomes a two-way connection after the route's policies have admitted it. Policies apply to the request that opens a stream or upgrade; the `cache` plugin never stores an event stream.

Pick the time limits for the longest exchange the route serves:

| Exchange | Limit |
| --- | --- |
| a plain response, including a long poll | `timeout`, from arrival to the last byte, so above the longest poll |
| a response that turns out to be an event stream | `stream_timeout` from then on, instead of `timeout` |
| WebSocket and other upgrades | `stream_timeout` |
| no byte either way | `idle_timeout`; leave it off, or above the interval of the upstream's keep-alive events |

Listeners have no write timeout, so these are the only limits. Upgrades reach an `h2` or `h2c` cluster over HTTP/1.1.

An agent platform behind quay, the `agents` service here, has people who sign in with ward and agents that hold API keys the platform issues. It serves an MCP endpoint ([Streamable HTTP](https://modelcontextprotocol.io/specification/2025-06-18/basic/transports#streamable-http): `POST` answered with JSON or an event stream, a long-lived `GET` event stream, `DELETE` to end the session), a REST API and an executor protocol of long polls and WebSocket:

```toml
[auth.identity]
secret_file = "/run/secrets/quay-identity"   # the platform verifies Identity-* with the same secret

[[auth.providers]]
name = "users"
ward = { issuer = "https://auth.example.com", apps = ["01J9ZQ4M3V6B7N8P9R0S1T2U3W"] }

[[auth.providers]]
name = "agents"
api_key.prefix = "agt"
api_key.bearer = true
api_key.cache_ttl = "30s"
api_key.store = { url = "http://agents:8080/internal/api-keys/{id}", token_file = "/run/secrets/agents-store-token" }

[[clusters]]
name = "agents"
endpoints = [{ address = "agents:8080" }]   # or discovery, see above
health_check = { type = "http", path = "/readyz" }

[[routes]]
name = "agents-mcp"
match = { path = "/mcp", methods = ["GET", "POST", "DELETE", "OPTIONS"] }
cluster = "agents"
timeout = "60s"                  # a POST answered with JSON
stream_timeout = "24h"           # a POST answered with events, and the GET stream
plugins.auth.providers = ["users", "agents"]
plugins.rate_limit.per_subject = { rate = 20, burst = 40 }
plugins.cors.allowed_origins = ["https://agents.example.com"]
plugins.cors.allowed_methods = ["GET", "POST", "DELETE"]
plugins.cors.allowed_headers = ["Authorization", "Content-Type", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id"]
plugins.cors.exposed_headers = ["Mcp-Session-Id"]

[[routes]]
name = "agents-api"
match.prefix = "/v1/"
cluster = "agents"
timeout = "30s"
stream_timeout = "1h"            # endpoints that answer with events
plugins.auth.providers = ["users", "agents"]

[[routes]]
name = "agents-executor"
match.prefix = "/executor/"
cluster = "agents"
timeout = "90s"                  # above the platform's long-poll wait
stream_timeout = "24h"           # the executor's WebSocket
plugins.auth = { providers = ["agents"], scopes = ["executor"] }
```

Do not route `/internal/` publicly. MCP clients send the key as `Authorization: Bearer agt_...`, which `bearer = true` accepts next to ward's tokens; `X-API-Key` works too. Neither the key nor, on these routes, any other credential than a ward token reaches the platform: it reads who called from the signed identity headers, with `Identity-Auth-Method` `api_key` for an agent and `jwt` for a person. Keep `Mcp-Session-Id` sessions on one replica of the platform with `load_balancing = { policy = "ring_hash", hash_header = "Mcp-Session-Id" }` if the platform keeps them in memory.

## Gradual rollout

A route moves traffic to a new version of a service in three ways, which combine:

- **`split`** divides requests by weight. On its own, each request draws its share anew.
- **`split_by`** keeps the requests that share a value on one share. `{identity: subject}` (or `org`, `app`, `session`) uses what quay authenticated, which a client cannot choose, unlike `{header}`, `{cookie}` and `{client_ip: true}`, which lane evaluates before authentication from what the client sent.
- **`canary`** rules send the requests they match to their cluster, whatever the split says. The first rule that matches wins. In a rule's `when`, every condition that is set must hold, and a condition holds when any one of its values does: `{orgs: [acme], platforms: [ios, android]}` is acme's mobile apps.

| `when` | Holds when the request's |
| --- | --- |
| `subjects`, `orgs`, `apps` | `Identity-Subject`, `-Org` or `-App` is listed |
| `roles`, `org_roles` | roles in the app, or in the organization, include one listed |
| `auth_methods` | `Identity-Auth-Method` is listed: `jwt` (also for ward), `api_key`, `hmac` or `mtls` |
| `platforms` | `Identity-Platform`, the token's `platform` claim, is listed |
| `headers` | header matches one of `[{name, value or prefix}]`; with neither, it only has to be present |

The rollout runs after authentication, `per_subject` and `external_auth`, so the identity conditions compare what quay verified, never `Identity-*` headers a client sent; a header that `external_auth` adds through `upstream_headers` can be a condition too. Header conditions are the client's word: use them to let testers opt in or to route by client version, not to keep anyone out.

```toml
[[routes]]
name = "orders"
match.prefix = "/v1/orders"
split = [
  { cluster = "orders", weight = 95 },
  { cluster = "orders-next", weight = 5 },
]
split_by.identity = "subject"
canary = [
  { cluster = "orders-next", when = { roles = ["beta"] } },
  { cluster = "orders-next", when = { orgs = ["acme", "initech"] } },
]
plugins.auth.providers = ["users"]
```

**How a share is kept.** With `split_by.identity`, quay hashes the route name and the value, the same way in every replica and release, and takes the share the result falls in, in the order of `split` with the weights added up. So:

- a reload that keeps the weights keeps every caller where it was, whatever else changes, such as the canary rules;
- raising a share at the end of the list only moves callers onto it (5% → 50% keeps the first 5% there), as long as the weights add up to the same total: keep it at 100;
- requests without the value, such as those of a public route (which has no identity) or `org` for a caller in no organization, are drawn at random, as without `split_by`;
- each route hashes with its own name, so the small shares of two routes hold different callers; to move a caller's requests to the new version on several routes together, use one canary rule on each, such as the same `orgs` list.

**Recipes.**

```toml
# 5% of users, then 50%, then everyone: edit the weights and reload.
split = [{ cluster = "api", weight = 95 }, { cluster = "api-next", weight = 5 }]
split_by = { identity = "subject" }
# 50%:  split = [{ cluster = "api", weight = 50 }, { cluster = "api-next", weight = 50 }]
# 100%: cluster = "api-next"  (and drop split and split_by)

# Whole organizations at a time, so that colleagues see the same version.
split_by = { identity = "org" }

# Testers first: everyone with the beta role, in the app or in their organization.
canary = [
  { cluster = "api-next", when = { roles = ["beta"] } },
  { cluster = "api-next", when = { org_roles = ["beta"] } },
]

# An allowlist of organizations, or of single users.
canary = [
  { cluster = "api-next", when = { orgs = ["acme", "initech"] } },
  { cluster = "api-next", when = { subjects = ["01J9ZQ4M3V6B7N8P9R0S1T2U3W"] } },
]

# Agents only: callers that hold an API key, not people signed in with ward.
canary = [{ cluster = "api-next", when = { auth_methods = ["api_key"] } }]

# A client version: the 2.x iOS app, if it sends X-App-Version.
canary = [{ cluster = "api-next", when = { platforms = ["ios"], headers = [{ name = "X-App-Version", prefix = "2." }] } }]

# Let anyone opt in by a header, on a public route too.
canary = [{ cluster = "api-next", when = { headers = [{ name = "X-Canary", value = "1" }] } }]
```

To roll back, remove the rule or set the canary's weight to 0 and reload; requests in flight finish where they started.

**Every route kind.** The choice applies to plain proxying, event streams, long polls and WebSocket (decided once, when the request or upgrade arrives), native gRPC, and the calls of a [transcode](#transcoding) route, whose canary clusters must also be `h2` or `h2c`. The route's rewrites, header rules, timeouts and retries apply whichever cluster serves; health checks, balancing and limits are the cluster's. A route without `canary` or `split_by.identity` works exactly as before.

**Seeing it.** The access log has `cluster`, the configured name of the cluster that served, and `rollout`, `canary` or `split`, when the rollout chose it. Clients are not told. `quay_route_requests_total` counts requests by route, cluster, `quay_rollout` (`canary`, `split`, or `route` when the route's own cluster or split chose) and status, so a canary's error rate compares with the rest of its route:

```promql
sum by (proxy_upstream_cluster) (rate(quay_route_requests_total{http_route="orders", http_response_status_code=~"5.."}[5m]))
  / sum by (proxy_upstream_cluster) (rate(quay_route_requests_total{http_route="orders"}[5m]))
```

`circuit_breaker` counts the route as a whole, canary included. The `cache` keeps a canary's responses apart from the others'.

**Feature flags are not routes.** The rollout decides which deployment serves a request. Turning a feature on for some users inside one deployment belongs in the service, with Luminyra's feature-flag library vane, keyed on the identity that the service reads from the signed headers. Use both when a new version also hides new behavior behind a flag: the rollout picks the deployment, the flag what it does.

## Transcoding

A route with `transcode` serves HTTP/JSON from a gRPC cluster (`protocol = "h2"` or `h2c`):

```toml
[[routes]]
name = "orders"
match.prefix = "/v1/orders"
cluster = "orders"
timeout = "5s"
transcode.services = ["shop.order.v1.OrderService"]   # required: only these are exposed
transcode.descriptor_set = "/etc/quay/orders.binpb"   # omit to use server reflection
transcode.grpc_web = true
transcode.grpc = true                                 # also pass native gRPC of these services
plugins.auth.providers = ["users"]
```

| Key | Default | Meaning |
| --- | --- | --- |
| `services` | required | fully qualified service names |
| `descriptor_set` | reflection | a `FileDescriptorSet` with imports, from `buf build -o orders.binpb` or `protoc --include_imports --descriptor_set_out`; use it for backends without reflection |
| `refresh` | `1m` | how often descriptors are read again; also on every reload |
| `grpc_web` | `false` | serve gRPC-Web |
| `grpc` | `false` | pass native gRPC calls through; otherwise they get `UNIMPLEMENTED` |
| `forward_headers` | | request headers sent as metadata, besides `Authorization`, trace context, `X-Request-Id` and the identity headers |
| `response_headers` | | response metadata copied to HTTP headers |
| `max_request_bytes` | 4 MiB | |

Server streams arrive as JSON lines, or SSE when the client asks for `text/event-stream`; bidirectional and client streams use WebSocket. A transcode route answers 503 until its descriptors are loaded. An unreadable descriptor set, or a service it lacks, rejects the configuration; a failing reflection service is retried while the route keeps serving what it knew.

How it composes with the proxy: the transcoder hands its gRPC calls to the proxy in the same process, with no connection or second HTTP/2 hop between them, so transcoded calls are balanced, health checked, retried and secured by the cluster exactly like passed-through ones, one endpoint per call. Consequences:

- `request_headers`, `response_headers` and retries of the route apply to the gRPC call, not to the HTTP/JSON exchange.
- `ring_hash` on a cookie does not apply to transcoded calls; on a header it needs that header in `forward_headers`.

Routes whose credentials a browser attaches by itself (public and mTLS routes) refuse cross-origin unsafe methods, except from the CORS `allowed_origins`.

## Error messages

quay answers its own errors in the language of the request's `Accept-Language` header: client versions, authentication, scopes, rate limits, concurrency caps, CORS, routing, upstream failures and transcoding errors. HTTP clients get it in the problem's `detail` and `fieldViolations`, gRPC and gRPC-Web clients, who send `accept-language` metadata, in `grpc-message`. Status, code and field names do not change, and the problem's `title` stays English. English and Simplified Chinese are built in ([glot](https://github.com/luminyra/glot)).

```toml
[i18n]
default_language = "zh-CN"     # for requests that ask for no language quay has; the default is en
directory = "/etc/quay/i18n"   # optional: files that override and add to the built-in ones
```

A file is named for its language, such as `zh-CN.yaml` or `fr.json`:

```yaml
quay/UNAUTHENTICATED: 请先登录
lane/NO_HEALTHY_UPSTREAM: 服务正在维护，请稍后再试
field/quantity: 数量                                  # names a field of a transcoded request
shop.example.com/ORDER_NOT_FOUND: 找不到该订单          # a backend's business reason
```

The keys of quay's messages are `quay/<NAME>` and, for upstream and routing errors, `lane/<NAME>`, listed in [internal/gateway/locales](internal/gateway/locales); those of rate limits, status texts and validation are glot's. The files are read again on every reload (`SIGHUP` or `POST /reload`; editing one alone does not trigger it), and a broken file rejects the configuration, so the previous messages stay.

What a backend answers is never rewritten on a passed-through request. quay forwards `Accept-Language` to backends, also on transcoded calls, so that services localize their own errors; an error that a [trans](https://github.com/luminyra/trans) server has translated stays as it is. On a transcode route, quay translates the generic messages that replace a backend's private errors, and a backend's business reason when the files have its key.

## Control plane

A gateway's file is enough for one machine. For a fleet, `quay control` keeps the providers, client policies, clusters, routes and site sets in PostgreSQL, and every gateway takes them from it. Use the API or `quay ctl` to edit all resource kinds. [Deck](https://github.com/luminyra/deck) v0.8.0 and later provide editors for all five resource kinds at `#/quay`. A change goes into a **draft** first. Publishing the draft makes it a numbered **revision**, which never changes afterwards, and the gateways apply it within a second. Each gateway reports the revision it runs, or the one it rejected and why, and any earlier revision can be published again.

```sh
docker run -d --name quay-pg -e POSTGRES_PASSWORD=quay -e POSTGRES_DB=quay -p 127.0.0.1:5432:5432 postgres:18
go run ./examples/backend                                         # the demo backend
go run ./cmd/quay control -config examples/control/control.toml   # the control plane on 127.0.0.1:9902

export QUAY_CTL_URL=http://127.0.0.1:9902
export QUAY_CTL_KEY=qcp_Z7vyENCvUsMY_OKPUIL0W1O8gpz2rWy5ZoveiGkOr0isY4Yehqr   # the demo publisher key
go run ./cmd/quay ctl import examples/control/routes.toml
go run ./cmd/quay ctl publish -m "Route the demo backend"

go run ./cmd/quay -config examples/control/quay.toml                # a gateway that follows it
curl localhost:8080/v1/echo/hello
go run ./cmd/quay ctl nodes                                       # gateway-1 runs revision 1
```

The keys in `examples/control` are public knowledge, and a control plane that listens on more than loopback refuses to start with them. Make your own with `quay apikey -role`.

### What stays in the gateway's file

The control plane holds `auth.providers`, `client_policies`, `clusters`, `routes` and `site_sets`. Everything else belongs to each machine and stays in its file: listeners and their certificates, the admin address, `discovery`, `registration`, `shared_store`, `auth.identity`, telemetry and `trusted_proxies`. A gateway with a `control` section refuses a file that also has `routes`, `clusters`, `site_sets`, `client_policies` or `auth.providers`.

```toml
[control]
url = "https://quay-control.internal:9902"
key_file = "/run/secrets/quay-control-key"   # or key, or QUAY_CONTROL_KEY
cache = "/var/lib/quay/revision.toml"
# node = "gateway-1"                         # the default is the host name
# variables = ["ORDERS_*", "HMAC_PARTNER"]   # what published revisions may read of the environment
# tls = {ca_file, cert_file, key_file}       # private authorities and a client certificate; the files reload
```

`QUAY_CONTROL_URL`, `QUAY_CONTROL_NODE`, `QUAY_CONTROL_KEY` (or `QUAY_CONTROL_KEY_FILE`), `QUAY_CONTROL_CACHE` and `QUAY_CONTROL_VARIABLES` set the same without a file section. `control` and `QUAY_CONSUL_KEY` cannot both supply the routes.

Only `quay control` needs PostgreSQL credentials. It stores drafts in `quay_resources`, published snapshots in `quay_revisions` and the active revision number in `quay_state`. Nodes serve requests from memory.

A gateway asks for the active revision when it starts and then waits for the next one with a long poll, so a publication reaches it at once. It applies a revision like a [reload](#operating): requests in flight finish on the old one, and a revision it cannot apply, such as one that names a file it lacks, is reported and the previous one stays. A gateway that restarts meanwhile starts on the cached revision. It tries the rejected one again after a reload or a change of its own file, and takes the next one published. It writes each revision it applies to `cache`. If the control plane cannot be reached when the gateway starts, it starts on that file, and it keeps serving the last revision for as long as the control plane is away. `quay check` reads the cache instead of asking.

A gateway only takes a revision that is newer than the last one it saw, so a control plane that lags behind cannot take it back. Numbers count within an **epoch**, which each answer names in `Quay-Epoch`. When PostgreSQL is restored from a backup, the numbers go on from a lower one, and the gateways keep what they run and warn. Look at the restored draft and revision, then run `quay ctl new-history` once: it begins a later epoch, and the gateways take the active revision whatever its number. Gateways from before epochs do so if they are connected at that moment; restart the others.

Secrets are not stored in the control plane. HMAC key secrets and `api_key.store.token` must be `${NAME}` references, which each gateway fills from its own environment, or the `_file` settings; the control plane rejects a secret written out. `${NAME}` works in any other value too, such as an address that differs by region.

Whoever publishes chooses which variables are read and where they go, such as into the address of a cluster. A gateway therefore rejects a revision that refers to a setting of quay's own, such as `QUAY_CONTROL_KEY`, or to a variable that a secret in its own file refers to (if it cannot tell, as when a reference without quotes stands for several lines of the file, it rejects every revision that refers to a variable); the control plane, which does not see that file, reports the first kind as a problem of the draft. List the other variables that revisions may read in `control.variables`: exact names, a prefix with `*`, or `[]` for none. Without the list, a revision may read all other variables of the gateway's process, and the gateway warns and names those that it does read. A revision may also name any file that the gateway can read in a `_file` setting; run gateways as a user that can read no more than they need.

### Running the control plane

Set `QUAY_SERVER` on [Deck](https://github.com/luminyra/deck#deploy) to the root of `quay control`. Set `ward.app` below to Deck's operator app ID. For a separate Ward app, also set `QUAY_APP` on Deck to its ID. In a shared app, restrict accepted roles to `quay.viewer`, `quay.editor` and `quay.publisher` as shown below.

```toml
[http]
address = ":9902"
# cors_origins = ["https://deck.example.com"]        # for direct cross-origin API calls
# tls = {cert_file, key_file, client_ca_file}         # HTTPS, and certificates from the gateways

[database]
url = "postgres://quay@db:5432/quay"
password = "${QUAY_CONTROL_DATABASE_PASSWORD}"

[ward]
issuer = "https://auth.example.com"
app = "0193a4c2-7d1e-7c3a-9b1f-2a3b4c5d6e7f"   # the console's ward app, in lower case as ward writes it

[[keys]]                              # quay apikey -role node -name gateways
id = "<id>"                           # both as the command prints them
sha256 = "<sha256>"
name = "gateways"
role = "node"

[validation]
discovery = ["consul"]   # the discovery entries that the gateways' files have
shared_store = true      # the gateways have a shared_store
```

| Key | Default | Meaning |
| --- | --- | --- |
| `http.address` | `:9902` | serves the API, `/livez`, `/readyz` and `/metrics` |
| `http.tls` | none | like a [listener's](#listeners) `tls`: HTTPS, and with `client_ca_file` the gateways' certificates |
| `http.cors_origins` | none | origins of the web console, and of any other console that calls this API |
| `http.long_poll` | `30s` | how long a gateway's request for a new revision is held |
| `database` | required | PostgreSQL, as [cask](https://github.com/luminyra/cask)'s `PoolConfig`: `url`, `password`, pool sizes. The schema is created at start |
| `ward` | none | `{issuer, app, jwks_url, jwks}`: sign people in at [ward](https://github.com/luminyra/ward) |
| `ward.viewer_roles`, `ward.editor_roles`, `ward.publisher_roles` | `["quay.viewer", "viewer"]`, `["quay.editor", "editor"]`, `["quay.publisher", "publisher"]` | the roles in `ward.app` that make somebody a viewer, an editor or a publisher; an empty list gives nobody the role |
| `keys` | | `[{id, sha256, name, role, expires_at}]`: keys for the command line, automation and the gateways. Without `ward`, at least one |
| `validation` | | `{discovery, shared_store, shared_max_window}`: what the gateways' files provide, which a revision may use |
| `consul` | none | `{addr, key, token, interval}`: also write the active revision to a Consul KV entry |
| `discovery` | | register in Consul as `quay-control`, like the platform's other services |
| `log`, `telemetry`, `lifecycle` | | as for the gateway |

`QUAY_CONTROL_` variables override the file, such as `QUAY_CONTROL_DATABASE_URL`. Several control planes can share one database; each learns of the others' publications within two seconds.

**Roles.** A caller is a **viewer**, who reads everything; an **editor**, who also changes the draft; or a **publisher**, who also publishes, rolls back and removes gateways from the list. A key carries its role. People sign in at ward's login page from the console, and their roles in the console's ward app say which they are: `quay.viewer`, `quay.editor` or `quay.publisher`, or the plain `viewer`, `editor` or `publisher`. The strongest counts, and someone with none of them is refused. A **node** key lets a gateway fetch revisions and report, and nothing else. The audit log names each change's author: a key as `key:` and its subject, a person by the `preferred_username`, `email` or `name` claim of their token, whichever comes first and does not start with `key:`, else by their subject.

**An app shared by several services.** `ward.app` may be an app for quay alone, or one that the consoles of several services share, so that operators sign in once. In a shared app, give people only the names that start with `quay.`, never `publisher`: every service that takes the plain name would let them publish there too. Once nobody needs the plain names, have the control plane stop taking them:

```toml
[ward]
issuer = "https://auth.example.com"
app = "0193a4c2-7d1e-7c3a-9b1f-2a3b4c5d6e7f"
viewer_roles = ["quay.viewer"]
editor_roles = ["quay.editor"]
publisher_roles = ["quay.publisher"]
```

**Validation.** The control plane checks every revision as a gateway checks its file, with the discovery entries and shared store that `validation` declares. It cannot read the files that a revision names, such as certificates and descriptor sets; a gateway that lacks one rejects the revision and reports it.

**Changes.** Each change to the draft, publication, rollback and removal of a gateway is a command of [writ](https://github.com/luminyra/writ) (`control.PutResource`, `control.DeleteResource`, `control.ImportDraft`, `control.DiscardDraft`, `control.Publish`, `control.Rollback`, `control.ForgetNode`, `control.NewHistory`). It runs in one transaction with its audit entries, so a change that cannot be audited is not made. Editors change one resource at a time with the version they read, and a resource that changed meanwhile is refused as `RESOURCE_STALE`; publications, rollbacks and discards lock the published state and take turns. Waiting gateways and the Consul copy learn of a revision once it has committed. Each command is traced and measured as `writ.call.duration` by operation, and logged: refusals at info level, failures at error level. What gateways report and the Consul copy's progress are written directly.

**Rolling back.** A rollback publishes an earlier revision's document again, but does not bring back the static `api_key.keys` and `hmac.keys` that a publication removed since, alone or with their provider, and a key that was given an earlier expiry since keeps it. The answer, `quay ctl` and the audit log list them as `kept_out`. If a provider of API keys would have none left, its revoked keys stay with an expiry in 1970; one of HMAC keys has no such way, and the rollback is rejected. To give a key back on purpose, add it to the draft, or import the old revision's export, and publish that.

**Consul.** With `consul`, the control plane also keeps a Consul KV entry equal to the active revision's document, checking it every `interval` (`30s`) and after each publication, and rewriting it when it differs. Gateways that read their routes from Consul with `QUAY_CONSUL_KEY` then follow the control plane too, though they do not report what they run.

### quay ctl

`quay ctl` drives a control plane named by `QUAY_CTL_URL` with the key in `QUAY_CTL_KEY`, or `-url` and `-key`:

| Command | Does |
| --- | --- |
| `status` | the active revision, the draft's changes and the gateways' states |
| `list [provider\|client_policy\|cluster\|route\|site_set]` | the draft's resources, each with its version and change |
| `import FILE` | makes the providers, client policies, clusters, routes and site sets of `FILE` (or `-`, standard input) the draft, and shows the diff |
| `export [-revision N]` | prints the draft, or revision `N`, as TOML |
| `diff` | what the draft changes from the active revision, and the problems that block publishing |
| `publish -m MESSAGE` | shows the diff and publishes exactly that draft |
| `revisions` | the revisions, newest first, the active one marked |
| `rollback N [-m MESSAGE] [-force]` | publishes revision `N`'s content, without the keys revoked since, as a new revision and makes it the draft; `-force` discards unpublished changes to the draft |
| `nodes` | each gateway, its state, revision, version and error |
| `new-history [-m MESSAGE]` | after the database was restored: has the gateways take the active revision, whatever its number |

To keep the routes in Git, run `quay ctl import routes.toml && quay ctl publish -m "$COMMIT_MESSAGE"` from CI with a publisher key.

### API

JSON over HTTP under `/v1/`, with `Authorization: Bearer` and a ward access token or a key. Errors are `application/problem+json`, [below](#errors).

| Endpoint | Role | Does |
| --- | --- | --- |
| `GET /v1/login` | none | `{"ward": {"issuer", "client_id"}}` for the console's sign-in, or `{"ward": null}` |
| `GET /v1/me` | viewer | the caller: `{subject, name, role, via}` |
| `GET /v1/overview` | viewer | the active revision, the draft's changes, resource counts, gateways by state and the Consul copy |
| `GET /v1/resources?kind=` | viewer | the draft's resources, of the kinds `provider`, `client_policy`, `cluster`, `route` and `site_set`, with `version` and `change` (`added`, `modified`, or `removed` with the published spec) |
| `GET /v1/resources/{kind}/{name}` | viewer | one resource: `{kind, name, spec, version, updated_by, updated_at}` |
| `PUT /v1/resources/{kind}/{name}` | editor | `{spec, version}`: creates it with version 0, or replaces the version read; 409 when it changed meanwhile |
| `DELETE /v1/resources/{kind}/{name}?version=` | editor | removes it from the draft |
| `GET /v1/draft` | viewer | `{base, sha256, changes, diff, problems}` against the active revision |
| `POST /v1/draft/import?draft_sha256=` | editor | a TOML document becomes the draft; with `draft_sha256`, only if the draft is still the one with this digest |
| `POST /v1/draft/discard?draft_sha256=` | editor | the draft becomes the active revision again; with `draft_sha256`, only if it is still the one with this digest |
| `GET /v1/export?revision=` | viewer | the draft, or a revision, as TOML |
| `POST /v1/revisions` | publisher | `{message, draft_sha256}`: publishes the draft, if it is still the one whose digest the publisher reviewed |
| `GET /v1/revisions?before=&limit=` | viewer | revisions, newest first, with `active` and `next` |
| `GET /v1/revisions/{n}` | viewer | a revision with its document and resources |
| `GET /v1/revisions/{n}/diff?against=` | viewer | its changes against `against`, the previous revision by default |
| `POST /v1/revisions/{n}/rollback?active=` | publisher | `{message, force}`: publishes revision `n`'s content again, with `active` only if that revision is still the active one, without the keys revoked since, which `kept_out` lists as `{provider, type, id, subject, expires_at}`; `expires_at` is set on a key that stays with an expiry it was given since |
| `POST /v1/history` | publisher | `{message}`: begins a new epoch and answers `{epoch, revision}`, for after the database was restored |
| `GET /v1/nodes` | viewer | the gateways: `current`, `behind`, `failing` (rejected the active revision) or `offline` (not heard from for twice the long poll and 30 seconds) |
| `DELETE /v1/nodes/{name}` | publisher | forgets a gateway, which reappears when it next asks |
| `GET /v1/audit?actor=&action=&kind=&name=&from=&to=&before=&limit=` | viewer | who changed what, newest first, all of it or what the [filters](#the-audit-log) pick |
| `GET /v1/node/config?node=&revision=&epoch=&wait=` | node | the active revision as TOML with `Quay-Revision` and `Quay-Epoch`, once it is newer than `revision` of `epoch`; 304 after the wait. Without `epoch`, `revision` is taken to be of the current one |
| `POST /v1/node/report?epoch=` | node | `{node, quay_version, revision, rejected_revision, error, started_at}` |

#### The audit log

`GET /v1/audit` answers `{items, next}`, newest first; give `next` as `before` for the page after, with the same filters. Without filters it lists the whole log. Of several, an entry fits all:

| Parameter | Picks |
| --- | --- |
| `actor` | the changes of one person or key, by the exact name that the log has, such as `key:ci` |
| `action` | `create`, `update`, `delete`, `import`, `discard_draft`, `publish`, `rollback`, `reset_draft`, `forget_node` or `new_history` |
| `kind` | changes to resources of a kind: `provider`, `client_policy`, `cluster`, `route` or `site_set` |
| `name` | changes to what has exactly this name, a resource or a gateway |
| `from`, `to` | changes from a time on, and before one: RFC 3339, or `YYYY-MM-DD` for the start of that day in UTC |

#### Errors

An error is [problem details](https://www.rfc-editor.org/rfc/rfc9457) as [trans](https://github.com/luminyra/trans) writes them, like the errors of the gateway and of the other Luminyra services:

```json
{
  "type": "https://quay.luminyra.dev/problems/role-required",
  "title": "Forbidden",
  "status": 403,
  "detail": "this needs the publisher role; you have editor",
  "code": "PERMISSION_DENIED",
  "details": [
    {
      "@type": "type.googleapis.com/google.rpc.ErrorInfo",
      "reason": "ROLE_REQUIRED",
      "domain": "quay.luminyra.dev",
      "metadata": { "required": "publisher", "role": "editor" }
    }
  ]
}
```

Act on the `reason`, which does not change; `detail` is for people, in English, and the web console has its own words for each reason. `quay ctl` prints the detail with the reason after it.

| Reason | Status | `code` | When | `metadata` |
| --- | --- | --- | --- | --- |
| `INVALID_BODY` | 400 | `INVALID_ARGUMENT` | the body is not the JSON that the endpoint takes | |
| `INVALID_PARAMETER` | 400 | `INVALID_ARGUMENT` | a query parameter, or a report's `node`, is malformed | `parameter` |
| `SPEC_REQUIRED` | 400 | `INVALID_ARGUMENT` | a resource without `spec` | |
| `VERSION_REQUIRED` | 400 | `INVALID_ARGUMENT` | a removal without the version that was read | |
| `MESSAGE_REQUIRED` | 400 | `INVALID_ARGUMENT` | a publication without a message | |
| `UNAUTHENTICATED` | 401 | `UNAUTHENTICATED` | no token or key, or one that is wrong or has expired | |
| `NO_ROLE` | 403 | `PERMISSION_DENIED` | a person with none of the roles that `ward` lists | |
| `ROLE_REQUIRED` | 403 | `PERMISSION_DENIED` | the caller's role does not allow this | `required`, `role` |
| `ENDPOINT_NOT_FOUND` | 404 | `NOT_FOUND` | no such path under `/v1/` | |
| `UNKNOWN_KIND` | 404 | `NOT_FOUND` | a resource path with another kind | |
| `RESOURCE_NOT_FOUND` | 404 | `NOT_FOUND` | the draft has no such resource | `kind`, `name` |
| `REVISION_NOT_FOUND` | 404 | `NOT_FOUND` | no such revision | `revision` |
| `GATEWAY_NOT_FOUND` | 404 | `NOT_FOUND` | no gateway of that name | `name` |
| `NOTHING_PUBLISHED` | 404 | `NOT_FOUND` | a gateway asks before the first revision | |
| `METHOD_NOT_ALLOWED` | 405 | `UNIMPLEMENTED` | the path takes other methods, which `Allow` lists | `allow` |
| `RESOURCE_EXISTS` | 409 | `ALREADY_EXISTS` | a new resource whose name is taken | `kind`, `name` |
| `RESOURCE_STALE` | 409 | `ABORTED` | the resource changed since it was read | `kind`, `name` |
| `NO_CHANGES` | 409 | `FAILED_PRECONDITION` | the draft, or the revision to go back to, is the active one | `revision` on a rollback |
| `DRAFT_CHANGED` | 409 | `ABORTED` | the draft is not the one that was reviewed | |
| `ACTIVE_CHANGED` | 409 | `ABORTED` | a rollback names another `active` revision than the one that is | `active` |
| `UNPUBLISHED_CHANGES` | 409 | `FAILED_PRECONDITION` | a rollback without `force` would discard changes to the draft | |
| `BODY_TOO_LARGE` | 413 | `RESOURCE_EXHAUSTED` | the body is larger than 1 MiB | `limit` |
| `CONFIGURATION_REJECTED` | 422 | `INVALID_ARGUMENT` | a gateway would refuse the configuration | |
| `KEYS_UNAVAILABLE` | 503 | `UNAVAILABLE` | ward's keys cannot be fetched to check a token | |

A rejected configuration has a second detail, `{"@type": "quay.luminyra.dev/ConfigurationProblems", "problems": [{kind, name, field, message}]}`. A failure of the control plane itself is 500 with the `code` `INTERNAL` and no reason; its cause is in the log alone. A provider's secret that was written out instead of referred to is not repeated in the error or the log.

A resource's `spec` has the keys of the configuration file, as in its `[[routes]]`, `[[clusters]]`, `[[client_policies]]`, `[[site_sets]]` or `[[auth.providers]]` table, with durations as strings such as `"5s"`.

## Operating

**Reload.** quay reloads when the `-config` file (or the Consul key, or the control plane's active revision) changes, on `SIGHUP` and on `POST /reload`. Requests in flight finish on the configuration they started with. An invalid configuration is logged, shown in `/status`, and the previous one stays. Rate limiter buckets survive for rules that did not change, as do JWKS caches, HMAC nonces and upstream connection pools. Changes to certificates are picked up on their own; other files that the configuration names (keys, secrets) are read again on `SIGHUP`.

**Shutdown.** On `SIGTERM` or `SIGINT` readiness fails, quay waits `lifecycle.drain_delay`, stops accepting and lets requests finish within `lifecycle.shutdown_timeout` (30s). See [srv](https://github.com/luminyra/srv) for the other `lifecycle` keys.

**Binary upgrade** (not in containers):

```toml
upgrade = { enabled = true, pid_file = "/run/quay.pid", ready_timeout = "1m" }
```

Replace the binary and send `SIGUSR2`. The new process inherits the listening sockets; once it is ready the old one drains. No connection is refused. Rate limiter buckets and nonces start empty in the new process.

**Telemetry.** `telemetry = {otlp_endpoint, otlp_insecure, otlp_logs, trace_sample_ratio, metric_interval, prometheus}`; `otlp_logs` sends log records to the collector as well, linked to their traces. With an OTLP endpoint, each request gets a span and its trace context is propagated to the backend. Prometheus metrics include `http_server_request_duration_seconds` and `rpc_server_call_duration_seconds` by route, `proxy_upstream_errors_total` and `proxy_upstream_retries_total` by cluster, and `quay_route_requests_total` by route (`http_route`), cluster (`proxy_upstream_cluster`), `quay_rollout` (`canary`, `split` or `route`, see [Gradual rollout](#gradual-rollout)), status (`http_response_status_code` or `rpc_grpc_status_code`) and `error_type`, `quay_limits_refusals_total`, see [Limits](#limits), and `quay_client_refusals_total`, see [Client versions](#client-versions). Per-attempt upstream durations are not recorded, because lane does not report attempts. Each route's response cache reports `cache_requests_total` by `cache_result` (`hit` or `miss`), `cache_evictions_total`, `cache_entries` and `cache_cost` with `cache_name` set to the route, and each circuit breaker `resil_breaker_state` and `resil_breaker_transitions_total` with `resil_policy` set to the route ([obs](https://github.com/luminyra/obs)); a reload reports only the routes it keeps. `load_shedding` reports `resil_shedder_usage_ratio`, and the Go runtime metrics (`go_*`) are always there.

## Deploying on Kubernetes

The image is built from the workspace root: `make image`.

quay reads EndpointSlices, so it needs a service account that may `list` and `watch` them:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata: {name: quay}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: quay}
rules:
  - apiGroups: [discovery.k8s.io]
    resources: [endpointslices]
    verbs: [list, watch]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: quay}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: quay}
subjects: [{kind: ServiceAccount, name: quay}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: quay}
data:
  quay.toml: |
    listeners = [{ name = "public", address = ":8080" }]
    admin.address = ":9901"                 # probes and metrics; the rest stays loopback only
    lifecycle.drain_delay = "5s"
    discovery.cluster.k8s.port = "grpc"     # the Service port named "grpc"

    [[auth.providers]]
    name = "users"
    jwt = { issuer = "https://id.example.com", audience = ["api"], oidc = true }

    [[clusters]]
    name = "orders"
    protocol = "h2c"
    discovery = { discoverer = "cluster", service = "orders" }

    [[routes]]
    name = "orders"
    cluster = "orders"
    transcode = { services = ["shop.order.v1.OrderService"], grpc = true }
    plugins.auth.providers = ["users"]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: quay}
spec:
  replicas: 2
  selector: {matchLabels: {app: quay}}
  template:
    metadata: {labels: {app: quay}}
    spec:
      serviceAccountName: quay
      terminationGracePeriodSeconds: 40
      containers:
        - name: quay
          image: quay:dev                # your registry's tag
          args: [-config, /etc/quay/quay.toml]
          ports: [{name: http, containerPort: 8080}, {name: admin, containerPort: 9901}]
          livenessProbe: {httpGet: {path: /livez, port: admin}}
          readinessProbe: {httpGet: {path: /readyz, port: admin}}
          volumeMounts: [{name: config, mountPath: /etc/quay}]
      volumes: [{name: config, configMap: {name: quay}}]
```

Mount the ConfigMap as a directory, not with `subPath`, so that edits reach the pod and reload. Do not expose port 9901 through the public Service. For another namespace, set `discovery.*.k8s.namespace` and bind the Role there.

## Deploying with Consul

Discover services through the local agent:

```toml
discovery.consul.consul = { addr = "http://127.0.0.1:8500", token = "${CONSUL_HTTP_TOKEN}" }

[[clusters]]
name = "orders"
protocol = "h2c"
discovery = { discoverer = "consul", service = "orders" }
```

Only instances that pass their checks are used. The token needs `service:read` and `node:read`.

ward, bell, lark, pier, till and weir register themselves in Consul while they are ready through their `[discovery]` section, and a gateway through its [`[registration]`](#registration). [`examples/platform`](examples/platform) runs quay in front of them on one machine, with Consul, and checks that they find each other. [`examples/chain`](examples/chain) runs an app on them, with mast too, and checks what its users get, pay and hear, also while services are killed.

The configuration itself can also live in Consul KV, and quay reloads when the key changes:

```sh
consul kv put quay/config @quay.toml
QUAY_CONSUL_KEY=quay/config QUAY_CONSUL_ADDR=http://127.0.0.1:8500 quay
```

`QUAY_CONSUL_TOKEN` supplies the ACL token. A `-config` file and `QUAY_` variables, if given, override the document. Anyone who can write that key controls the gateway, so protect it with ACLs.

## Performance

Apple M4 (10 cores), Go 1.27.3.

`make bench`: one request through `Gateway.ServeHTTP` to a local HTTP/1.1 upstream, serial, median of 5; the upstream and the connection to it are included.

| Route | Time | Memory | Allocations |
| --- | ---: | ---: | ---: |
| public | 30.5 µs | 12.9 KB | 87 |
| API key, three rate limits, concurrency cap | 32.2 µs | 13.4 KB | 93 |

End to end on the same machine: a closed-loop Go load generator (8 gRPC connections, 10 s after 2 s warm-up), quay and one backend as separate processes, access log off, no errors.

| Request | 1 caller | 64 callers |
| --- | --- | --- |
| gRPC direct to the backend | 29,400 req/s, p50 32 µs, p99 71 µs | 200,600 req/s, p50 0.23 ms, p99 1.3 ms |
| gRPC through quay with an API key | 9,200 req/s, p50 103 µs, p99 254 µs | 27,400 req/s, p50 2.1 ms, p99 7.1 ms |
| HTTP/JSON transcoded by quay | 7,000 req/s, p50 118 µs, p99 491 µs | 26,000 req/s, p50 2.5 ms, p99 4.0 ms |
| gRPC through a bare `httputil.ReverseProxy`, for scale | 10,500 req/s, p50 91 µs, p99 195 µs | 20,900 req/s, p50 2.8 ms, p99 9.9 ms |

The cost against a direct call is that of proxying HTTP/2 with `net/http`; the load generator, the gateway and the backend also share the cores.

The HTTP/JSON row above predates the removal of the internal connection that transcoded calls used to cross. Before and after that change, in a Linux VM on the same machine, with the backend, quay (`GOMAXPROCS=4`) and the load generator pinned to separate cores, medians of 3 runs of 6 s:

| Transcoded request | before | after |
| --- | ---: | ---: |
| 64 callers | 15,000 req/s, p99 13 ms | 23,000 req/s, p99 10 ms |
| 256 callers | 24,000 req/s, p99 23 ms | 40,000 req/s, p99 16 ms |

Runs vary by a quarter at 256 callers. Passed-through gRPC, whose path did not change, showed no difference.

## Development

`make check` runs formatting, module, vet, race and coverage checks (at least 92%); `make help` lists the targets. Tests start real gRPC backends from `internal/testbackend`.

`internal/app` assembles the process with [ioc](https://github.com/luminyra/ioc), as the other Luminyra services do: `wiring.go` provides the telemetry, discovery, load shedding, shared store, gateway and admin state, and `Service`, which [srv](https://github.com/luminyra/srv) runs. The container closes them in reverse order of building when quay stops.
