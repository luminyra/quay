#!/bin/sh
# Starts the local Luminyra platform of compose.yaml. The first run makes
# the secrets and an authority that issues each service its certificate,
# starts ward, creates a ward app named Demo with a secret key, and writes
# every service's configuration under local/ from config/; later runs keep
# them, add what a newer compose.yaml needs, and restart what has another
# configuration. Needs Docker, curl and openssl.
#
# till pays through the fake Stripe of compose.yaml, unless STRIPE_SECRET_KEY
# holds a key of Stripe's test mode: then through Stripe itself, with
# stripe listen forwarding the account's events to till, and the demo
# plans' prices found, or made, by their lookup keys.
#
#   ./up.sh                  build and start everything
#   STRIPE_SECRET_KEY=sk_test_... ./up.sh      the same, with Stripe's test mode
#   ./check.sh               check discovery, routing, payments, tracing and withdrawal
#   PORT_CONSUL=18500 ./up.sh                  with another port of this machine; ports.sh has them all
#   docker compose --profile stripe down -v && rm -rf local     start over
set -eu

cd "$(dirname "$0")"
. ./ports.sh
case "${STRIPE_SECRET_KEY:-sk_test_}" in
sk_test_* | rk_test_*) ;;
*)
    echo "STRIPE_SECRET_KEY must be a key of Stripe's test mode, sk_test_ or rk_test_; the local platform takes no live key" >&2
    exit 1
    ;;
esac
mkdir -p local

if [ ! -e local/secrets.env ]; then
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out local/signing-key.pem 2>/dev/null
    openssl rand -hex 24 > local/postgres-password
    openssl rand -base64 48 | tr -d '\n' > local/identity
    {
        echo "POSTGRES_PASSWORD=$(cat local/postgres-password)"
        echo "ADMIN_TOKEN=$(openssl rand -hex 32)"
        echo "ENCRYPTION_KEY=$(openssl rand -base64 32)"
        echo "IDENTITY=$(cat local/identity)"
        echo "BELL_SECRETS=$(openssl rand -base64 32)"
        echo "WEIR_KEY=$(openssl rand -base64 32)"
    } > local/secrets.env
    echo "wrote local/secrets.env"
fi
# Secrets of services added since local/secrets.env was written.
if ! grep -q '^BELL_SECRETS=' local/secrets.env; then
    echo "BELL_SECRETS=$(openssl rand -base64 32)" >> local/secrets.env
fi
if ! grep -q '^BELL_OPS_PASSWORD=' local/secrets.env; then
    echo "BELL_OPS_PASSWORD=$(openssl rand -hex 24)" >> local/secrets.env
fi
if ! grep -q '^TILL_KEY=' local/secrets.env; then
    echo "TILL_KEY=till_sk_$(openssl rand -hex 24)" >> local/secrets.env
fi
if ! grep -q '^TILL_SEAL=' local/secrets.env; then
    echo "TILL_SEAL=$(openssl rand -base64 32)" >> local/secrets.env
fi
if ! grep -q '^STRIPE_FAKE_WEBHOOK_SECRET=' local/secrets.env; then
    echo "STRIPE_FAKE_WEBHOOK_SECRET=whsec_$(openssl rand -hex 24)" >> local/secrets.env
fi
if ! grep -q '^COFFER_SERVICE_SECRET=' local/secrets.env; then
    {
        echo "COFFER_SERVICE_SECRET=$(openssl rand -hex 32)"
        echo "ATOLL_SERVICE_SECRET=$(openssl rand -hex 32)"
        echo "COFFER_KEYS=1:$(openssl rand -base64 32)"
        echo "COFFER_DIGEST_KEY=$(openssl rand -base64 32)"
    } >> local/secrets.env
fi
if ! grep -q '^MAST_OPERATOR=' local/secrets.env; then
    echo "MAST_OPERATOR=mo_$(openssl rand -hex 24)" >> local/secrets.env
fi
if ! grep -q '^MAST_SEAL=' local/secrets.env; then
    echo "MAST_SEAL=$(openssl rand -base64 32)" >> local/secrets.env
