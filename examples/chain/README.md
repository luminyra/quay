# The platform from an app's side

An example app, Scribe, on the whole platform, and a program that checks the chain from end to end: sign in at ward, call a model through quay and weir, spend prepaid credit at till, hear of it from bell, roll out a feature with mast, post files that are at crate to a feed at murmur, and chat at lark, connected through pier. Then it stops, kills and repeats things, and compares the books.

```sh
./run.sh                  # build, start, check, stop, delete: a few minutes
./run.sh -keep            # the same, but leave it running until Ctrl-C
./run.sh -only login,pay  # some groups: login, posts, pay, models, credit, notify, flags, missed, events, faults, books
./run.sh clean            # remove what an interrupted run left behind
```

It needs Go, a running Docker and a C compiler, and about 1 GB of memory. It builds ward, weir, till, bell, mast, crate, murmur, pier, lark, atoll and quay from the repositories beside quay's, with the libraries that the `go.work` there lists; `LUMINYRA_WORKSPACE` names a workspace whose repositories stand in for those that are not beside it. Run it before releasing any of them. CI runs it on the main branches of all of them, every night and for changes here ([`chain.yml`](../../.github/workflows/chain.yml)).

One run at a time: a second one, from any directory, ends before it touches anything. It runs beside [`../platform`](../platform) and anything else: its ports are 27025 to 27222, and its secrets, databases and containers (Compose project `luminyra-chain`) are its own and new each time. Models, mail and the chat robot are fakes on this machine; nothing reaches a vendor.

## What it does not cover

till has no fake payment provider, and its official test modes take an account, so this till is set up without one. The users' credit is granted by the app's backend. Not covered here, and left to till's own tests and to Stripe's test mode, as with `STRIPE_SECRET_KEY` in [`../platform`](../platform):

