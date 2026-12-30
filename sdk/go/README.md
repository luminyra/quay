# Quay control plane for Go

Import `github.com/luminyra/quay/sdk/go` as `quay`. This module uses the standard
library. Stable releases use the directory-prefixed tag `sdk/go/vX.Y.Z`. Install
a released version with:

```sh
go get github.com/luminyra/quay/sdk/go@v0.1.0
```

It calls [quay control](../README.md#control-plane). For normal app requests,
configure the gateway URL on the SDK of the service being called.

## Inspect a draft

Pass the control plane URL **before** `/v1`, including any gateway prefix.
Use HTTPS. HTTP is supported on loopback for local development. Load the raw
token from a secret store. With an empty token only `Login(ctx)` is available
to discover the sign-in configuration.

```go
import (
    "context"

    "github.com/luminyra/quay/sdk/go"
)

func inspect(ctx context.Context, base, token string) (quay.DraftView, error) {
    control, err := quay.New(base, token, nil)
    if err != nil {
        return quay.DraftView{}, err
    }
    return control.Draft(ctx)
}
```

- A **viewer** can call `Me`, `Overview`, `Resources`, `Resource`, `Draft`,
  `Export`, `Revisions`, `Revision`, `Diff`, `Audit` and `Nodes`. Start history
  with `quay.Page{Limit: 50}`. If `page.Next != nil`, pass `*page.Next` as
  `Before` on the next call. Export revision zero for the draft TOML.
- An **editor** can also use `PutResource(ctx, resource, version)` with zero
  for a new resource or the current version for an edit. `DeleteResource`
  requires a positive version. `ImportDraft` accepts TOML bytes.
  `DiscardDraft` discards the shared draft for everyone.
- A **publisher** can also publish, roll back and forget a node. Show
  `draft.Changes`, `draft.Diff` and `draft.Problems` for review. Keep
  `draft.SHA256` with that review. On explicit approval call
  `control.Publish(ctx, message, reviewedSHA256)`. If the draft changed,
  request review again. Reserve forced rollback for a deliberate override.
  `Rollback` does not bring back keys that were revoked since: show
  `revision.KeptOut`. Call `NewHistory` only after the control plane's database
  was restored to an earlier state.
- Use a **separate node client** for gateway synchronization. Call
  `PollConfig(ctx, name, revision, 30*time.Second)`. A 304 returns
  `NotModified` with no error. For new TOML, validate and apply `Document`
  before advancing the local revision. Use `ReportNode` to report the result.

The default HTTP timeout is 90 seconds. Supply an HTTP client for a custom
transport or timeout. Allow enough time for a long poll. Redirects are refused.
The SDK does not schedule retries. Inspect `*quay.Error` with `errors.As` for
the HTTP status, code, detail and structured problems. After an ambiguous
write, check the draft or revision history before deciding to retry.

## Edit a resource

These collections work on the shared draft. A viewer can call `List(ctx)`
and `Get(ctx, name)`. An editor can call `Create(ctx, spec)`, `Update(ctx, item)`
and `Delete(ctx, name, version)`. To inspect a published revision, pass each
entry of `revision.Resources` to its matching collection's `Decode(resource)`.

| Collection | Spec | Settings |
| --- | --- | --- |
| `control.Providers()` | `ProviderSpec` | JWT, Ward, API key, HMAC or mTLS authentication |
| `control.ClientPolicies()` | `ClientPolicySpec` | Client version sources and per-platform upgrade rules |
| `control.Clusters()` | `ClusterSpec` | Static endpoints, discovery, health, balancing, connection and TLS |
| `control.Routes()` | `RouteSpec` | Matches, splits, headers, retries, transcoding and plugins |
| `control.SiteSets()` | `SiteSetSpec` | Ordered site actions and body limits |

```go
func addEcho(ctx context.Context, control *quay.Client) (quay.DraftItem[quay.ClusterSpec], error) {
    return control.Clusters().Create(ctx, quay.ClusterSpec{
        Name: "echo", Protocol: "h2c",
        Endpoints: []quay.Endpoint{{Address: "127.0.0.1:50051"}},
        HealthCheck: &quay.HealthCheck{Type: "grpc", Interval: "2s"},
    })
}

func changeTimeout(ctx context.Context, control *quay.Client) (quay.DraftItem[quay.RouteSpec], error) {
    routes := control.Routes()
    item, err := routes.Get(ctx, "echo-rest")
    if err != nil {
        return item, err
    }
    item.Spec.Timeout = "7s"
    return routes.Update(ctx, item)
}
```

- Create uses version zero. Update replaces the entire spec, checks the name
  and sends the item's positive version. Keep the returned version for future
  edits or deletion. On HTTP 409, fetch again and review concurrent changes.
  List includes removed items with their published spec and version zero.
  Review the draft before publishing. Editing alone never publishes.
- Use duration strings such as `"2s"` and RFC 3339 timestamps. Set
  `ForwardCredential` to a pointer to false for an explicit override.
  Typed writes reject literal HMAC secrets and API store tokens. Use
  `${PARTNER_SECRET}` or a file on each gateway.
- Typed reads reject unknown spec keys to prevent accidental data loss on
  replacement. For newer configurations use `Resources`, `Resource` and
  `PutResource` with the complete spec map. Typed writes may omit settings
  equal to their zero value. Use `Export` for the original draft TOML.