fi
if ! grep -q '^CRATE_KEY=' local/secrets.env; then
    {
        echo "CRATE_KEY=crate_sk_$(openssl rand -hex 24)"
        echo "MURMUR_KEY=murmur_sk_$(openssl rand -hex 24)"
        echo "S3_SECRET=$(openssl rand -hex 24)"
    } >> local/secrets.env
fi
if ! grep -q '^CRATE_SEAL=' local/secrets.env; then
    echo "CRATE_SEAL=$(openssl rand -base64 32)" >> local/secrets.env
fi
if ! grep -q '^LARK_SEAL=' local/secrets.env; then
    echo "LARK_SEAL=$(openssl rand -base64 32)" >> local/secrets.env
fi
if ! grep -q '^MURMUR_SEAL=' local/secrets.env; then
    echo "MURMUR_SEAL=$(openssl rand -base64 32)" >> local/secrets.env
fi
set -a
. ./local/secrets.env
[ -e local/app.env ] && . ./local/app.env
unset BELL_KEY # bell makes it now, and local/bell.env has it.
[ -e local/bell.env ] && . ./local/bell.env
unset MAST_KEY # and mast makes this one, in local/mast.env.
[ -e local/mast.env ] && . ./local/mast.env
set +a
SIGNING_KEY=$(cat local/signing-key.pem)
export SIGNING_KEY
# ward keeps the SHA-256 of each service's secret only.
COFFER_SECRET_HASH=$(printf %s "$COFFER_SERVICE_SECRET" | openssl dgst -sha256 -r | cut -d' ' -f1)
ATOLL_SECRET_HASH=$(printf %s "$ATOLL_SERVICE_SECRET" | openssl dgst -sha256 -r | cut -d' ' -f1)
export COFFER_SECRET_HASH ATOLL_SECRET_HASH

# The platform's own certificate authority, for local runs only, and a
# certificate for each service, spiffe://luminyra.internal/<service>, that
# serves and calls with mutual TLS; check is that of check.sh and of this
# script's calls to ward's admin API. Each also names the service, localhost
# and 127.0.0.1. The keys are readable by the containers' user.
certs=local/certs
mkdir -p "$certs"
if [ ! -e "$certs/ca.pem" ]; then
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$certs/ca.key" 2>/dev/null
    printf '%s\n' '[req]' 'distinguished_name = dn' 'x509_extensions = ext' 'prompt = no' \
        '[dn]' 'CN = Luminyra local platform' \
        '[ext]' 'basicConstraints = critical,CA:TRUE' 'keyUsage = critical,keyCertSign,cRLSign' \
        'subjectKeyIdentifier = hash' > "$certs/ca.cnf"
    openssl req -x509 -new -key "$certs/ca.key" -config "$certs/ca.cnf" -days 3650 -out "$certs/ca.pem"
    rm "$certs/ca.cnf"
    echo "made the platform's certificate authority, local/certs/ca.pem"
fi
for name in ward bell lark weir till mast crate murmur coffer atoll quay check; do
    [ -e "$certs/$name.pem" ] && continue
    openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$certs/$name.key" 2>/dev/null
    chmod 644 "$certs/$name.key"
    printf '%s\n' '[req]' 'distinguished_name = dn' 'prompt = no' '[dn]' "CN = $name" \
        '[ext]' 'basicConstraints = critical,CA:FALSE' 'keyUsage = critical,digitalSignature' \
        'extendedKeyUsage = serverAuth,clientAuth' \
        "subjectAltName = URI:spiffe://luminyra.internal/$name,DNS:$name,DNS:localhost,IP:127.0.0.1" > "$certs/$name.cnf"
    openssl req -new -key "$certs/$name.key" -config "$certs/$name.cnf" -out "$certs/$name.csr"
    openssl x509 -req -in "$certs/$name.csr" -CA "$certs/ca.pem" -CAkey "$certs/ca.key" -CAcreateserial \
        -days 365 -extfile "$certs/$name.cnf" -extensions ext -out "$certs/$name.pem" 2>/dev/null
    rm "$certs/$name.csr" "$certs/$name.cnf"
    echo "issued local/certs/$name.pem"
