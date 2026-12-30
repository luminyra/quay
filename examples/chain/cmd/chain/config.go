package main

import (
	"fmt"
	"os"
	"strings"
)

// The configurations, as an operator would write them from the services'
// READMEs. Those of ../platform differ in addresses and mutual TLS. @NAME@ is a secret or an ID of this run.
var configs = map[string]string{
	"ward.toml": `
issuer = "@ISSUER@"
admin_token = "@ADMIN_TOKEN@"
database = { url = "postgres://luminyra@127.0.0.1:27032/ward?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 10 }
http = { addr = "127.0.0.1:27101", trusted_proxies = ["127.0.0.0/8"] }
grpc = { addr = "127.0.0.1:27102" }
internal = { addr = "127.0.0.1:27103" }
smtp = { addr = "127.0.0.1:27025", security = "none", from = "Ward <no-reply@example.test>" }
nats = { url = "nats://127.0.0.1:27042" }
factors = { encryption_keys = "@ENCRYPTION_KEY@" }
# One address makes every call of the run.
rate_limits.client_ip = "6000/1m burst=2000"
rate_limits.login = { per_source = "1000/1h burst=1000", per_account = "1000/1h burst=1000" }

[tokens]
access_ttl = "@ACCESS_TTL@" # short, so that tokens expire within the run
signing_keys = '''
@SIGNING_KEY@'''
`,
	"quay.toml": `
trusted_proxies = []
log = { level = "info", format = "json" }

[[listeners]]
name = "public"
address = "127.0.0.1:27080"

[admin]
address = "127.0.0.1:27081"

[auth.identity]
secret = "@IDENTITY@"

[[auth.providers]]
name = "ward"
ward.issuer = "@ISSUER@"
ward.apps = ["@APP_ID@"]
ward.jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
ward.leeway = "1s"

[[clusters]]
name = "ward"
endpoints = [{ address = "127.0.0.1:27101" }]

[[clusters]]
name = "app"
endpoints = [{ address = "127.0.0.1:27151" }]

[[clusters]]
name = "weir"
endpoints = [{ address = "127.0.0.1:27111" }]

[[clusters]]
name = "till"
endpoints = [{ address = "127.0.0.1:27121" }]

[[clusters]]
name = "bell"
endpoints = [{ address = "127.0.0.1:27131" }]

[[clusters]]
name = "mast"
endpoints = [{ address = "127.0.0.1:27141" }]

[[clusters]]
name = "crate"
endpoints = [{ address = "127.0.0.1:27181" }]

[[clusters]]
name = "murmur"
endpoints = [{ address = "127.0.0.1:27191" }]

[[routes]]
name = "ward"
match.hosts = ["auth.localhost"]
cluster = "ward"
timeout = "15s"
plugins.auth.public = true

[[routes]]
name = "app-sign-in"
match = { hosts = ["localhost"], prefix = "/auth" }
cluster = "app"
timeout = "15s"
plugins.auth.public = true

[[routes]]
name = "app-api"
match = { hosts = ["localhost"], prefix = "/api" }
cluster = "app"
timeout = "60s"
stream_timeout = "5m"
plugins.auth.providers = ["ward"]

# A user could make a key of their own here and call models without the app,
# which charges for them. The app makes its users' keys, so only operators
# get to do it themselves.
[[routes]]
name = "own-model-keys"
match = { hosts = ["models.localhost"], path = "/weir/v1/me/keys", methods = ["POST"] }
cluster = "weir"
timeout = "15s"
plugins.auth = { providers = ["ward"], roles = ["weir.admin"] }

# weir checks its own keys and ward's tokens.
[[routes]]
name = "models"
match.hosts = ["models.localhost"]
cluster = "weir"
timeout = "5m"
stream_timeout = "5m"
plugins.auth.public = true

[[routes]]
name = "till"
match = { hosts = ["pay.localhost"], prefix = "/v1" }
cluster = "till"
timeout = "30s"
plugins.auth.providers = ["ward"]

# till checks Stripe's signature. No Stripe is set up at it, so it takes none.
[[routes]]
name = "stripe-webhook"
match = { hosts = ["pay.localhost"], path = "/stripe/webhook", methods = ["POST"] }
cluster = "till"
timeout = "30s"
plugins.auth.public = true

[[routes]]
name = "bell"
match = { hosts = ["notify.localhost"], prefix = "/v1" }
cluster = "bell"
timeout = "15s"
plugins.auth.providers = ["ward"]

[[routes]]
name = "flags"
match = { hosts = ["flags.localhost"], prefix = "/v1/edge" }
cluster = "mast"
timeout = "15s"
plugins.auth.providers = ["ward"]

# No deleting: a file may be in a post. The app does it.
[[routes]]
name = "files"
match = { hosts = ["files.localhost"], prefix = "/v1/files", methods = ["GET", "POST"] }
cluster = "crate"
timeout = "5m"
plugins.auth.providers = ["ward"]

# No posting: the app does it, which checks a post's files.
[[routes]]
name = "feed"
match = { hosts = ["feed.localhost"], prefix = "/v1/feed", methods = ["GET", "PUT", "DELETE"] }
cluster = "murmur"
timeout = "15s"
plugins.auth.providers = ["ward"]

[[routes]]
name = "comments"
match = { hosts = ["feed.localhost"], path = "/v1/feed/posts/{post}/comments", methods = ["POST"] }
cluster = "murmur"
timeout = "15s"
plugins.auth.providers = ["ward"]
`,
	"weir.toml": `
listen = "127.0.0.1:27111"
trusted_proxies = ["127.0.0.0/8"]
internal = { address = "127.0.0.1:27112" }
database = { url = "postgres://luminyra@127.0.0.1:27032/weir?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 20 }
secrets = { key = "@WEIR_KEY@" }
catalog = { disabled = true } # nothing leaves this machine
quota = { disabled = true }
gateway = { overload_cooldown = "1s", rate_limit_cooldown = "1s", max_cooldown = "2s" }

[ward]
issuer = "@ISSUER@"
apps = ["@APP_ID@"]
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
address = "127.0.0.1:27102"
insecure = true
secret_keys = { "@APP_ID@" = "@APP_READ_KEY@" }
events = { url = "nats://127.0.0.1:27042" }
`,
	// What till import moves into till's database once; operators would enter it
	// in till's console. There is no payment provider: that takes an account of
	// one, also for its official test mode.
	"till-setup.toml": `
[[apps]]
id = "@APP_ID@"
keys = ["@TILL_KEY@"]
top_up = { currencies = ["usd"], min = 100, max = 50000 }
webhook = { enabled = true, url = "http://127.0.0.1:27151/hooks/till", secrets = ["@TILL_HOOK@"], types = ["payment.*", "refund.*"] }

# Model calls cost fractions of a cent, so credit is sold in a currency of
# the app's own, MCU: millionths of a US dollar.
[[apps.packs]]
id = "usd-5"
name = "5 USD of credit"
amount = 500
currency = "usd"
credit = 5000000
credit_currency = "mcu"
user_selectable = true

[[apps.packs]]
id = "taster"
name = "0.05 USD of credit"
amount = 100
currency = "usd"
credit = 50000
credit_currency = "mcu"
user_selectable = true

[ward]
secret_keys = { "@APP_ID@" = "@APP_READ_KEY@" }
`,
	"till.toml": `
http = { addr = "127.0.0.1:27121" }
grpc = { addr = "127.0.0.1:27122" }
internal = { addr = "127.0.0.1:27123" }
database = { url = "postgres://luminyra@127.0.0.1:27032/till?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 20 }
events = { enabled = true, nats = { url = "nats://127.0.0.1:27042" } }
secrets = { key = "@TILL_SEAL@" }
channels = { allow_networks = ["127.0.0.0/8"] } # the app

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]

[ward]
origin = "http://127.0.0.1:27101"

[payments]
currencies = ["usd"]
poll_interval = "2s"
poll_after = "5s"
hold_timeout = "10m"
`,
	"bell.toml": `
http = { addr = "127.0.0.1:27131" }
grpc = { addr = "127.0.0.1:27132" }
internal = { addr = "127.0.0.1:27133" }
database = { url = "postgres://luminyra@127.0.0.1:27032/bell?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 20 }
nats = { url = "nats://127.0.0.1:27042" }
till = { enabled = true }
delivery = { retry_delay = "1s", max_retry_delay = "5s" }
secrets = { key = "@BELL_SECRETS@" }
# The mail server and the group robot of this run.
channels = { allow_networks = ["127.0.0.0/8"] }
# The example app, its channels and its templates are set up as in the console.
console = { app = "@BELL_CONSOLE@" }

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]

[ward]
address = "127.0.0.1:27102"
insecure = true
`,
	"mast.toml": `
node_id = 1
operators = { ops = "@MAST_OPERATOR@" }
http = { addr = "127.0.0.1:27141", trusted_proxies = ["127.0.0.0/8"] }
grpc = { addr = "127.0.0.1:27142" }
internal = { addr = "127.0.0.1:27143" }
database = { url = "postgres://luminyra@127.0.0.1:27032/mast?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 10 }
nats = { url = "nats://127.0.0.1:27042" }
rollup = { every = "2s" }

[secrets]
key = "@MAST_SEAL@"

[ward]
origin = "http://127.0.0.1:27101"

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]

[[platform]]
name = "till"
stream = "TILL_EVENTS"
env = "prod"

[[platform]]
name = "murmur"
stream = "MURMUR_EVENTS"
env = "prod"

[[platform]]
name = "lark"
stream = "LARK_EVENTS"
env = "prod"
`,
	"s3.json": `{"identities": [{"name": "crate", "credentials": [{"accessKey": "crate", "secretKey": "@S3_SECRET@"}], "actions": ["Read:files", "Write:files", "List:files"]}]}
`,
	"crate.toml": `
http = { addr = "127.0.0.1:27181" }
grpc = { addr = "127.0.0.1:27182" }
internal = { addr = "127.0.0.1:27183" }
database = { url = "postgres://luminyra@127.0.0.1:27032/crate?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 10 }
nats = { url = "nats://127.0.0.1:27042" }
events = { enabled = true }
ward = { events = { enabled = true } }
secrets = { key = "@CRATE_SEAL@" }
storage = { endpoint = "http://127.0.0.1:27083", region = "us-east-1", bucket = "files", access_key_id = "crate", secret_access_key = "@S3_SECRET@", path_style = true }
clean_up = { interval = "1s" }

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]
jwks = { allow_http = true }
`,
	// What crate import moves into crate's database.
	"crate-setup.toml": `
ward = { secret_keys = { "@APP_ID@" = "@APP_READ_KEY@" } }

[[apps]]
id = "@APP_ID@"
keys = ["@CRATE_KEY@"]
limits = { daily_uploads = 300, daily_bytes = 1073741824 }

[[apps.purposes]]
name = "post"
uploaders = ["users"]
downloads = "app"
types = { "image/png" = 1048576 }

[[apps.purposes]]
name = "avatar"
uploaders = ["users"]
downloads = "app"
types = { "image/png" = 1048576 }
`,
	"murmur.toml": `
http = { addr = "127.0.0.1:27191" }
grpc = { addr = "127.0.0.1:27192" }
internal = { addr = "127.0.0.1:27193" }
database = { url = "postgres://luminyra@127.0.0.1:27032/murmur?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 10 }
nats = { url = "nats://127.0.0.1:27042" }
events = { enabled = true }
ward = { events = { enabled = true } }
cleanup = { interval = "1s" }
console = { app = "@BELL_CONSOLE@" } # where its operators would read the reports
secrets = { key = "@MURMUR_SEAL@" }

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]
jwks = { allow_http = true }
`,
	// What murmur import moves into murmur's database.
	"murmur-setup.toml": `
ward = { secret_keys = { "@APP_ID@" = "@APP_READ_KEY@" } }

[[apps]]
id = "@APP_ID@"
keys = ["@MURMUR_KEY@"]
attachment_prefix = "{author}/"
reactions = [{ name = "like" }]
reports = { enabled = true, kinds = ["spam"] }
`,
	"pier.toml": `
listen = { tcp = "127.0.0.1:27201", ws = "127.0.0.1:27202" }
admin = { address = "127.0.0.1:27203" }
nats = { url = "nats://127.0.0.1:27042" }
services = [{ id = 1, name = "chat" }] # lark

[auth]
issuer = "@ISSUER@"
apps = ["@APP_ID@"]
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
jwks = { allow_http = true }
identity = { secret = "@IDENTITY@" }
`,
	"lark.toml": `
http = { addr = "127.0.0.1:27211" }
grpc = { addr = "127.0.0.1:27212" }
internal = { addr = "127.0.0.1:27213" }
database = { url = "postgres://luminyra@127.0.0.1:27032/lark?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 15 }
nats = { url = "nats://127.0.0.1:27042" }
events = { enabled = true }
ward = { address = "127.0.0.1:27102", insecure = true }
console = { app = "@BELL_CONSOLE@" } # where its operators would read the reports
secrets = { key = "@LARK_SEAL@" }

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]
jwks = { allow_http = true }
`,
	// What lark import moves into lark's database.
	"lark-setup.toml": `
[[apps]]
id = "@APP_ID@"
secret_key = "@APP_READ_KEY@"
reports = true
`,
	// It has no sandboxes to give: nothing answers at origin. What it keeps of
	// its callers is enough here.
	"atoll.toml": `
addr = "127.0.0.1:27221"
internal = { addr = "127.0.0.1:27222" }
ward_origin = "http://127.0.0.1:27101"
backend_id = "chain"
provider = "opensandbox"
provider_key = "unused"
origin = "http://127.0.0.1:1"
users = "internal"
network = { hosts = ["127.0.0.1"], no_public_address = true }
database = { url = "postgres://luminyra@127.0.0.1:27032/atoll?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 5 }

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
jwks = { allow_http = true }
apps = ["@APP_ID@"]

[ward]
events = { enabled = true, nats = { url = "nats://127.0.0.1:27042" } }
secret_keys = { "@APP_ID@" = "@APP_READ_KEY@" }
`,
}

// render writes the configurations with the run's values in place.
func (p *platform) render(names ...string) error {
	pairs := []string{"@DIR@", p.dir, "@ISSUER@", wardIssuer, "@ACCESS_TTL@", accessTokenTTL.String()}
	for k, v := range p.secrets {
		pairs = append(pairs, "@"+k+"@", v)
	}
	r := strings.NewReplacer(pairs...)
	for _, n := range names {
		s := r.Replace(configs[n])
		if i := strings.Index(s, "@"); i >= 0 && strings.HasPrefix(s[i:], "@APP") {
			return fmt.Errorf("%s: a value is missing", n)
		}
		if err := os.WriteFile(p.path("config", n), []byte(strings.TrimLeft(s, "\n")), 0o600); err != nil {
			return err
		}
	}
	return nil
}
