# quay in front of ward, lark, pier and till

[`quay.toml`](quay.toml) is a reference configuration for one public entry to the Luminyra platform services:

| Host | Service | Who checks the caller |
| --- | --- | --- |
| `auth.example.com` | [ward](https://github.com/luminyra/ward): HTTP/JSON on `:8080`, gRPC on `:9090` | ward (public route) |
| `api.example.com` | [lark](https://github.com/luminyra/lark): HTTP/JSON under `/v1` on `:8080`, gRPC `lark.chat.v1.ChatService` on `:9090` | quay, with the `ward` provider |
| `pay.example.com` | [till](https://github.com/luminyra/till): HTTP/JSON under `/v1` on `:8080`, gRPC `till.payment.v1.*` on `:9090` | quay, with the `ward` provider |
| `ws.example.com` | [pier](https://github.com/luminyra/pier): WebSocket on `:7001` | pier (public route) |
| `:7000` | pier: raw TCP on `:7000`, forwarded as it is | pier |

`platform_test.go` loads the file as `quay check` does, so it stays valid as quay changes. Run `go test ./examples/platform` in the quay repository.

## The whole platform on one machine

[`compose.yaml`](compose.yaml) runs quay in front of ward, lark, pier, bell, weir, till, mast, crate and murmur, with coffer and atoll beside ward, Consul, PostgreSQL, NATS, Mailpit, SeaweedFS as crate's object storage, an OpenTelemetry Collector and Jaeger, and a fake Stripe for till. Each service registers its address in Consul while it is ready, through the `[discovery]` section of its configuration and [disc/consul](https://github.com/luminyra/disc); bell and weir call ward at `disc:///ward`, coffer and atoll at `disc:///ward-http`, ward calls coffer at `disc:///coffer`, and quay's gRPC, WebSocket and weir clusters follow Consul. The services call each other with mutual TLS and [service identities](#service-identity). Every call carries its trace to Jaeger. The images build from the Luminyra workspace root, so they run the local code of every library.

```sh
./up.sh      # secrets, certificates, a ward app named Demo, the configurations under local/, then everything
./check.sh   # discovery, routing, one trace across bell and ward, payments and their receipts, withdrawal on stop, service identity, files and posts
```

| Address | What |
| --- | --- |
| `http://auth.localhost:8080` | ward, through quay |
| `http://api.localhost:8080` | lark, for the users of the Demo app |
| `ws://ws.localhost:8080`, `localhost:7000` | pier, WebSocket and raw TCP |
| `http://models.localhost:8080` | weir |
| `http://pay.localhost:8080` | till, for the users of the Demo app |
| `https://127.0.0.1:18080` | ward's admin API, with `ADMIN_TOKEN` from `local/secrets.env` |
| `https://127.0.0.1:18081` | bell's API for backends, with `Authorization: Bearer $BELL_KEY` |
| `https://127.0.0.1:18082` | till's API for backends, with `Authorization: Bearer $TILL_KEY` |
| `https://127.0.0.1:18083` | coffer's credential API |
| `http://flags.localhost:8080` | mast's edge API, for the users of the Demo app |
| `https://127.0.0.1:18084` | mast's API, with `Authorization: Bearer $MAST_OPERATOR`, or `$MAST_KEY`, the app's, which changes nothing |
| `http://files.localhost:8080` | crate, for the users of the Demo app |
| `http://feed.localhost:8080` | murmur, for the users of the Demo app |
| `http://localhost:8333` | SeaweedFS, crate's storage: the files themselves, at addresses that crate signed |
| `https://127.0.0.1:18085` | crate's API for backends, with `Authorization: Bearer $CRATE_KEY` |
| `https://127.0.0.1:18086` | murmur's API for backends, with `Authorization: Bearer $MURMUR_KEY` |
| `http://127.0.0.1:12111` | the fake Stripe: its payment and Checkout pages and its control API |
| `http://127.0.0.1:8500` | Consul: the services and their checks |
| `http://127.0.0.1:16686` | Jaeger: the traces |
| `http://127.0.0.1:8889/metrics` | the metrics of every service, through the OpenTelemetry Collector |
| `http://127.0.0.1:8025` | Mailpit: the mail |
| `127.0.0.1:9901` | quay's `/status` and `/metrics` |

The ports are those of [`ports.sh`](ports.sh). When another program has one of them, or to run a second platform from another checkout, give others in the environment, or in a file `.env` in this directory, which `up.sh`, `check.sh` and `docker compose` all read:

```sh
# .env
COMPOSE_PROJECT_NAME=second   # containers, images and volumes of its own; luminyra without it
PORT_CONSUL=28500
PORT_PUBLIC=28080             # quay; also a part of ward's issuer, http://auth.localhost:28080
```

The `https` addresses serve mutual TLS: give curl `--cacert local/certs/ca.pem --cert local/certs/check.pem --key local/certs/check.key`.

[`config/`](config) holds the configurations, with `@NAME@` where `up.sh` puts the secrets it made (`local/secrets.env`) and the app it created (`local/app.env`). bell has the Demo app, its key, mail server and template in its database: `up.sh` signs in as an operator of bell's console, `bell-ops`, and sets them up by the calls that the console makes. `local/bell.env` has the key. mast has the app and its read-only key in its database too, set up with the operator's key, and `local/mast.env` has that key. lark, crate and murmur have it from [`config/lark-setup.toml`](config/lark-setup.toml), [`config/crate-setup.toml`](config/crate-setup.toml) and [`config/murmur-setup.toml`](config/murmur-setup.toml), which `up.sh` moves into their databases once with `lark import`, `crate import` and `murmur import`. Running `up.sh` again after pulling a newer `compose.yaml` adds the secrets and databases of new services to what `local/` and the volumes already hold, and starts each service whose configuration changed in a new container. `docker compose --profile stripe down -v && rm -rf local` starts over.

[`examples/chain`](../chain) checks the same services from an app's side: signing in, calling models, being charged and told, and what happens when each of them stops.

### Payments: a fake Stripe, or Stripe's test mode

till takes the Demo app's top-ups (USD, 5.00 to 500.00) and subscriptions to two plans, Pro (15.00 a month, 14 days' trial, users may choose it) and Team (49.00 a month). By default it pays through `stripe`, till's [`stripe-fake`](https://github.com/luminyra/till#a-fake-stripe-for-local-platforms): a fake of Stripe's API, **never for production**, that keeps everything in memory and posts Stripe's signed events to till inside the network. Its pages make the flows clickable:

- a PaymentIntent's client secret opens at `http://127.0.0.1:12111/pay/<client secret>`, where Stripe.js would be: pay with a test Visa, decline, or go through 3-D Secure;
- the `checkout_url` of a Checkout payment or subscription is `http://127.0.0.1:12111/checkout/<session>`: pay or decline, then on to `success_url`;
- `POST /fake/payment_intents/<id>/confirm`, `/fake/checkout/sessions/<id>/complete` or `/expire` and `/fake/subscriptions/<id>/renew` do the same from scripts, and renew a subscription for its next period.

```sh
set -a; . local/secrets.env; set +a
curl -s http://127.0.0.1:18082/v1/payments -H "Authorization: Bearer $TILL_KEY" \
  -d '{"customerId":"user-1","purpose":"PURPOSE_TOP_UP","amount":2000,"currency":"USD","idempotencyKey":"t-1","flow":"FLOW_CHECKOUT","successUrl":"http://localhost/paid"}'
# open its checkoutUrl, pay, then:
curl -s http://127.0.0.1:18082/v1/customers/user-1/balances/USD -H "Authorization: Bearer $TILL_KEY"
```

The fake forgets everything when its container restarts; till's poller then finds the old Stripe objects missing. Disputes, payouts and refunds that settle later are not simulated. till polls Stripe every 5 seconds here, for what no event settled after 15.

The app, its plans and Stripe are in till's database, where `up.sh` puts them once with `till import` from [`config/till-setup.toml`](config/till-setup.toml). till stays with the Stripe account that it was set up with: to go from the fake to test mode or back, delete till's database first, as `up.sh` then says.

**Stripe's test mode.** With a key of your account's test mode, till pays through Stripe itself:

```sh
STRIPE_SECRET_KEY=sk_test_... ./up.sh
```

`up.sh` refuses live keys. It finds the active prices with the lookup keys `luminyra_demo_pro` and `luminyra_demo_team`, or makes them, with their products; starts `stripe-cli` (Compose profile `stripe`), whose `stripe listen` forwards the account's events to till through quay inside the network, so that till needs no public address; and gives till the signing secret of `stripe listen --print-secret`. The key goes to `local/stripe-cli.env`, which `stripe-cli` reads. Pay with Stripe's test cards, from Stripe.js with the client secrets or on the Checkout pages, which are Stripe's own. `check.sh` then pays one top-up with `pm_card_visa` through Stripe's API. Run `up.sh` without the variable to go back to the fake. This mode has not been run against a real account yet.

`check.sh` shows:

1. quay, ward, bell, lark, pier, weir, till, mast, crate, murmur, coffer and atoll each pass their Consul check, and so does `ward-http`, ward's HTTP listener;
2. quay routes `auth.localhost` to ward, `api.localhost` to lark, `pay.localhost` to till, `flags.localhost` to mast, `files.localhost` to crate and `feed.localhost` to murmur, where a client cannot make a post past the app, and its `ward-grpc` and `till-grpc` clusters hold the `ward:9090` and `till:9090` that Consul reports;
3. a notification sent to bell is planned with a call to ward, and Jaeger has one trace with the spans of both;
4. a top-up made with till's backend key for a ward user is paid on the fake's payment page, succeeds through Stripe's webhook and credits the customer, and bell, which reads till's events with its `[till]` section, puts the receipt in the customer's inbox and mails it to Mailpit; another is paid on its Checkout page, which sends the customer on to `success_url`; a Pro subscription becomes active once its first invoice is paid, and its renewal is billed and paid. With Stripe's test mode, one top-up is paid with a test card;
5. `docker compose stop bell` takes bell out of Consul before it stops, and `start` brings it back;
6. while ward is stopped, bell's breaker for ward opens and its plans fail fast, and once ward is back in Consul bell plans notifications again; `resil_breaker_transitions_total` at `:8889` counts the changes;
7. ward answers plain HTTP with 400 and refuses a TLS caller without a certificate; it issues coffer a service token for `spiffe://luminyra.internal/coffer` by the client credentials grant, and none for a wrong secret; its principal lookups refuse check's certificate (403), pass coffer's to the user check (401 for a token it does not know), and refuse atoll's certificate with coffer's token; and coffer, asked with a token ward does not know, asks ward over `disc:///ward-http` and refuses (403, not 503), in one trace across both;
8. a release at mast turns a flag on for the app, whose read-only key reads it and is refused a release (403), and the payment of step 4 is among mast's events;
9. a file uploaded for the customer of step 4 goes to the storage, is downloaded from there and is in a post of theirs, and once ward deletes the customer, the post and the file are gone.

### Service identity

`up.sh` makes a certificate authority of the platform's own in `local/certs`, for local runs only, and issues ward, bell, lark, weir, till, mast, crate, murmur, coffer, atoll and quay each a certificate whose URI is `spiffe://luminyra.internal/<service>` and whose DNS name is the service's, plus one for `check.sh`. Compose mounts each service's own at `/run/certs`, and the `[identity]` section of its configuration ([seal/workload](https://github.com/luminyra/seal/tree/main/workload)) turns it on:

- Their listeners serve mutual TLS only, and know the calling service by its certificate. Clients reach them by service name, through Consul or Compose, and check that the certificate names that service.
- ward also issues service tokens: coffer and atoll trade their names and secrets, `COFFER_SERVICE_SECRET` and `ATOLL_SERVICE_SECRET` in `local/secrets.env`, for short-lived tokens at `/oauth2/token`, which they send in `Service-Authorization`, beside the user's `Authorization`; ward keeps only the secrets' SHA-256. Only coffer and atoll may look principals up at ward's `/v1/authz/`, and a certificate and token must name the same service.
- quay presents its certificate to ward, lark, till, mast, crate, murmur and weir (`upstream_tls`) and fetches ward's keys with it (`ward.jwks_tls`). Inside the network quay also answers to `auth.localhost` and `pay.localhost`, through which Stripe's events reach till.
- pier keeps no `[identity]` here, because it would also ask the clients of its WebSocket and TCP listeners for certificates: it fetches ward's keys through quay at the issuer. lark's requests from pier come over NATS and need no certificate.

### Files and posts

crate and murmur do not know each other. The Demo app's backend is to check a post's files and to delete those that no post has any more: [`examples/chain`](../chain#files-in-posts) has one that does. So quay has no route here to make a post at murmur or to delete a file at crate. Both read ward's events of deleted users from NATS.

SeaweedFS keeps the files in a volume on this machine, and its key, made by `up.sh`, may read, write and list crate's bucket alone. Browsers send files straight to it, so they need the CORS rules that crate's README gives for [the bucket](https://github.com/luminyra/crate#the-bucket).

## Running it in your own network

The names `ward`, `lark` and `pier` are those of the services in one Compose project or one Kubernetes namespace. Start each service from its own repository's deployment (`deploy/compose.yaml` in ward and lark, the README in pier), on a network that quay joins, then:

1. Make a signing secret, base64 of 32 bytes or more, and give it to quay as `/run/secrets/quay-identity`, and the same string to the services that read the identity headers (the `auth.gateway_secrets` of lark and till, the `gateway_secrets` of ward's SDK in your services) and to pier's `auth.identity.secret`:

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
- **The principal lookups stay inside.** Coffer and atoll ask ward's `/v1/authz/` from inside the network. With `[identity]`, as in `config/ward.toml`, ward refuses everyone else, quay included. Without it, as in `quay.toml`, whoever reaches the path with a good access token may ask, so the `ward-authz` route sends it where ward has nothing, and callers get a 404.
- **Client addresses.** List quay's addresses in ward's `http.trusted_proxies`, so ward's rate limits count clients, not quay. mast's `http.trusted_proxies` does the same for its limits on events of visitors, who otherwise share one.
- **The keys.** The `ward` provider fetches `/.well-known/jwks.json`, which holds the keys of access tokens alone, and accepts only tokens of type `at+jwt` whose audience is one of `apps`. `jwks_url` fetches them at ward's internal address.

## lark, pier and till behind quay

- lark receives the bearer token (a `ward` provider forwards it) and the signed `Identity-*` headers: subject, app, session, device, platform, roles, organization and client address. A service that trusts quay checks them with [ward's SDK](https://github.com/luminyra/ward/tree/main/sdk) (`gateway_secrets`, the same base64 string) or with [`seal/pass`](https://github.com/luminyra/seal/tree/main/pass) and the decoded bytes, instead of verifying the token again.
- till's routes take users' requests alone, with the token and the signed identity, as lark's do (till's `auth.gateway_secrets`). Backends call till inside the network with their `till_sk_` keys. Stripe's webhook, `/stripe/webhook`, reaches till directly (here from the fake or `stripe listen`); in production, either expose that path on a public route of its own, as till checks Stripe's signature, or give Stripe till's address another way.
- pier's WebSocket route is public because pier verifies the token itself, from the `Authorization` header or, for browsers, the `access_token` query parameter, which quay's access log masks. `stream_timeout` bounds how long one connection lives; pier's clients reconnect.
- pier's raw TCP connections go through a TCP listener, which forwards bytes without looking at them. pier's webhook listener and lark's `/hooks/ward` are for ward alone and stay off the public routes.