done
# mtls is curl with check's certificate.
mtls() { curl --cacert "$certs/ca.pem" --cert "$certs/check.pem" --key "$certs/check.key" "$@"; }

# render writes local/<file> from config/<file>, with each @NAME@ replaced
# by the variable NAME. When that changes it, the container of <service>
# goes, for compose up to make a new one: compose does not see the change,
# and the container keeps the file that it was started with.
# render <file> <service>
render() {
    awk '{
        while (match($0, /@[A-Z_]+@/)) {
            name = substr($0, RSTART + 1, RLENGTH - 2)
            $0 = substr($0, 1, RSTART - 1) ENVIRON[name] substr($0, RSTART + RLENGTH)
        }
        print
    }' "config/$1" > "local/$1.tmp"
    if [ -e "local/$1" ] && ! cmp -s "local/$1.tmp" "local/$1"; then
        docker compose rm -sf "$2"
    fi
    mv "local/$1.tmp" "local/$1"
}

# wait_for polls a URL until it answers, for at most two minutes; an https
# one with check's certificate.
wait_for() {
    i=0
    until mtls -sf -o /dev/null "$1"; do
        i=$((i + 1))
        if [ "$i" -gt 120 ]; then
            echo "$1 did not answer" >&2
            exit 1
        fi
        sleep 1
    done
}

render ward.toml ward
docker compose up -d --build ward
wait_for https://127.0.0.1:$PORT_WARD/.well-known/jwks.json

if [ ! -e local/app.env ]; then
    admin="Authorization: Bearer $ADMIN_TOKEN"
    APP_ID=$(mtls -sf -H "$admin" -H 'Content-Type: application/json' -d '{"name":"Demo"}' \
        https://127.0.0.1:$PORT_WARD/v1/apps | sed -n 's/.*"appId":"\([^"]*\)".*/\1/p')
    SECRET_KEY=$(mtls -sf -H "$admin" -H 'Content-Type: application/json' -d '{}' \
        "https://127.0.0.1:$PORT_WARD/v1/apps/$APP_ID/secretKeys" | sed -n 's/.*"secret":"\([^"]*\)".*/\1/p')
    if [ -z "$APP_ID" ] || [ -z "$SECRET_KEY" ]; then
        echo "could not create the Demo app in ward" >&2
        exit 1
    fi
    printf 'APP_ID=%s\nSECRET_KEY=%s\n' "$APP_ID" "$SECRET_KEY" > local/app.env
    export APP_ID SECRET_KEY
    echo "created the ward app $APP_ID"
fi
# A second key of it, which only reads: what the services that look its users up
# get. A platform from before is given one too.
if [ -z "${READ_KEY:-}" ]; then
    READ_KEY=$(mtls -sf -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' -d '{"readOnly":true}' \
        "https://127.0.0.1:$PORT_WARD/v1/apps/$APP_ID/secretKeys" | sed -n 's/.*"secret":"\([^"]*\)".*/\1/p')
    if [ -z "$READ_KEY" ]; then
        echo "could not make a key of the Demo app that only reads in ward" >&2
        exit 1
    fi
    printf 'READ_KEY=%s\n' "$READ_KEY" >> local/app.env
    export READ_KEY
fi

# ward_admin posts the JSON $2 to the path $1 of ward's admin API, and field
# prints the string $1 of the JSON on stdin, the first one.
ward_admin() {
    mtls -sf -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' -d "$2" "https://127.0.0.1:$PORT_WARD$1"
}
field() { sed -n 's/.*"'"$1"'":"\([^"]*\)".*/\1/p' | head -n 1; }

# The ward app of bell's console, with an operator in it.
if [ -z "${BELL_CONSOLE:-}" ]; then
    BELL_CONSOLE=$(ward_admin /v1/apps '{"name":"bell"}' | field appId)
    console_key=$(ward_admin "/v1/apps/$BELL_CONSOLE/secretKeys" '{}' | field secret)
    ops=$(ward_admin "/v1/apps/$BELL_CONSOLE/users" '{"username":"bell-ops","password":"'"$BELL_OPS_PASSWORD"'"}' | field userId)
    if [ -z "$BELL_CONSOLE" ] || [ -z "$console_key" ] || [ -z "$ops" ]; then
        echo "could not create the app of bell's console in ward" >&2
        exit 1
    fi
    mtls -sf -o /dev/null -H "Authorization: Bearer $console_key" -H 'Content-Type: application/json' \
        -d '{"roles":["bell.admin"]}' "https://127.0.0.1:$PORT_WARD/v1/users/$ops:setRoles"
    printf 'BELL_CONSOLE=%s\n' "$BELL_CONSOLE" > local/bell.env
    export BELL_CONSOLE
