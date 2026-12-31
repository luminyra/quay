# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.28.0] - 2027-01-01

Released as `v0.28.0`.

### Added

- A rollback takes `active`, the revision that is expected to be the active one, and importing or discarding the draft takes `draft_sha256`, both in the query. When someone else published or changed the draft meanwhile, they answer 409 with `ACTIVE_CHANGED` or `DRAFT_CHANGED` instead of undoing work that nobody reviewed. Without them, nothing changes.

## [0.27.2] - 2027-01-01

Released as `v0.27.2`.

### Fixed

- A published document may not refer to a variable that the gateway's own file uses and whose value has a user but neither a scheme nor a port, such as `token@consul`.

## [0.27.1] - 2027-01-01

Released as `v0.27.1`.

### Changed

- A request whose method, host or announced trailer name is invalid is answered with 400, and one whose headers are larger than an HTTP/2 upstream accepts with 431, instead of 502.
- Request trailers that HTTP forbids, and those with the name of a forwarding header or of one that the route's `request_headers` sets or removes, are not passed on.
- `GET /config` also masks the values in the query of an address, and header rules whose name has `pass`, `credential`, `session` or `signature` in it.

### Fixed

- `circuit_breaker` and outlier ejection count a gRPC upstream again that gives up long before the deadline that the client set. For one that hangs, set `response_header_timeout`.
- A slow upload or a stream that happens to be the probe of a `circuit_breaker` no longer keeps the route closed to others after `cooldown`.

### Security

- A request with trailers on a route with `retry` could crash the gateway when an attempt failed while the body was still arriving.
- `circuit_breaker` and outlier ejection no longer count requests that fail for what the client did: an invalid method, host or trailer, headers too large for the upstream, or a body that it does not send or a response that it does not take in time.
- A published revision may not refer to a variable that the gateway's own file uses for the user, password or query of an address.
- The log of an `external_auth` service or API key store that cannot be reached leaves out its address, which may hold credentials.

### Dependencies

- Requires `lane v0.8.1` and `resil v0.8.3`.

## [0.27.0] - 2026-12-31

Released as `v0.27.0`.

### Changed

- A request body that arrives so slowly that the route's time runs out is answered with 408 instead of 504.
- quay acts on a request's `Connection` header before the route's policies. The headers it names are neither read by a policy nor passed on, except those that say where a request came from.
- Trailers of an HTTP/1 request that its `Trailer` header does not announce are dropped.
- `quay control` refuses to start with a key of `examples/control` unless `http.address` is a loopback address.

### Security

- What `external_auth` grants with `upstream_headers` always reaches the backend, and a client's header or trailer that spells such a name with `_` for `-` does not.
- `circuit_breaker` no longer counts what a client brings about: its own `Grpc-Timeout` or `Connect-Timeout-Ms`, or a slow request body. Neither does outlier ejection.
- `GET /config` masks every setting that is a secret, `control.key` and the credentials in `shared_store.nats.url` among them, and the user and password of any address.
- A gateway refuses published revisions that refer to variables when it cannot tell which variables the secrets in its own file refer to, and finds them also beside references without quotes.
- `examples/platform` and `examples/chain` let only operators make weir keys of their own, and the chain grants weir's default application no models, so that users cannot call models past the app that charges for them.

### Dependencies

- Requires `lane v0.8.0`.

## [0.26.0] - 2026-12-31

Released as `v0.26.0`.

### Added

- `control.variables` names the environment variables that published revisions may read on a gateway. Without it they still work, and the gateway warns which ones a revision reads; set it before publishers and operators are different people.
- `quay ctl new-history` and `POST /v1/history` have the gateways take the active revision after the control plane's database was restored to an earlier state. Migration `0003_epoch.sql` adds an epoch, which `Quay-Epoch` carries beside `Quay-Revision`.

### Changed

- A rollback no longer brings back static API and HMAC keys that were revoked since, or an expiry that was shortened since. The answer, `quay ctl rollback` and the audit log list them as `kept_out`.
- `examples/platform` and `examples/chain` run without the fake Stripe, which till no longer has. The platform takes payments through Stripe's test mode with `STRIPE_SECRET_KEY`, or none; the chain grants credit instead, and its README says what it no longer covers.
- Gateways take a newer revision only, never an older one from a control plane that lags behind. After restoring the database, run `quay ctl new-history`.

### Fixed

- A gateway starts on its cached revision when it cannot apply the active one, instead of exiting, and reports why. A rejected revision no longer keeps the gateway's own file from reloading; it is tried again on a reload.

### Security

- Published revisions cannot refer to quay's own settings and secrets, such as `${QUAY_CONTROL_KEY}`, or to the variables behind secrets in the gateway's file. A gateway that runs such a revision keeps its cached one only if that does not refer to them either, so publish a revision without them before upgrading.

## [sdk 0.1.0] - 2026-12-31

Released as `sdk/v0.1.0`.

### Added

- sdk: The first release of `github.com/luminyra/quay/sdk`, a client of the control plane with typed resources, revisions and nodes.

## [0.25.0] - 2026-12-30

Released as `v0.25.0`.

### Added

- Route exact SNI matches to TLS passthrough targets on a shared HTTPS listener. Restart to change mappings.

### Changed

- Validate optional Consul settings, bound JSON decoding and keep HTTP status mapping in the control port.

## [0.24.0] - 2026-12-29

Released as `v0.24.0`.

### Added

