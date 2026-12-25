# quay console

The web console of quay's control plane (`quay control`): a single-page application that edits routes, clusters and auth providers as a draft, shows the diff the gateways would receive, publishes it as a revision, rolls back, and watches the gateways. It signs in at [ward](https://github.com/luminyra/ward) or with a control plane key. It is a static site, built and deployed apart from quay.

## Build

Node.js 24 and pnpm 12:

```sh
pnpm install --frozen-lockfile
pnpm build          # dist/
pnpm lint && pnpm types:check && pnpm test
```

`pnpm look` serves the console over made-up data, without a control plane (`look/mock.ts`), and `pnpm test:browser` builds that and opens every page in a browser, in both languages and schemes and at three widths, through [axe](https://github.com/dequelabs/axe-core), and does what people come to do; it needs `pnpm exec playwright install chromium` once.

`make web` and `make web-check` in quay's root do the same. For live reloading against a running control plane, `QUAY_CONTROL=http://127.0.0.1:9902 pnpm dev` serves the console and proxies `/v1/` to it; a `public/config.json` naming a server (ignored by git) calls that server instead, which needs `http://localhost:5173` in its `http.cors_origins`.

## Code

The console is assembled from open-source parts. Its shell, tables, forms, dialogs and overview parts are [@luminyra/console](https://github.com/luminyra/theme/tree/main/console), which it shares with [ward's](https://github.com/luminyra/ward/tree/main/web) and [weir's](https://github.com/luminyra/weir/tree/main/web). Those parts are not in this repository: a change to one is made there, and `package.json` names the commit it comes from. `src/components` holds what only this console has. It has their [look](https://github.com/luminyra/theme#console-look), from `console.css` of the [Luminyra theme](https://github.com/luminyra/theme): white cards on a cool page, between a white sidebar and top bar. The overview says which gateways, changes and mirror need somebody, and shows no traffic, which the control plane does not know: each gateway has it at `/metrics`. Flows of requests are the package's `FlowGraph`: `src/lib/topology.ts` reads what leads where from the configuration, `src/lib/changes.ts` what a draft changes in it, and `src/lib/match.ts` picks a route for an address as the gateway does. The sidebar folds to icons and carries the draft's count of unpublished changes; the header has a search menu (on [cmdk](https://cmdk.paco.me), Ctrl K or ⌘K) that jumps to any page or resource, the light and dark toggle and a user menu for language, scheme, theme color and signing out, and data tables become cards on a phone. Its components are [shadcn/ui](https://ui.shadcn.com) on [Base UI](https://base-ui.com), from that package, drawn with the theme under its palette: one violet, which a user may swap for another theme color, amber for what waits, and red only for failures and removals, each in light and dark. Text is IBM Plex Sans, bundled from [Fontsource](https://fontsource.org), with system CJK fonts after it; configuration (names, paths, TOML and diffs) is set in monospace.

Pages are routed by [TanStack Router](https://tanstack.com/router) in the URL's hash, each its own chunk; the API is read through [TanStack Query](https://tanstack.com/query), which refreshes every list after a change; tables are [TanStack Table](https://tanstack.com/table) in shadcn's data table, revisions and the audit log paged by the API's `before` cursor. Forms are [react-hook-form](https://react-hook-form.com) validated by [zod](https://zod.dev); text is in `src/locales/en.json` and `zh.json`, served by [i18next](https://www.i18next.com). Toasts are [sonner](https://sonner.emilkowal.ski), icons [Lucide](https://lucide.dev), and transitions [Motion](https://motion.dev).

A resource's page edits its common settings in a form and the whole resource as TOML, read and written by [smol-toml](https://github.com/squirrelchat/smol-toml). Both edit the same spec, whose keys are quay's configuration keys: the form patches the spec it was opened with and keeps every key it has no field for (`src/lib/spec.ts`). Saving sends the version that was read, so a change made meanwhile is reported rather than overwritten; problems the control plane finds are shown beside the fields they are in. The diff view (`src/components/diff-view.tsx`) reads the control plane's unified diff (`src/lib/diff.ts`) and numbers each side's lines. Publishing sends the digest of the draft that was reviewed.

`src/features` holds a folder per page, `src/components` the parts pages share, and `src/lib` the API client, ward sign-in and the spec, TOML and diff logic that `pnpm test` covers.

## In bridge

[bridge](https://github.com/luminyra/bridge), the console of all services, shows these pages too. It installs this directory from git as `quay-console` and imports `quay-console/embed` (`src/embed.tsx`): the whole console without its frame, and a card for its first page (`src/features/embed`). bridge signs the operator in at ward; a control plane key counts only where the console stands alone. [Embedding a console](https://github.com/luminyra/theme/blob/main/console/README.md#embedding-a-console) says how the two fit together. `src/app.tsx` and `src/main.tsx` are of the console that stands alone.

## Sign in

The console asks the control plane (`GET /v1/login`) whether it takes ward's tokens. If it does, the console signs in at ward as an OpenID Connect public client: the authorization code flow with PKCE (`S256`), `state` and `nonce`, the endpoints discovered from `<issuer>/.well-known/openid-configuration` (`lib/ward` of `@luminyra/console`). The tokens stay in the tab's sessionStorage; the access token is refreshed a minute before it expires, and signing out goes through ward's `end_session_endpoint`. In ward, the control plane's app (its `ward.app`) needs:

- the console's address, such as `https://console.example.com/`, as a redirect URI and a post-logout redirect URI; ward sends the browser back there with the code in the query, and the pages live in the hash;
- the console's origin among its allowed origins, since the browser calls the token endpoint;
- users with one of the roles `quay.viewer`, `quay.editor` or `quay.publisher`, or the plain names, which [an app shared with other services must not use](../README.md#running-the-control-plane). Viewers read; editors change the draft; publishers also publish, roll back and forget gateways. The console hides what a role cannot do. A user with none of them is told so.

Opened without a session, the console goes straight to ward and comes back to the page asked for. Its own sign-in page shows only when signing in failed, after signing out, when the control plane has no `ward`, and at `/#/sign-in`.

Without ward, or as a fallback at `/#/sign-in`, sign in with a control plane key (`qcp_…`), which the console keeps for the tab, or on the device when asked.

## Configure

`config.json`, beside `index.html`, names the control plane the console calls:

```json
{ "server": "https://control.example.com" }
```

A server with a path, such as `https://example.com/control/`, prefixes the API's paths. Without the file, or without `server`, the console calls its own origin: put the console and the control plane's `/v1/` behind one reverse proxy and no CORS is involved. A console on another origin needs that origin in the control plane's `http.cors_origins`:

```toml
[http]
cors_origins = ["https://console.example.com"]
```

`look_domain`, optional, is the domain above ward and the consoles of a deployment, such as `example.com`, and the same in all of them and in ward's configuration. What is picked in one console, the language, the theme color and the light or dark scheme, and the language or the scheme picked on ward's login page, are then [those of all](https://github.com/luminyra/theme/tree/main/console#one-look-in-all-of-a-deployments-consoles). Without it each console keeps its own.

## Deploy

Upload `dist/` and a `config.json` to any static host or CDN, or run the nginx image:

```sh
docker build -t quay-console .
docker run -p 8081:80 -e QUAY_CONTROL=https://control.example.com -e QUAY_WARD=https://auth.example.com quay-console
```

The image writes `config.json` from `QUAY_CONTROL` and the optional `LOOK_DOMAIN` at start and serves the console with the headers below; `QUAY_WARD` is ward's origin, which the console fetches discovery and tokens from. On another host, set them yourself:

- `Content-Security-Policy: default-src 'self'; img-src 'self' data: https://images.luminyra.dev; style-src 'self'; script-src 'self'; connect-src 'self' https://control.example.com https://auth.example.com; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`, with the control plane's and ward's origins in `connect-src`;
- `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff` and `X-Frame-Options: DENY`;
- `Cache-Control: no-cache` for `index.html`, `no-store` for `config.json`, and a long immutable lifetime for `assets/`, whose names carry their content hash.

The console needs neither `'unsafe-inline'` nor `'unsafe-eval'`, for the same reasons as weir's: Base UI is told not to inject styles and the package's `console.css` holds the one rule it would have, sonner's stylesheet is bundled and patched not to inject itself (`patches/sonner@2.0.8.patch`), zod validates without compiling code, and Motion sets styles through the DOM. Motion moves nothing when the system asks for reduced motion.

Serve it over HTTPS: the token you sign in with travels in every request's `Authorization` header.