fi

# A volume made before a service was added has no database for it.
for db in ward bell lark weir till coffer atoll mast crate murmur; do
    if ! docker compose exec -T postgres psql -U luminyra -d postgres -tAc \
        "SELECT 1 FROM pg_database WHERE datname = '$db'" | grep -q 1; then
        docker compose exec -T postgres psql -U luminyra -d postgres -qc "CREATE DATABASE $db"
        echo "created the database $db"
    fi
done

# stripe_price prints the ID of the active Stripe price with lookup key $1,
# made first, monthly in USD, for $2 cents, of a product named $3, when there
# is none.
stripe_price() {
    found=$(curl -sf -u "$STRIPE_SECRET_KEY:" -G https://api.stripe.com/v1/prices \
        -d active=true --data-urlencode "lookup_keys[]=$1")
    id=$(echo "$found" | grep -o '"id": *"price_[^"]*"' | head -n 1 | sed 's/.*"\(price_[^"]*\)"/\1/')
    if [ -z "$id" ]; then
        made=$(curl -sf -u "$STRIPE_SECRET_KEY:" https://api.stripe.com/v1/prices \
            -H "Idempotency-Key: luminyra-platform-$1" \
            -d unit_amount="$2" -d currency=usd -d 'recurring[interval]=month' \
            --data-urlencode "product_data[name]=$3" -d lookup_key="$1")
        id=$(echo "$made" | grep -o '"id": *"price_[^"]*"' | head -n 1 | sed 's/.*"\(price_[^"]*\)"/\1/')
    fi
    echo "$id"
}

# Stripe: the fake, or Stripe's test mode with STRIPE_SECRET_KEY.
profiles=""
if [ -n "${STRIPE_SECRET_KEY:-}" ]; then
    (umask 077 && printf 'STRIPE_API_KEY=%s\n' "$STRIPE_SECRET_KEY" > local/stripe-cli.env)
    STRIPE_MODE="test"
    STRIPE_BASE_URL=https://api.stripe.com
    STRIPE_KEY=$STRIPE_SECRET_KEY
    # The signing secret of stripe listen, which stays the same for the key.
    STRIPE_WEBHOOK_SECRET=$(docker compose run --rm --no-deps stripe-cli listen --print-secret 2>/dev/null |
        grep -o 'whsec_[A-Za-z0-9]*' | head -n 1)
    PRICE_PRO=$(stripe_price luminyra_demo_pro 1500 "Luminyra Demo Pro")
    PRICE_TEAM=$(stripe_price luminyra_demo_team 4900 "Luminyra Demo Team")
    if [ -z "$STRIPE_WEBHOOK_SECRET" ] || [ -z "$PRICE_PRO" ] || [ -z "$PRICE_TEAM" ]; then
        echo "could not reach Stripe's test mode with STRIPE_SECRET_KEY: no webhook secret from stripe listen, or no demo prices" >&2
        exit 1
    fi
    profiles="--profile stripe"
    echo "till pays through Stripe's test mode (prices $PRICE_PRO, $PRICE_TEAM)"
else
    rm -f local/stripe-cli.env
    docker compose rm -sf stripe-cli > /dev/null 2>&1 || true
    STRIPE_MODE=fake
    STRIPE_BASE_URL=http://stripe:12111
    STRIPE_KEY=sk_test_fake
    STRIPE_WEBHOOK_SECRET=$STRIPE_FAKE_WEBHOOK_SECRET
    PRICE_PRO=price_demo_pro
    PRICE_TEAM=price_demo_team
