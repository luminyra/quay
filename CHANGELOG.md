# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.0] - 2026-12-14

Released as `v0.2.0`.

### Added

- Rate limits shared between replicas, with `shared: true` and a NATS
  `shared_store`.
- `circuit_breaker` and `cache` plugins.
- ACME certificates (TLS-ALPN-01) for listeners.
- TCP listeners that forward connections to a cluster.
- `external_auth` asks a service of yours whether a request may pass.
- `PUT /config` on the admin address, off unless `admin.write_token` is set.
- `split_by` keeps a user on one share of a weighted split.

### Changed

- Transcoded calls reach the proxy directly, without an internal HTTP/2
  connection. A unary request costs about 30% less time and 20% fewer
  allocations inside the gateway.
- Requires lane v0.2.0.

## [0.1.0] - 2026-12-14

Released as `v0.1.0`.

### Added

- An API gateway for gRPC and HTTP services, configured by one strictly decoded YAML file, with `quay check`, `quay apikey` and `quay version`.
- Proxying of gRPC, HTTP, WebSocket and Server-Sent Events with lane; DNS, Consul and Kubernetes discovery; TLS termination with SNI and certificate reload, client certificate verification and upstream mTLS.
- JWT, API key, HMAC and mTLS authentication with scopes; verified identity in `X-Quay-*` headers, which clients cannot set.
- Per-route global, per-client and per-subject rate limits, concurrency caps and CORS.
- HTTP/JSON and gRPC-Web transcoding from server reflection or a descriptor set.
- Hot reload from the file, a Consul key, `SIGHUP` or the admin API; graceful shutdown; binary upgrade on `SIGUSR2`.
- A loopback admin listener with health, readiness, Prometheus metrics, status, redacted configuration and reload.
- Errors that quay makes are translated by `Accept-Language`, for HTTP and gRPC clients, with English and Simplified Chinese built in and an `i18n` section for the default language and message files.