- a payment, a declined card, an order sent twice, and a refund;
- Stripe's webhook, once, repeated or lost, and that till asks for itself then;
- the events and webhooks that till sends of these. What bell, mast and the app do with them is checked with events that `cmd/chain` publishes by [till's contract](https://github.com/luminyra/till/tree/main/event).

What it checks of payments is that an order is refused as `TILL_UNSUPPORTED` and credits nothing, that a forged event of Stripe's is refused, and that a grant sent several times counts once.

| | |
| --- | --- |
| [`cmd/app`](cmd/app) | The example app. It uses the services' SDKs and public APIs alone. |
| [`cmd/app/billing.go`](cmd/app/billing.go) | How it charges for model calls: [`till/sdk/go/usage`](https://github.com/luminyra/till/tree/main/sdk/go#charging-for-usage) holds, takes, retries and recovers, [`weir/sdk/go`](https://github.com/luminyra/weir/tree/main/sdk/go) says what a call did cost, and the app what it may cost at most. |
| [`cmd/app/posts.go`](cmd/app/posts.go) | How it lets users post files: [`crate/sdk/go`](https://github.com/luminyra/crate/tree/main/sdk/go) says whose a file is and whether it is there, [`murmur/sdk/go`](https://github.com/luminyra/murmur/tree/main/sdk/go) makes the post and tells of deleted ones, and the app deletes what no post has any more, by its own table and by murmur's word. |
| [`cmd/app/nats.go`](cmd/app/nats.go) | How it reads its events from NATS. |
| [`cmd/chain`](cmd/chain) | Starts everything and checks it. `config.go` has every service's configuration, `normal.go` the checks of the working chain, `posts.go` those of posts and files, `missed.go` those of services that start without NATS, of a deleted agent, of events that mast does not know, and of deletions that five services missed, `faults.go` those with services stopped, events repeated and clocks moved, and `events.go` those of an app that reads its own events from NATS. |
| [`compose.yaml`](compose.yaml) | PostgreSQL, NATS, Mailpit and SeaweedFS, crate's storage: those of `../platform`. |

The services run as processes rather than in the containers of `../platform`, because the checks kill them in the middle of a request and move their clocks over midnight, without touching the machine's. `clock/clock.c` does that on macOS; elsewhere the check of midnight is skipped, and says so.

atoll has no backend here, so it gives no sandboxes: it is here for the quotas of deleted users.

Checks that wait for different things run beside each other: `posts`, with users of its own, beside `pay` to `flags`, and the time that weir takes to give up a cost beside all of them. Each prints its results together at its end. What stops a service or moves a clock runs alone.

Logs are in `.run/logs` and the results in `.run/results.json`. Neither is for the repository.

## What a request is charged

- **Before it**, the most it may cost is held: the prompt's bytes as tokens, since a token is at least a byte, and the longest answer, at the dearest model's prices. A prompt over 64 KiB is refused.
- **After it**, what weir says it cost is taken, rounded up to a millionth of a dollar, also what is over the hold.
- **A user who leaves** is charged for the whole answer, also what they did not see: weir reads it to its end, for 30 seconds at most, since the vendor charges for it. Until then the credit stays held.
- **A stream that breaks off** is charged weir's estimate of what was used.
- **An answer that weir withheld** because it could not store the usage, `error_kind` `usage_unavailable`, is free, and logged with what weir says it cost.
- **A model without a full price** is refused by weir, 403, before any vendor is called. The user gets a 503 and is not charged, and the app logs an error for its operator. `weir admin models unpriced` lists such models: look before you go live.
- **A cost that weir does not know**, as after a crash, is asked for again for 5 minutes, here 10 seconds, since weir may find it yet. Then it is not charged, and logged. A request that weir knows nothing of is logged as an error, and one that weir did not answer as a warning before it, so that an error without the warning is an answer given away; and the app does not start on a weir that does not tell it its costs.

The trace that the cost is found by is the app's own, a new `weir.Trace` for every charge. The `weir.Transport` of its HTTP client sends it, leaves out any that came from a user, and checks it against `X-Weir-Trace-Id` in weir's answer.

## Files in posts

crate has the files and murmur the posts, and neither knows of the other: murmur takes any key, and crate keeps a file until it is told to delete it, or its uploader is deleted. What one needs to know of the other is the app's to say, since it alone knows what its files are for. It is about a table and two calls:

- **Posting goes through the app**, `POST /api/posts`. It asks crate for each file, and refuses the post, 409, unless the file is uploaded to its end, for posts, and by the author. Then it makes the post at murmur in the author's place, so that murmur's limits of a user hold. quay has no route to make a post at murmur, nor to delete a file at crate; everything else, uploading, reading, commenting and deleting posts, goes from the client straight to crate and murmur.
- **The app keeps which posts have which file**, in `post_files`. murmur's `post.deleted` takes a post out, whoever deleted it: its author, a backend, or murmur, with its author. The file goes when no post has it any more, so one that is in several posts stays until the last.
- **Before it deletes a file**, the app asks crate whether it is for posts, and murmur whether a post of its uploader's has it. Its own table is enough to keep a file, not to delete one: restored from a backup, or while murmur's word of a post is late, it does not know the latest posts. What another backend posts may have files of any kind; those that are not for posts stay. A backend that puts users' files into posts of its own needs another purpose for them at crate, since the app only looks at the posts of who uploaded a file.
- **Editing** is posting anew and deleting the old post, in this order, since murmur does not edit. The files that both have stay, and those that the new one lacks go.
- **Requests that are under way** hold their files, so that a post deleted at the same moment does not take them away. A lock on each file, in PostgreSQL, puts whoever starts to use it and whoever deletes it one after the other.
- **Events come twice, late and out of order.** Taking a post out twice changes nothing; a deleted post is remembered, for word of its making that comes after; and `post.created` puts in what the app did not live to write down. When crate or murmur is away, the event is not acknowledged, and comes again.
- **Files that got into no post**, because someone closed the page, are looked for among crate's and deleted a while after their upload: a day, for people, and 20 seconds here.
- **A deleted user** needs nothing of the app: ward's event reaches crate, which deletes their files, and murmur, which deletes their posts and comments.
- **What stays for good**: the files of posts deleted while the app was away for longer than murmur's stream keeps its events, 30 days by default, and those of a user with so many posts that murmur cannot list them all within the 15 seconds of `postTimeout`. An app that comes near either needs a check of its own, such as going through all posts at night.

[`posts_integration_test.go`](cmd/app/posts_integration_test.go) has the races and lost answers that a run from outside cannot bring about.

## To do otherwise in production

The app runs as one process on one machine, and says so where that shows: it calls till, bell and mast without TLS, and keeps sign-ins under way and its users' weir keys in memory and a file rather than in its database, encrypted.

## How the app is allowed in

- **weir.** The app's backend is a machine at ward with the role `weir.usage.read`: it reads what the app's own requests cost and nothing else. The application at weir has `durable_usage`, so that a call's usage is stored before its answer ends. Making its users' weir keys takes `weir.admin`, so that is a second identity, used for nothing else. Its users are members at weir too, and members can make themselves keys, whose calls the app would not see and nobody would pay for. So quay lets only `weir.admin` make them, `own-model-keys` in [`cmd/chain/config.go`](cmd/chain/config.go), and setup takes all models from weir's `default` application, which such keys belong to. Do both before you charge for model calls.
- **mast.** It has a read-only key, `mr_`, for its environment, which syncs flags and reports events and cannot publish.
- **till** and **bell** take the app's own keys.
- **crate** and **murmur** take the app's own keys too, for the calls of a backend. Its users come through quay, which has only the routes that they may use.
- **NATS.** The app has an account of its own there. The platform makes one consumer for it in each of ward's, till's and murmur's streams, each over the subjects of its own app, `ward.events.<app ID>.>`, and the app's account imports the right to take their messages and to acknowledge them. It can neither read nor write another app's events, nor make a consumer, however it asks. It connects with dove's `NewGrantConsumer` and the two names, and names its app in `ward.Events.AppID`. `accounts` in [`cmd/chain/events.go`](cmd/chain/events.go) writes NATS's configuration, and `grant` makes the consumers. See [dove](https://github.com/luminyra/dove#let-an-app-read-its-own-events-alone) for why, and for what it does not keep an app from: it can still send requests as fast as it can.