fi
export STRIPE_BASE_URL STRIPE_KEY STRIPE_WEBHOOK_SECRET PRICE_PRO PRICE_TEAM
printf 'STRIPE_MODE=%s\nPRICE_PRO=%s\nPRICE_TEAM=%s\n' "$STRIPE_MODE" "$PRICE_PRO" "$PRICE_TEAM" > local/stripe.env

render s3.json storage
render stripe-fake.env stripe
for s in bell lark pier weir till mast crate murmur coffer atoll quay; do
    render "$s.toml" "$s"
done
# The Demo app and Stripe go into till's database once. till stays with the
# Stripe account that its payments are at.
render till-setup.toml till
if [ ! -e local/till.env ]; then
    docker compose up -d --build stripe
    docker compose run --rm --build --no-deps -v "$PWD/local/till-setup.toml:/etc/till/setup.toml:ro" till \
        import /etc/till/setup.toml -yes -config /etc/till/till.toml
    printf 'TILL_STRIPE_MODE=%s\n' "$STRIPE_MODE" > local/till.env
elif ! grep -qx "TILL_STRIPE_MODE=$STRIPE_MODE" local/till.env; then
    echo "till is set up with the other Stripe account, and stays with it. To begin anew, delete its data:" >&2
    echo "  docker compose rm -sf till && docker compose exec postgres psql -U luminyra -d postgres -c 'DROP DATABASE till' && rm local/till.env" >&2
    exit 1
fi
# And into those of lark, crate and murmur.
render lark-setup.toml lark
if [ ! -e local/lark.env ]; then
    docker compose run --rm --build --no-deps -v "$PWD/local/lark-setup.toml:/etc/lark/setup.toml:ro" lark \
        import /etc/lark/setup.toml -yes -config /etc/lark/lark.toml
    echo 'LARK_APPS=imported' > local/lark.env
fi
render crate-setup.toml crate
if [ ! -e local/crate.env ]; then
    docker compose run --rm --build --no-deps -v "$PWD/local/crate-setup.toml:/etc/crate/setup.toml:ro" crate \
        import /etc/crate/setup.toml -yes -config /etc/crate/crate.toml
    echo 'CRATE_APPS=imported' > local/crate.env
fi
render murmur-setup.toml murmur
if [ ! -e local/murmur.env ]; then
    docker compose run --rm --build --no-deps -v "$PWD/local/murmur-setup.toml:/etc/murmur/setup.toml:ro" murmur \
        import /etc/murmur/setup.toml -yes -config /etc/murmur/murmur.toml
    echo 'MURMUR_APPS=imported' > local/murmur.env
fi
# shellcheck disable=SC2086 # profiles is empty or one flag and its value
docker compose $profiles up -d --build
wait_for http://127.0.0.1:$PORT_QUAY_ADMIN/readyz

# The Demo app at bell, by the calls of bell's console: a backend key, a mail
# server, its ward key and a template. bell_admin <method> <path> <json>
if [ -z "${BELL_KEY:-}" ]; then
    token=$(mtls -sf -H "X-Ward-App: $BELL_CONSOLE" -H 'Content-Type: application/json' \
        -d '{"identifier":"bell-ops","password":"'"$BELL_OPS_PASSWORD"'"}' https://127.0.0.1:$PORT_WARD/v1/sessions:login | field accessToken)
    bell_admin() {
        mtls -sf -X "$1" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -d "$3" "https://127.0.0.1:$PORT_BELL/v1/admin/apps$2"
    }
    i=0
    until mtls -sf -o /dev/null -H "Authorization: Bearer $token" https://127.0.0.1:$PORT_BELL/v1/admin/operator; do
        i=$((i + 1))
        [ "$i" -le 60 ] || { echo "bell does not take its operator" >&2; exit 1; }
        sleep 1
    done
    revision=$(bell_admin POST "" '{"appId":"'"$APP_ID"'","defaultLocale":"en"}' | field revision)
    bell_admin PUT "/$APP_ID" '{"revision":"'"$revision"'","enabled":true,"defaultLocale":"en","categories":[{"name":"orders"}]}' > /dev/null
    bell_admin POST "/$APP_ID:setWardKey" '{"key":"'"$READ_KEY"'"}' > /dev/null
    bell_admin PUT "/$APP_ID/channels/CHANNEL_EMAIL" '{"enabled":true,"settings":{"addr":"mailpit:1025","security":"none","from":"Demo <noreply@example.test>"}}' > /dev/null
    bell_admin POST "/$APP_ID/templates" '{"name":"order.shipped","content":{"category":"orders","channels":["CHANNEL_INBOX"],
        "texts":[{"locale":"en","channel":"CHANNEL_INBOX","title":"Order {order} shipped","body":"It is on its way."}]}}' > /dev/null
    bell_admin POST "/$APP_ID/templates/order.shipped:publish" '{"revision":"1"}' > /dev/null
    BELL_KEY=$(bell_admin POST "/$APP_ID/keys" '{"name":"check.sh"}' | field secret)
    [ -n "$BELL_KEY" ] || { echo "could not set the Demo app up at bell" >&2; exit 1; }
    printf 'BELL_KEY=%s\n' "$BELL_KEY" >> local/bell.env
    echo "set the Demo app up at bell"
