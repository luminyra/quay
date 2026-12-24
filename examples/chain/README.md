# The platform from an app's side

An example app, Scribe, on the whole platform, and a program that checks the chain from end to end: sign in at ward, call a model through quay and weir, pay with prepaid credit at till, hear of it from bell, and roll out a feature with mast. Then it stops, kills and repeats things, and compares the books.

```sh
./run.sh                  # build, start, check, stop, delete: a few minutes
./run.sh -keep            # the same, but leave it running until Ctrl-C
./run.sh -only login,pay  # some groups: login, pay, models, credit, notify, flags, faults, books
./run.sh clean            # remove what an interrupted run left behind
```

It needs Go, a running Docker and a C compiler, and about 1 GB of memory. It builds ward, weir, till, bell, mast and quay from the repositories beside quay's, with the libraries that the `go.work` there lists; `LUMINYRA_WORKSPACE` names a workspace whose repositories stand in for those that are not beside it. Run it before releasing any of them.

It runs beside [`../platform`](../platform) and anything else: its ports are 27025 to 27173, and its secrets, databases and containers (Compose project `luminyra-chain`) are its own and new each time. Models, Stripe, mail and the chat robot are fakes on this machine; nothing reaches a vendor.

| | |
| --- | --- |
| [`cmd/app`](cmd/app) | The example app. It uses the services' SDKs and public APIs alone. |
| [`cmd/app/billing.go`](cmd/app/billing.go) | How it charges for model calls: [`till/sdk/usage`](https://github.com/luminyra/till/tree/main/sdk#charging-for-usage) holds, takes, retries and recovers, and the app says what weir says a call cost. |
| [`cmd/chain`](cmd/chain) | Starts everything and checks it. `config.go` has every service's configuration, `normal.go` the checks of the working chain, `faults.go` those with services stopped, events repeated and clocks moved. |
| [`compose.yaml`](compose.yaml) | PostgreSQL, NATS and Mailpit, those of `../platform`. |

The services run as processes rather than in the containers of `../platform`, because the checks kill them in the middle of a request and move their clocks over midnight, without touching the machine's. `clock/clock.c` does that on macOS; elsewhere the check of midnight is skipped, and says so.

Logs are in `.run/logs` and the results in `.run/results.json`. Neither is for the repository.

## How the app is allowed in

- **weir.** The app's backend is a machine at ward with the role `weir.usage.read`: it reads what the app's own requests cost and nothing else. The application at weir has `durable_usage`, so that a call's usage is stored before its answer ends. Making its users' weir keys takes `weir.admin`, so that is a second identity, used for nothing else.
- **mast.** It has a read-only key, `mr_`, for its environment, which syncs flags and reports events and cannot publish.
- **till** and **bell** take the app's own keys.