- Reload discovery sources, trusted proxies, log level, HTTP site rules, body limits and file-based TLS certificates. Preview changes and inspect pending restart fields in the admin API.
- Add and drain named listeners at runtime when binary upgrade and Consul registration are disabled.
- Bind listeners to named site sets with ordered rules. Manage site sets alongside routes in PostgreSQL through the control API and `quay ctl`, including draft validation, publication and rollback.

## [0.23.1] - 2026-12-29

Released as `v0.23.1`.

### Dependencies

- [`quay`](https://github.com/luminyra/quay/compare/v0.23.0...v0.23.1) updates its Go module dependencies, including `memo v0.9.4`, `resil/nats v0.1.2`, `seal v0.11.0`, `trans v0.8.1`.

## [0.23.0] - 2026-12-29

Released as `v0.23.0`.

- Add per-listener HTTP site routing, static sites, redirects and loopback proxy destinations.

## [0.22.0] - 2026-12-28

Released as `v0.22.0`.

### Changed

- The management pages now live in [Deck](https://github.com/luminyra/deck/tree/main/modules/quay).

## [0.21.0] - 2026-12-27

Released as `v0.21.0`.

### Changed

- Web console: a route, a cluster, a provider and a revision open in a dialog over the list, each with an address of its own. The list keeps its filters and its place. What was typed there and not saved is asked about before it is lost.

## [0.20.0] - 2026-12-27

Released as `v0.20.0`.

### Before you deploy

- The control plane's `0001_init` changes in place: the audit log gains indexes. A database made by v0.18.0 or v0.19.0 fails cask's checksum check. Stop the control plane, back the database up and run this before the new version starts:

  ```sql
  BEGIN;
  CREATE INDEX quay_audit_actor ON quay_audit (actor, id);
  CREATE INDEX quay_audit_action ON quay_audit (action, id);
  CREATE INDEX quay_audit_kind ON quay_audit (kind, id);
  CREATE INDEX quay_audit_name ON quay_audit (name, id);
  CREATE INDEX quay_audit_at ON quay_audit (at);
  UPDATE cask_migrations SET checksum = 'c8c983c2272e79703f924c60e33784ef6fdfd8c177feebe12d423f6dfa14d376' WHERE version = 1;
  COMMIT;
  ```

  An older control plane does not start on it. To go back, set the checksum to `0252d1c2896c78c6637ec595b98a50e5d09243d41c30146c5aedefb068d431bd` again; the indexes do no harm. Gateways keep the revision they have meanwhile.

### Added

- `GET /v1/audit` of the control plane takes [`actor`, `action`, `kind`, `name`, `from` and `to`](README.md#the-audit-log), and pages through what they pick. Without them it lists the whole log, as before.
- The web console's audit log is filtered by who, action, kind, name and days, and the filters are in its address.
- The web console can be embedded in [deck](https://github.com/luminyra/deck), one console for all services: `web/` is a package that exports its pages and a card for deck's first page. By itself it works as before.
- examples/chain gives weir the key of another app at ward, and sees that `weir check` names the app and that no application is linked to it.
- examples/chain kills a flag while its app is turned off at mast, and sees that reach the app's backend.
- `examples/platform` takes other ports of the machine, and another Compose project: `PORT_CONSUL` and the like in the environment or in `.env`. The defaults stay.
- examples/chain runs pier, lark and atoll too, and checks that till, crate and murmur start without NATS, that a deleted agent leaves its chat and is disconnected, that mast takes reports and drops no event of a type it does not know, and that weir, crate, murmur, lark and atoll make up for a deletion they missed.
- `ward.viewer_roles`, `ward.editor_roles` and `ward.publisher_roles` of the control plane name the roles in the ward app of `ward.app` that make somebody a viewer, an editor or a publisher. The defaults take `quay.viewer`, `quay.editor` and `quay.publisher` besides `viewer`, `editor` and `publisher`, so nothing changes until you set them. In an app that several services share, give people only the new names, and [stop taking the plain ones](README.md#running-the-control-plane): a `publisher` there could publish in every service. An older control plane refuses the three settings: take them out before going back.

- `limits` bounds what clients may do at the gateway as a whole, whatever route they ask for: `max_requests`, `max_requests_per_ip` and the rate `per_ip`. `max_connections` and `max_connections_per_ip` of a listener bound its connections. All are off by default. See [Limits](README.md#limits).
- `max_concurrency_per_subject` of a route bounds the requests in progress of one caller, so that one cannot use up `max_concurrency`.

### Changed

- **Behavior change:** a refused request no longer waits for the rest of its body. A client that does not send it is answered within 2 seconds and disconnected; before, each such client held a connection for as long as it liked. The same goes for an answer of a backend that did not wait for the body. Uploads that somebody reads take as long as they take.
- A connection of a proxy in `trusted_proxies` on the same machine is reset when the proxy left it or did not send the rest of a body. An ordinary end takes a port for 30 seconds or more, and with enough of them the machine has none left.
- Several drafts imported into the control plane at once, or a draft imported while a resource is saved, follow one another. One of them failed with a 500.
- **Behavior change:** an HTTP/1 client that sends nothing of a body for a minute while a backend waits for it is disconnected, by `limits.body_idle_timeout`. It held the connections on both sides until the route's timeout. Uploads that go on, however slowly, and answers are not affected.
- A request body of at most 16 KiB with a `Content-Length` is read before the backend is asked, for 30 seconds at most, and then the answer is 408. A client that leaves in the middle no longer costs a connection to the backend.
- **Behavior change:** `rate_limit.per_ip` counts IPv6 clients by /56 too, with three times the `rate` and `burst`. The 256 /64s of one home had a limit each.
- `rate_limit.per_ip` is applied before `rate_limit.global`. What one address is refused no longer counts for the route as a whole, so that one address can no longer use up the limit of everybody.
- The request log has at most `access_log.refused_per_second` lines a second, 10 by default, of requests that were refused with a 4xx or 503, and one line a minute with how many it left out. `0` logs them all, as before.
- `examples/chain` and `examples/platform` give weir, till, bell, lark, crate, murmur and atoll a key of their app at ward that only reads, `rk_`. weir, till and atoll take no other now. `up.sh` makes one for a platform from before; what is in the services' databases already stays.
- `examples/platform` and `examples/chain` set their app and its keys up at mast with an operator's key, as mast has its apps in its database now. A platform from before gets a new key for the Demo app: `up.sh` writes it to `local/mast.env`.
- They set lark, crate and murmur up with `lark import`, `crate import` and `murmur import`, as these have their apps in their databases too. A platform from before needs new databases of the three.
- `examples/platform` and `examples/chain` set till up with `till import`, as its apps and providers are in its database now. A platform from before needs a new database of till's.
- `examples/chain` and `examples/platform` set their app up at bell as an operator of its console: bell keeps apps, channels and templates in its database now, and its configuration has the key of its secrets instead. `up.sh` makes a new bell key for a platform that ran before; its bell database has to be made anew.
- The web console names the roles that it speaks of as the control plane is configured with them by default, such as `quay.viewer`, and no longer the plain ones.

### Fixed

- The number of gateways that are behind is in the color of a warning, as everywhere else in the web console, and no longer in that of a failure. The audit log no longer links a client policy, which has no page.
- The app of `examples/chain` opens its database with `cask/postgres`, so that its first requests after a restart of PostgreSQL do not fail; the checks no longer wait before they make them.
- After a restart of PostgreSQL the first requests to the control plane no longer fail with an internal error: it does not use a pooled connection that the server has closed, with the driver of `cask/postgres`, and begins a transaction again when its connection is lost meanwhile.

## [0.19.0] - 2026-12-26

Released as `v0.19.0`.

### Added

- quay tells systemd when it is ready, if its unit has `Type=notify`: `systemctl start` and `restart` wait for that, and fail if quay does not start.
- `[registration]` lists a gateway in Consul, as `quay`, while it is ready: gateways are told apart by an ID of host name, port and process and by their `node`, and leave Consul before their listeners close. Nothing that the gateway serves waits for Consul, and a Consul that never answers holds up the exit by seconds, less than `docker stop` allows. A binary upgrade registers the new process before the old one leaves. It is off unless `enabled`. `examples/platform` turns it on.
- The control plane answers a handler's panic with 500 instead of closing the connection, and unknown paths and methods under `/v1/` in the form of its other errors.
- `examples/chain`: an example app on ward, weir, till, bell, mast and quay, and a program that checks the chain from signing in to being charged, told and switched, also while services are killed. `examples/chain/run.sh` builds, runs, checks and removes it all. The app charges for model calls with till's `sdk/usage` and weir's `sdk/meter`: it holds what the prompt and the longest answer may cost, takes what weir says the call did cost, and nothing for an answer that weir withheld.
- `examples/chain` has an account at NATS of the example app's own, with a consumer that the platform makes for it in each of ward's, till's and murmur's streams. It reads the events of its own app with their SDKs, and can neither read nor write any other's. The checks hold it to that, and to each event once, over restarts of NATS and with every event sent twice.
- `examples/platform` has mast, behind quay at `flags.localhost`, with till's payments among its events. `up.sh` adds its secrets, certificate and database to a platform that ran before.
- `examples/chain` has crate, murmur and SeaweedFS, and its app lets users post files: it checks with crate that they are uploaded and the author's, and deletes a file once no post has it, over edits, files in several posts, and events that come twice or out of order. Before it deletes one, crate is to say that the file is for posts and murmur that no post has it, so that neither a database restored from a backup nor another backend's posts cost a file that is in use. The checks take a file from its upload into a post, and see it go with the last post and with its user.
- `examples/platform` has crate and murmur, behind quay at `files.localhost` and `feed.localhost`, with SeaweedFS as the object storage. `up.sh` adds their secrets, certificates and databases to a platform that ran before.
- CI runs `examples/chain` on the main branches of all services, every night and for changes to quay or the example, and the integration tests of its app.

### Changed

- lark has an `[identity]` in `examples/platform`: it serves quay and reaches ward with mutual TLS, no longer in plain text and through quay.
- `examples/platform` turns on ward's `authz.enabled` for coffer and atoll, in place of `coffer_origin`, which ward no longer takes. It needs a ward with that setting, whose schema changed too: a platform that ran before starts over, with `docker compose --profile stripe down -v && rm -rf local`.
- `examples/platform/quay.toml`, whose ward has no `[identity]`, keeps ward's `/v1/authz/` from callers outside.
- **Breaking:** the control plane answers errors as `application/problem+json`, like the gateway and the other Luminyra services, instead of `{"error", "code", "problems"}`. Each has a fixed reason in the domain `quay.luminyra.dev`, which the README lists, in place of `code`: `not_found` is now `RESOURCE_NOT_FOUND`, `REVISION_NOT_FOUND` or `GATEWAY_NOT_FOUND`; `exists` `RESOURCE_EXISTS`; `stale` `RESOURCE_STALE`; `no_changes` `NO_CHANGES`; `draft_changed` `DRAFT_CHANGED`; and `dirty` `UNPUBLISHED_CHANGES`. The problems of a rejected configuration are in a detail. Statuses are as before. Replace the control plane, its console and `quay ctl` together; gateways of either version work with either control plane.
- The web console says why a request failed in its own language, by the reason, and so that the server cannot be reached. `quay ctl` prints the reason after the message.
- A gateway takes a 404 for a control plane without a revision only if the control plane says so, and logs any other, such as that of a wrong `control.url`.
- `examples/chain/run.sh` runs groups of checks beside each other where they do not affect each other. It works without a `go.work`.
- The web console is violet until another color is picked, so that one sees which console it is. The crumbs stand in the top bar. The overview's figures stand in a card of their own.
- The web console says how many routes use a cluster or a provider, and which none uses; both are edited, deleted and restored from their row. The gateways begin with how many are up to date.

### Fixed

- `examples/platform/up.sh` starts services whose configuration changed in new containers. quay kept its configuration of before, and answered 404 for services that a newer checkout added, until it was restarted by hand.
- The control plane no longer repeats a provider's secret in an error, or its log, when it was written without quotes or as another type.
- `examples/platform` and `examples/chain` list quay in mast's `http.trusted_proxies`. mast took all visitors for one address, quay's, with one limit on events between them.
- `examples/platform` waits for PostgreSQL to have made the databases before it starts ward, which failed now and then on the first run.

### Security

- An error about the configuration no longer quotes a value that is malformed or lacks its quotation marks, which may be a secret, and one about `shared_store.nats.url` does not quote the address, which may hold a password. The settings that hold secrets are marked as such, so that a log of the configuration would hide them.
- **Breaking:** `telemetry.otlp_endpoint` must be `host:port` or a gRPC target such as `dns:///collector:4317`; one with `http://`, `https://` or a password is refused at the start, without quoting it. A `shared_store.nats.url` needs a scheme or a port, as in `nats://nats` or `nats:4222`: a password in its place was looked up as the name of a server, and the log told it.
- `quay check` finds a malformed `shared_store.nats.url`, such as a host name alone, and so does the start, before it connects to anything. Until now only the attempt to connect did.

## [0.18.0] - 2026-12-24

Released as `v0.18.0`.

### Added

- Client policies: `[[client_policies]]` gives each platform of an app, such as `ios` or `web`, a minimum version, a recommended one and an upgrade URL, and a route names the policy in `plugins.client_policy`. A client names itself in `X-Client-Platform` and `X-Client-Version`, or in the query for WebSocket and event streams; the names can be changed. Below the minimum it gets 426 as `application/problem+json`, or `FAILED_PRECONDITION` over gRPC and gRPC-Web, with the reason `CLIENT_OUTDATED`, the versions and the URL, before authentication and limits; below the recommended version the response says so in `X-Client-Update-Available` and `X-Client-Upgrade-Url`. Requests that name no version or an unknown platform pass unless `unversioned` or `unknown_platform` is `refuse`. The metric `quay_client_refusals_total` counts refusals by route, platform and reason. Routes without a policy are as before.
- The control plane holds client policies as a fourth kind of resource, `client_policy`, in the draft, revisions, API, `quay ctl` and the Consul copy. Upgrade every gateway before you publish a revision that has one: an older gateway rejects it and stays on its revision. The web console does not know the kind yet: it lists changes to a policy with a link that leads nowhere, and keeps a route's `client_policy` when it edits the route; edit policies with `quay ctl import` or the API.
- **Breaking:** the control plane's `0001_init` changes in place: `quay_resources` admits the new kind. A database made by an earlier version fails cask's checksum check. Stop the control plane, back the database up and run this before the new version starts:

  ```sql
  BEGIN;
  ALTER TABLE quay_resources DROP CONSTRAINT quay_resources_kind_check;
  ALTER TABLE quay_resources ADD CONSTRAINT quay_resources_kind_check CHECK (kind IN ('provider', 'client_policy', 'cluster', 'route'));
  UPDATE cask_migrations SET checksum = '0252d1c2896c78c6637ec595b98a50e5d09243d41c30146c5aedefb068d431bd' WHERE version = 1;
  COMMIT;
  ```

- The console's `config.json` takes a `look_domain`, such as `example.com`: the language, the scheme and the theme color picked in one console below it are then those of all, and so are the first two when picked on the login page of a ward with the same `look_domain`. Without it nothing changes. An older console ignores it.
- The console draws where requests go: the routes page as a flow from hosts through routes and clusters to their endpoints, with a table of the same beside it; each route's page as the way of its requests, which follows the form as it is filled in and leads to the setting behind each step; the overview as how far the configuration got, and which host leads to which cluster.
- The draft and each revision show what they do to the ways of requests, before and after, and each setting that changes with its old and new value, above the TOML diff.
- An address pasted into a flow's search says which route takes it, by the gateway's own rules, and offers a new route where none does. A new route can begin with a host, a path or a cluster.
- A revision can be rolled back from the list of revisions, and the dialog lists what that changes. The message of a publish is filled in from the changes.

### Changed

- `examples/platform` configures atoll as its next release needs it: without a template of its own, with the ward app whose users it serves, and with the settings that confirm what atoll no longer assumes. atoll's schema is new, too: in a platform that ran before, drop its database with `docker compose exec postgres psql -U luminyra -d postgres -c 'DROP DATABASE atoll WITH (FORCE)'`, and `up.sh` makes it again.
- The edges of fields and buttons in the web console are lighter and alike, and darken when pointed at or when the system asks for more contrast; a field, its label and the button beside it line up.
- The language, the theme color and the scheme are three buttons in the console's top bar. The user menu no longer has them, and on a phone it shows the picture alone.

### Fixed

- The second and later shares of a split have names for screen readers.
- The console takes over a language and a scheme from its address only when they come with the answer to its own sign-in.
- What the console says about a sign-in at ward that failed is in the language of the page.

## [0.17.0] - 2026-12-23

Released as `v0.17.0`. The control plane's schema is unchanged. Only the console changes; deploy it again.

### Changed

- The console has a new look, shared with ward's: white cards on a cool page, in place of tickets on paper. The overview shows, in place of a large drawing, what waits for somebody, such as a gateway that refused the revision, and the latest revisions; it says where to read the traffic, which the control plane does not know. The sign-in at ward keeps the language and the scheme picked here, and brings back what is picked there.
- The console's shell, tables, forms and dialogs come from `@luminyra/console`, the package Luminyra's consoles share, in place of its own copies. Pages, fields and permissions are the same.

### Fixed

- A list that could not be read says why in place of its rows, and no longer also says that it is empty.
- In the user menu, the arrow keys reach the theme colors.
- A detail page has its heading while it loads, and when it cannot be read.
- A quick second click on the button of a dialog or a form no longer sends it twice.

## [0.16.0] - 2026-12-23

Released as `v0.16.0`. Deploy the console again; the control plane's schema is unchanged.

### Changed

- The web console has the ticket look of ward's console, from `ticket.css` of `@luminyra/theme`: the way around it on a blue field, the page on a white sheet torn along the perforation, and tickets for the overview, routes, clusters, auth providers and revisions. The sign-in page is the same ticket, with quay's lighthouse on its stub. Pages, fields and permissions are the same.

### Fixed

- The web console's loading placeholders show again.
- Line numbers in the web console's diffs and documents are legible, a diff scrolls from the keyboard, and screen readers get one main landmark and a name for every endpoint and key field.
- Rate limits shared by gateways: a call for a new key no longer races with one that moves another key to its next window, which could forget the state of the new one (`resil` v0.8.1).

## [0.15.0] - 2026-12-23

Released as `v0.15.0`.

### Added

- The 503 of an open circuit breaker carries `Retry-After`, the seconds left of its cooldown.

### Changed

- An invalid configuration lists at most 100 problems, and counts the others, those of routes and clusters included. The control plane's list of problems ends with that count.
- The issuer of a `ward` provider must be a URL without user information and of at most 2048 bytes.

### Fixed

- A client that left in the middle of a response counted as a failure of the upstream, so a few of them could open a route's circuit breaker for everyone. Responses that the upstream broke off still count.
- The web console writes dates in the language picked in it, not in the browser's.
- The web console's sidebar has a straight edge in browsers that painted the strip of its rail.

## [0.14.0] - 2026-12-23

Released as `v0.14.0`.

### Changed

- The web console shares the look of ward's v0.23.0: one white sheet on pale blue, a header with search, the color scheme and the user menu, resource settings laid out in rows, tables that become cards on a phone, and theme colors to pick from. The overview opens with the active revision, what waits to be published and the gateways that are current, and lists the recent revisions.
- The web console goes straight to ward when nobody is signed in. Its own sign-in page shows after a failure, after signing out, when the control plane has no `ward`, and at `/#/sign-in`, where a control plane key signs in.

## [0.13.5] - 2026-12-22

Released as `v0.13.5`.

### Fixed

- The connection of `shared_store.nats` survives refused credentials, such as during a rotation, instead of closing for good, which left every replica counting shared limits on its own until a restart.

## [0.13.4] - 2026-12-22

Released as `v0.13.4`.

### Security

- A captured HMAC-signed request can no longer be replayed by holding its body back past the skew window; a request whose body takes longer than that to arrive is refused (seal v0.9.2).

### Changed

- The `http.server.*` metrics no longer carry `server.address` and `server.port`, which came from the client's `Host` header: update dashboards and alert rules that use them (obs/telemetry v0.9.0).

### Fixed

- A client's key that is not valid UTF-8 or holds a NUL no longer trips the shared rate limits' store breaker for everyone, and a call that gives up waiting no longer lets more than the burst through (resil v0.7.2).

## [0.13.3] - 2026-12-21

Released as `v0.13.3`.

### Changed

- Built against the latest Luminyra libraries (cask v0.7.0, codec v0.6.0, conc v0.5.1, conf v0.5.1, conf/consul v0.5.2, disc v0.5.2, disc/consul v0.5.2, disc/k8s v0.2.2, ioc v0.4.0, lane v0.7.1, memo v0.9.2, mint v0.2.1, obs/telemetry v0.8.1, resil v0.7.1, resil/nats v0.1.1, seal v0.9.1, sl v0.7.1, srv v0.8.2, trans v0.7.1, trans/rpc v0.7.1, trans/rest v0.6.1, veto v0.3.3, writ v0.5.0, writ/otelwrit v0.3.0).

### Fixed

- `lane` reports a path with a backslash as `INVALID_PATH` (lane v0.7.1).
- A gRPC call with more than one `authorization` value is refused as unauthenticated (trans/rpc v0.7.1).
- Consul configuration watches start their blocking queries at least a second apart instead of looping when Consul answers early, and a KV response over 1 MiB is refused (conf/consul v0.5.2); a configuration with a func field no longer reports a change on every reload (conf v0.5.1).
- The control plane's refused commands no longer mark their spans as errors, and a failed span's description is its `error.type` (writ/otelwrit v0.3.0).
- A certificate read during an update, such as the Kubernetes `..data` swap, no longer reports a false reload failure, and an expired certificate loses its preference to an unexpired one for the same name (mint v0.2.1).
- The overload shedder follows `GOMAXPROCS` changes and, on Linux, measures against a lower cgroup CPU limit, so it can shed in a container limited to one CPU (resil v0.7.1).


## [0.13.2] - 2026-12-20

Released as `v0.13.2`.

### Fixed

- A gateway no longer falls back to the previous revision for a moment after a publication: the control plane's periodic read of the active revision, when it started before the publication committed, could overwrite the announced revision with the older one, and waiting gateways fetched it until the next read about 2 seconds later. Revision numbers only grow, so an older one is now ignored.
- A reload no longer empties every route's response cache. The settings that key a route's cache, rate limiters and transcoder were fingerprinted with their `%#v` form, which prints the addresses of pointer fields, so each reload saw them as new; the fingerprint now follows pointers.
- SIGHUP, `POST /reload` and `PUT /config` apply a changed configuration once instead of twice.
- A gateway's report with an error cut at 4096 bytes inside a character, or with NUL, no longer fails with 500 because PostgreSQL rejects the text; the error is cut at a character boundary and NUL removed, and the reported version is limited to 128 bytes.
- A gateway reports as rejected the revision whose configuration it failed to apply, instead of the latest one fetched, which it may not have tried yet.
- An identity value with an ASCII control character, such as a line break, is refused like other values that are not printable ASCII (401 and a warning), instead of failing later as an invalid header.
- A ward user whose `preferred_username`, `email` or `name` starts with `key:` can no longer pass for an API key in the audit log; such a name is skipped.
- The control plane's API rejects a JSON body with more after the value with 400 instead of ignoring it.
- The internal gRPC bridge releases a unary call's context when its request cannot be encoded, and a `grpc-status` beyond the range of int32 fails the call as Internal instead of turning into a negative code.
- A TCP listener logs a warning, at most every 10 seconds and with the count, when it refuses connections past `max_connections`.
- Tests wait for the condition instead of sleeping after SIGHUP and after freeing the health route's slot, and use `t.Context()`.

## [0.13.1] - 2026-12-20

Released as `v0.13.1`.

### Changed

- The control plane's commands commit with `writ.CommitTo` from writ v0.4.0 instead of writsql's, which drops writ/writsql and with it dove, dove/outbox, rx and tick from quay's dependencies. Publications and rollbacks tell gateways and the Consul mirror through `writ.OnSuccess` outside the commit layer, instead of cask's `AfterCommit` in the handler; either runs only after the commit. Behaviour is unchanged.
- Requires writ v0.4.0 and writ/otelwrit v0.2.0.

## [0.13.0] - 2026-12-20

Released as `v0.13.0`.

### Changed

- The control plane's changes are commands of writ v0.3.0, each in a file of its own behind one chain: OpenTelemetry tracing and the `writ.call.duration` histogram (otelwrit), a log record per command with refusals at info level, a role check, input validation, and writsql's `CommitTo`, which writes the audit entries the command raised in its transaction. A draft resource is writ's versioned aggregate, so a lost update is both the API's `stale` and `writ.ErrConflict`; publications and rollbacks keep the lock on the state row. Gateways and the Consul mirror hear of a revision after its transaction commits. The API, `quay ctl` and the console are unchanged.
- Discarding the draft reads the active revision in its transaction, holding the state row, so it cannot interleave with a publication.
- Requires writ v0.3.0, writ/writsql v0.3.0 and writ/otelwrit v0.1.0.

## [0.12.1] - 2026-12-19

Released as `v0.12.1`.

### Fixed

- Transcode routes that name the same `descriptor_set` share one parsed registry, and a refresh of an unchanged file neither parses it again nor rebuilds the route's handlers. Before, each route parsed the file on its own every minute: with 24 routes on a 0.5 MB set, quay held about 125 MB of copies and allocated about 300 MB a minute while idle. A file rewritten within two seconds of its last read is read again even if its size and modification time look unchanged, for file systems with coarse timestamps, and a file no route names any more is dropped from the cache on the next reload.
- The image builds from a workspace that holds the private berth repository: berth is left out of the build context and the `go.work` entries missing from it are dropped.

## [0.12.0] - 2026-12-18

Released as `v0.12.0`.

### Changed

- On startup, srv v0.8.1 validates `[lifecycle]` (`LIFECYCLE_*`): when `drain_delay` plus `withdraw_timeout` is not less than `shutdown_timeout` (30s by default), quay exits with a usage error instead of starting with a shutdown that cannot fit its budget. With `[discovery]` announcing and no `withdraw_timeout`, the announce timeout, or 5s, counts as `withdraw_timeout`.
- `quay version`, and the version quay reports, come from `srv.Version`: a binary built without a module version reports its VCS revision, with `+dirty` for a modified working tree, instead of `devel`.
- A panic in a lifecycle component, a dependency check or an ioc service is logged as `conc: task panicked: <value>` with its stack instead of `panic: <value>` (srv v0.8.1, ioc v0.3.1, conc v0.5.0).
- Built against the latest Luminyra libraries: lane v0.7.0 reads `Retry-After` with resil v0.7.0, so a signed value such as `+5` is invalid; disc v0.5.1, disc/consul v0.5.1, disc/k8s v0.2.1 and conf/consul v0.5.1 release their retry timers as soon as they stop; memo v0.9.1 reports a panicking adapter as `conc: task panicked`. Requires srv v0.8.1, ioc v0.3.1, cask v0.6.0, memo v0.9.1, resil v0.7.0, lane v0.7.0, trans v0.7.0, trans/rest v0.6.0, trans/rpc v0.7.0, trans/sse v0.3.1 and trans/ws v0.5.1.

## [0.11.1] - 2026-12-18

Released as `v0.11.1`.

### Fixed

- The gRPC bridge and TCP forwarding recognize the end of a stream with `errors.Is`, so a wrapped `io.EOF` ends it cleanly.

## [0.11.0] - 2026-12-17

Released as `v0.11.0`.

### Added

- A control plane, `quay control`: it keeps the providers, clusters and routes of a fleet of gateways in PostgreSQL as a draft, checks the draft as a gateway would, and publishes it as numbered revisions that never change. Editors change resources with optimistic locking; publishers publish exactly the draft they reviewed, roll back to any revision, and see which revision each gateway runs, or which one it rejected and why. Every change is in an audit log. People sign in with ward and their roles in the console's ward app (viewer, editor, publisher); the command line, automation and gateways use keys made with `quay apikey -role`. With `consul`, the active revision is also kept in a Consul KV entry for gateways that read their routes there. See the README's "Control plane".
- A gateway's `control` section (or `QUAY_CONTROL_URL` and its siblings) takes `auth.providers`, `clusters` and `routes` from a control plane: it long-polls for new revisions and applies them like a reload, reports what it runs, keeps the last revision in `control.cache`, and starts on that file when the control plane cannot be reached. `${NAME}` in a revision is filled from the gateway's environment; the control plane refuses secrets written out.
- `quay ctl` drives a control plane: `status`, `list`, `import`, `export`, `diff`, `publish`, `revisions`, `rollback` and `nodes`, with `QUAY_CTL_URL` and `QUAY_CTL_KEY`.
- The web console in `web/`, a static site deployed apart from the control plane: it signs in with ward (or a key), edits resources in forms or as TOML, reviews the draft's diff, publishes, rolls back, and shows the gateways and the audit log, in English and Chinese.
- Conflicts in the control plane's API carry a `code` (`stale`, `dirty`, …) beside `error`.
- `examples/control` runs a control plane and a gateway that follows it.

### Changed

- `quay apikey` prints the record as TOML; `-role` and `-name` make a control plane key.
- `quay check` with a `control` section checks the cached revision, without asking the control plane.
- Requires cask v0.5.0, disc/consul v0.5.0 and pgx v5.13.0.

## [0.10.0] - 2026-12-16

Released as `v0.10.0`.

### Added

- `ward.jwks_tls = {ca_file, cert_file, key_file}` on a `ward` provider fetches the keys with private authorities and a client certificate, from a ward that serves its platform's services over mutual TLS. The https URL's host is the name the certificate must hold, and the files reload like a cluster's `upstream_tls`.
- `examples/platform` gives every service but lark and pier a certificate of a local authority and a `spiffe://luminyra.internal/<service>` identity: they serve and call with mutual TLS, ward issues coffer and atoll service tokens and lets only them call its delegation API, coffer and atoll join the platform beside ward and reach it through `disc:///ward-http`, quay calls ward, till and weir with its certificate, and `check.sh` checks all of it.
- `examples/platform` runs quay in front of ward, lark, pier, bell and weir on one machine with Docker Compose: each service registers in Consul, quay's gRPC clusters follow it, and `check.sh` checks discovery, routing, one trace across bell and ward, withdrawal on stop and bell's breaker for ward.

## [0.9.0] - 2026-12-16

Released as `v0.9.0`.

- **Breaking:** the configuration is TOML. `-config` names a `.toml` file, the image reads `/etc/quay/quay.toml`, a Consul key holds a TOML document, and `GET /config` on the admin address answers with the effective configuration as `application/toml`. Convert a YAML file key for key: lists of tables become `[[listeners]]`, `[[clusters]]` and `[[routes]]`, durations stay strings such as `"5s"`. A key without a value can no longer be written, so that check is gone; unknown keys are still errors.
- The examples are `examples/quay.toml` and `examples/platform/quay.toml`.
- Require codec v0.5.0, conf v0.5.0, disc v0.4.0, lane v0.6.0, mint v0.2.0, seal v0.7.0, sl v0.7.0, srv v0.7.0 and obs/telemetry v0.7.0, whose configuration types carry TOML keys.

## [0.8.2] - 2026-12-15

Released as `v0.8.2`.

- The agent platform example in the README and the tests uses a neutral `agents` service with `agt_` keys.

## [0.8.1] - 2026-12-15

Released as `v0.8.1`.

- Requires seal v0.6.0, memo v0.7.0 and trans/sse v0.3.0. A test covers that transcoded requests carry their trace context to the gRPC backend.

## [0.8.0] - 2026-12-15

Released as `v0.8.0`.

### Added

- Gradual rollout by identity. `split_by: {identity: subject|org|app|session}` keeps callers on one share of a route's `split` by what quay authenticated, after authentication; requests without the value, such as those of a public route, are drawn at random as before. The hash is stable across replicas and reloads, so a reload that keeps the weights keeps every caller where it was, and raising a share only moves callers onto it.
- `canary` rules per route: `[{cluster, when: {subjects, orgs, apps, roles, org_roles, auth_methods, platforms, headers}}]` send the requests they match to their cluster before `split` or `cluster`; the first matching rule wins, every condition that is set must hold, and any value of a condition matches. They apply to plain, streaming and WebSocket routes, native gRPC and transcoded calls, and reload with the configuration. Identity conditions on a public route, unknown clusters, `auth_methods` other than `jwt`, `api_key`, `hmac` and `mtls`, and `Identity-*` header conditions are configuration errors.
- `quay_route_requests_total` counts the requests that reached a cluster by route, cluster, `quay_rollout` (`canary`, `split` or `route`), status and error type. The access log of a request that a rollout steered has `rollout`, and transcoded requests now log `cluster` and `upstream` too.
- README: [Gradual rollout](README.md#gradual-rollout), with recipes for 5% → 50% → 100% by subject, beta roles, organization allowlists, agents only and client versions.

### Changed

- The response cache keys the requests that a rollout steered by their cluster as well.
- Requires lane v0.5.0 (`lane.WithCluster`).

## [0.7.0] - 2026-12-15

Released as `v0.7.0`.

### Added

- `api_key.store`: look API key records up in the service that issues the keys, instead of listing them under `keys`. quay verifies the key with seal's `APIKeyVerifier`, rejects a wrong prefix or checksum without asking, and sends `GET` to the store's `url` with `{id}` replaced by the key ID and `token` or `token_file` as a bearer token. A 200 carries the record as JSON with the fields of `keys`; 404 and 410 mean unknown or revoked (401); any other answer or a timeout (`timeout`, default 2s) answers 503. The key itself never leaves quay.
- `api_key.cache_ttl`: how long records, and their absence, are cached, which bounds how long a revoked key keeps working (default 1m; negative asks every time).
- README: [Proxying HTTP services](README.md#proxying-http-services) on passing SSE, long polls, chunked streams and WebSocket through unbuffered and choosing `timeout` and `stream_timeout`, with a configuration for an agent platform that serves ward users and API-key agents on an MCP endpoint, a REST API and an executor protocol; how backends tell agents from people by the signed `Identity-Auth-Method`.

## [0.6.0] - 2026-12-15

Released as `v0.6.0`.

- Apply upstream TLS credentials atomically through lane and sign authenticated mTLS identities even when the subject is empty.

- Require Cache-Control public or positive s-maxage on public routes. Update upstream headers and list varying fields in vary before upgrading. Keep responses replica-local, withhold public and external authorization signatures by default, expose signing status and reload upstream TLS snapshots.

## [0.5.0] - 2026-12-15

- Close gateway discovery watches after draining transcoders so a pending Consul request cannot outlive shutdown.
- Update memo and otelmemo. Response caching stays local to preserve per-response freshness and route reload isolation. No shared response storage is enabled.

## [0.4.0] - 2026-12-15

Released as `v0.4.0`.

### Changed

- **Breaking:** `auth.identity.secret` and the content of `secret_file` are base64 (standard or URL-safe, padded or not) of at least 32 bytes, such as `openssl rand -base64 32` makes, and the decoded bytes sign the `Identity-*` headers. quay v0.3.0 signed with the string's own bytes, while ward's SDK (`gateway_secrets`), pier (`auth.identity.secret`) and lark (`auth.gateway_secrets`) decode the same setting as base64, so headers signed by quay did not verify there. One string now configures all of them. A secret that is not base64 or decodes to fewer than 32 bytes is refused with an error naming the setting (a reload keeps the previous one); an empty `secret_file` is refused instead of turning signing off. To upgrade, set the secret to the base64 of the old one (`printf %s "$OLD" | base64`), so that backends that give the old bytes to `pass.NewVerifier` keep working.

## [0.3.0] - 2026-12-15

Released as `v0.3.0`.

### Added

- The `ward` provider accepts the access tokens of a [ward](https://github.com/luminyra/ward) deployment: keys from `<issuer>/.well-known/jwks.json` (or `jwks_url`), typ `at+jwt` only, and the configured `apps` as the audience.
- `types` on `jwt` providers lists the accepted `typ` headers, such as `[at+jwt]`, so that an ID token from the same issuer is not taken for an access token.
- `roles` and `org_roles` in a route's `auth`, next to `scopes`: the caller needs every listed role, from the token's `roles` and `org_roles` claims.
- `auth.identity.secret` or `secret_file` signs the identity headers with seal/pass's `Identity-Signature`; the file is read again on every reload, for rotation.
- `examples/platform`: a reference configuration in front of ward (HTTP and gRPC), lark (HTTP and gRPC) and pier (WebSocket and TCP), validated by a test, with notes on fronting ward's per-app CORS and cookies.
- Route caches, circuit breakers and load shedding report metrics; logs can go to the collector with `telemetry.otlp_logs` (telemetry v0.6.0).

### Changed

- **Breaking:** the identity reaches backends in seal/pass's `Identity-*` headers (`Identity-Subject`, `-App`, `-Session`, `-Device`, `-Platform`, `-Roles`, `-Org`, `-Org-Roles`, `-Scopes`, `-Issuer`, `-Auth-Method`, `-Client-Ip`, `-Signature`) instead of `X-Quay-Subject`, `-Tenant`, `-Scopes`, `-Issuer`, `-Auth` and `-Client-Ip`. Tokens' `org_id`, `roles`, `sid`, `device_id` and `platform` are now passed on; `Identity-Auth-Method` names the kind of provider, not its name. Inbound `X-Quay-*` headers are still removed, and still reserved in the configuration.
- **Breaking:** an identity value that is not printable ASCII, which gRPC metadata cannot carry, rejects the request with 401 instead of being percent-encoded; `api_key` and `hmac` records must have ASCII subjects, tenants and scopes.
- The process is assembled with ioc and run by srv, like ward; resources that fail to close are logged.
- Requires seal v0.4.0.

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