fi

# The Demo app at mast, with an operator's key: the read-only key of its
# backend, which syncs flags and reports events, and publishes nothing.
if [ -z "${MAST_KEY:-}" ]; then
    mast_admin() {
        mtls -sf -X "$1" -H "Authorization: Bearer $MAST_OPERATOR" -H 'Content-Type: application/json' -d "$3" "https://127.0.0.1:$PORT_MAST/v1/admin/apps$2"
    }
    i=0
    until mtls -sf -o /dev/null -H "Authorization: Bearer $MAST_OPERATOR" https://127.0.0.1:$PORT_MAST/v1/admin/apps; do
        i=$((i + 1))
        [ "$i" -le 60 ] || { echo "mast does not take its operator" >&2; exit 1; }
        sleep 1
    done
    # It is there already when a run before this one stopped here.
    mast_admin POST "" '{"appId":"'"$APP_ID"'"}' > /dev/null || mast_admin GET "/$APP_ID" '{}' > /dev/null
    MAST_KEY=$(mast_admin POST "/$APP_ID/keys" '{"name":"check.sh","kind":"APP_KEY_KIND_READ","env":"prod"}' | field secret)
    [ -n "$MAST_KEY" ] || { echo "could not set the Demo app up at mast" >&2; exit 1; }
    printf 'MAST_KEY=%s\n' "$MAST_KEY" > local/mast.env
    echo "set the Demo app up at mast"
fi

cat <<EOF

The platform is up:
  http://auth.localhost:$PORT_PUBLIC  ward, through quay (app $APP_ID)
  http://api.localhost:$PORT_PUBLIC  lark, for ward's users
  ws://ws.localhost:$PORT_PUBLIC  pier
  http://models.localhost:$PORT_PUBLIC  weir
  http://pay.localhost:$PORT_PUBLIC  till, for ward's users (Stripe: $STRIPE_MODE)
  http://flags.localhost:$PORT_PUBLIC  mast's edge API, for ward's users
  http://files.localhost:$PORT_PUBLIC  crate, for ward's users; the files are at http://localhost:$PORT_STORAGE
  http://feed.localhost:$PORT_PUBLIC  murmur, for ward's users
  https://127.0.0.1:$PORT_MAST  mast, with local/certs/check.pem
  https://127.0.0.1:$PORT_CRATE  crate's backend API, with local/certs/check.pem
  https://127.0.0.1:$PORT_MURMUR  murmur's backend API, with local/certs/check.pem
  http://127.0.0.1:$PORT_STRIPE  the fake Stripe's pages, such as till's Checkout URLs
  https://127.0.0.1:$PORT_COFFER  coffer, with local/certs/check.pem
  http://127.0.0.1:$PORT_CONSUL  Consul, where the services register
  http://127.0.0.1:$PORT_JAEGER  Jaeger, the traces
  http://127.0.0.1:$PORT_METRICS/metrics  the metrics of every service
  http://127.0.0.1:$PORT_MAILPIT  Mailpit, the mail
Run ./check.sh to see them work together.
EOF
