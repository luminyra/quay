# quay in front of ward, lark and pier

[`quay.yaml`](quay.yaml) is a reference configuration for one public entry to the Luminyra platform services:

| Host | Service | Who checks the caller |
| --- | --- | --- |
| `auth.example.com` | [ward](https://github.com/luminyra/ward): HTTP/JSON on `:8080`, gRPC on `:9090` | ward (public route) |
| `api.example.com` | [lark](https://github.com/luminyra/lark): HTTP/JSON under `/v1` on `:8080`, gRPC `lark.chat.v1.ChatService` on `:9090` | quay, with the `ward` provider |
| `ws.example.com` | [pier](https://github.com/luminyra/pier): WebSocket on `:7001` | pier (public route) |
| `:7000` | pier: raw TCP on `:7000`, forwarded as it is | pier |

`platform_test.go` loads the file as `quay check` does, so it stays valid as quay changes. Run `go test ./examples/platform` in the quay repository.

## Running it

The names `ward`, `lark` and `pier` are those of the services in one Compose project or one Kubernetes namespace. Start each service from its own repository's deployment (`deploy/compose.yaml` in ward and lark, the README in pier), on a network that quay joins, then:

1. Make a signing secret, base64 of 32 bytes or more, and give it to quay as `/run/secrets/quay-identity`, and the same string to the services that read the identity headers (lark's `auth.gateway_secrets`, the `gateway_secrets` of ward's SDK in your services) and to pier's `auth.identity.secret`:

   ```sh
   openssl rand -base64 48 > quay-identity
   ```

2. Replace `01J9ZQ4M3V6B7N8P9R0S1T2U3W` in `auth.providers[0].ward.apps` with the IDs of your ward apps, and `example.com` with your domains.

3. Check and run:

   ```sh
   quay check -config quay.yaml
   make image   # in the quay repository, inside the Luminyra workspace: quay:dev
   docker run --network <network> -p 8080:8080 -p 7000:7000 \
     -v ./quay.yaml:/etc/quay/quay.yaml:ro -v ./quay-identity:/run/secrets/quay-identity:ro \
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
