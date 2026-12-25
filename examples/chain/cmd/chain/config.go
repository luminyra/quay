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

# till checks Stripe's signature.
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
secret_keys = { "@APP_ID@" = "@APP_SECRET@" }
events = { url = "nats://127.0.0.1:27042" }
`,
	// What till import moves into till's database once; operators would enter it
	// in till's console.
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

[stripe]
base_url = "http://127.0.0.1:27161"
secret_key = "sk_test_fake"
webhook_secrets = ["@STRIPE_HOOK@"]
api_version = "2026-11-17.clover"
`,
	"till.toml": `
http = { addr = "127.0.0.1:27121" }
grpc = { addr = "127.0.0.1:27122" }
internal = { addr = "127.0.0.1:27123" }
database = { url = "postgres://luminyra@127.0.0.1:27032/till?sslmode=disable", password = "@PG_PASSWORD@", max_open_conns = 20 }
events = { enabled = true, nats = { url = "nats://127.0.0.1:27042" } }
secrets = { key = "@TILL_SEAL@" }
channels = { allow_networks = ["127.0.0.0/8"] } # the fake Stripe and the app

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]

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

[[apps]]
id = "@APP_ID@"
keys = ["@BELL_KEY@"]
secret_key = "@APP_SECRET@"
default_locale = "en"
email = { addr = "127.0.0.1:27025", security = "none", from = "Scribe <noreply@example.test>" }
feishu = { enabled = true, groups = { ops = { url = "http://127.0.0.1:27173/hook/ops" } } }

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]

[ward]
address = "127.0.0.1:27102"
insecure = true

[templates]
dir = "@DIR@/config/templates"
default_locale = "en"
categories = [{ name = "usage" }]

[[templates.list]]
name = "charge.posted"
category = "usage"
channels = ["email", "inbox"]

[[templates.list]]
name = "credit.low"
category = "usage"
channels = ["email", "inbox", "feishu"]
`,
	"templates/en.toml": `
[charge.posted]
email = { subject = "You used {amount} USD", text = "Request {request} used {amount} USD of your credit. {left} USD is left." }
inbox = { title = "You used {amount} USD", body = "{left} USD is left." }

[credit.low]
email = { subject = "Your credit has run out", text = "You have {left} USD left, which is not enough for another request. Top up to go on." }
inbox = { title = "Your credit has run out", body = "{left} USD is left." }
feishu = { text = "A customer ran out of credit: {left} USD left." }
`,
	"templates/zh-CN.toml": `
[charge.posted]
email = { subject = "本次使用 {amount} 美元", text = "请求 {request} 使用了 {amount} 美元余额，还剩 {left} 美元。" }
inbox = { title = "本次使用 {amount} 美元", body = "还剩 {left} 美元。" }

[credit.low]
email = { subject = "余额不足", text = "余额只剩 {left} 美元，不够再发一次请求。请充值后继续使用。" }
inbox = { title = "余额不足", body = "还剩 {left} 美元。" }
feishu = { text = "有客户余额不足：还剩 {left} 美元。" }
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

[[apps]]
id = "@APP_ID@"
keys = ["@MAST_KEY@"]                 # may publish: no service has it
read_keys = { prod = ["@MAST_READ_KEY@"] } # the example app's

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]

[[platform]]
name = "till"
stream = "TILL_EVENTS"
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
storage = { endpoint = "http://127.0.0.1:27083", region = "us-east-1", bucket = "files", access_key_id = "crate", secret_access_key = "@S3_SECRET@", path_style = true }
clean_up = { interval = "1s" }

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

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]
jwks = { allow_http = true }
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

[[apps]]
id = "@APP_ID@"
keys = ["@MURMUR_KEY@"]
attachment_prefix = "{author}/"
reactions = [{ name = "like" }]

[auth]
issuer = "@ISSUER@"
jwks_url = "http://127.0.0.1:27101/.well-known/jwks.json"
gateway_secrets = ["@IDENTITY@"]
jwks = { allow_http = true }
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
