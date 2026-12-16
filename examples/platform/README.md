# quay in front of ward, lark and pier

[`quay.toml`](quay.toml) is a reference configuration for one public entry to the Luminyra platform services:

| Host | Service | Who checks the caller |
| --- | --- | --- |
| `auth.example.com` | [ward](https://github.com/luminyra/ward): HTTP/JSON on `:8080`, gRPC on `:9090` | ward (public route) |
| `api.example.com` | [lark](https://github.com/luminyra/lark): HTTP/JSON under `/v1` on `:8080`, gRPC `lark.chat.v1.ChatService` on `:9090` | quay, with the `ward` provider |
| `ws.example.com` | [pier](https://github.com/luminyra/pier): WebSocket on `:7001` | pier (public route) |
| `:7000` | pier: raw TCP on `:7000`, forwarded as it is | pier |

`platform_test.go` loads the file as `quay check` does, so it stays valid as quay changes. Run `go test ./examples/platform` in the quay repository.

## The whole platform on one machine

[`compose.yaml`](compose.yaml) runs quay in front of ward, lark, pier, bell and weir, with Consul, PostgreSQL, NATS, Mailpit, an OpenTelemetry Collector and Jaeger. Each service registers its address in Consul while it is ready, through the `[discovery]` section of its configuration and [disc/consul](https://github.com/luminyra/disc); bell, lark and weir call ward at `disc:///ward`, and quay's gRPC, WebSocket and weir clusters follow Consul. Every call carries its trace to Jaeger. The images build from the Luminyra workspace root, so they run the local code of every library.

```sh
./up.sh      # secrets, a ward app named Demo, the configurations under local/, then everything
./check.sh   # discovery, routing, one trace across bell and ward, withdrawal on stop
```

| Address | What |
| --- | --- |
| `http://auth.localhost:8080` | ward, through quay |
| `http://api.localhost:8080` | lark, for the users of the Demo app |
| `ws://ws.localhost:8080`, `localhost:7000` | pier, WebSocket and raw TCP |
| `http://models.localhost:8080` | weir |
| `http://127.0.0.1:8500` | Consul: the services and their checks |
| `http://127.0.0.1:16686` | Jaeger: the traces |
| `http://127.0.0.1:8889/metrics` | the metrics of every service, through the OpenTelemetry Collector |
| `http://127.0.0.1:8025` | Mailpit: the mail |
| `127.0.0.1:9901` | quay's `/status` and `/metrics` |

[`config/`](config) holds the configurations, with `@NAME@` where `up.sh` puts the secrets it made (`local/secrets.env`) and the app it created (`local/app.env`). `docker compose down -v && rm -rf local` starts over.

`check.sh` shows:

1. ward, bell, lark, pier and weir each pass their Consul check;
2. quay routes `auth.localhost` to ward and `api.localhost` to lark, and its `ward-grpc` cluster holds the `ward:9090` that Consul reports;
3. a notification sent to bell is planned with a call to ward, and Jaeger has one trace with the spans of both;
4. `docker compose stop bell` takes bell out of Consul before it stops, and `start` brings it back;
5. while ward is stopped, bell's breaker for ward opens and its plans fail fast, and once ward is back in Consul bell plans notifications again; `resil_breaker_transitions_total` at `:8889` counts the changes.

## Running it in your own network

The names `ward`, `lark` and `pier` are those of the services in one Compose project or one Kubernetes namespace. Start each service from its own repository's deployment (`deploy/compose.yaml` in ward and lark, the README in pier), on a network that quay joins, then:

1. Make a signing secret, base64 of 32 bytes or more, and give it to quay as `/run/secrets/quay-identity`, and the same string to the services that read the identity headers (lark's `auth.gateway_secrets`, the `gateway_secrets` of ward's SDK in your services) and to pier's `auth.identity.secret`:

   ```sh
   openssl rand -base64 48 > quay-identity
   ```

2. Replace `01J9ZQ4M3V6B7N8P9R0S1T2U3W` in `auth.providers[0].ward.apps` with the IDs of your ward apps, and `example.com` with your domains.

3. Check and run:

   ```sh
   quay check -config quay.toml
   make image   # in the quay repository, inside the Luminyra workspace: quay:dev
   docker run --network <network> -p 8080:8080 -p 7000:7000 \
     -v ./quay.toml:/etc/quay/quay.toml:ro -v ./quay-identity:/run/secrets/quay-identity:ro \
     quay:dev
   ```

Terminate TLS on the `public` listener (`tls:` with certificate files or `acme:`) or in a load balancer in front of quay; ward's refresh cookie is `Secure`, so browsers send it over HTTPS only.

## ward behind quay

- **Its own host.** ward's refresh token is a `__Host-` cookie with `Path=/`, so browsers send it to every path of ward's host. Give ward a host of its own, such as `auth.example.com`, rather than a path under your API's, so the cookie reaches ward alone.
- **CORS stays ward's.** ward allows the origins of each app (`:setAllowedOrigins`) and answers preflight requests itself. The `ward` route therefore has no `cors` plugin: quay passes `Origin`, the preflight, `X-Ward-App`, `Cookie` and `Set-Cookie` through unchanged. Adding `cors` there would answer preflight requests in quay's name with a fixed list.
- **Client addresses.** List quay's addresses in ward's `http.trusted_proxies`, so ward's rate limits count clients, not quay.
- **The keys.** The `ward` provider fetches `/.well-known/jwks.json`, which holds the keys of access tokens alone, and accepts only tokens of type `at+jwt` whose audience is one of `apps`. `jwks_url` fetches them at ward's internal address.

## lark and pier behind quay

- lark receives the bearer token (a `ward` provider forwards it) and the signed `Identity-*` headers: subject, app, session, device, platform, roles, organization and client address. A service that trusts quay checks them with [ward's SDK](https://github.com/luminyra/ward/tree/main/sdk) (`gateway_secrets`, the same base64 string) or with [`seal/pass`](https://github.com/luminyra/seal/tree/main/pass) and the decoded bytes, instead of verifying the token again.
- pier's WebSocket route is public because pier verifies the token itself, from the `Authorization` header or, for browsers, the `access_token` query parameter, which quay's access log masks. `stream_timeout` bounds how long one connection lives; pier's clients reconnect.
- pier's raw TCP connections go through a TCP listener, which forwards bytes without looking at them. pier's webhook listener and lark's `/hooks/ward` are for ward alone and stay off the public routes.
