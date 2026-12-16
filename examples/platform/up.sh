#!/bin/sh
# Starts the local Luminyra platform of compose.yaml. The first run makes
# the secrets, starts ward, creates a ward app named Demo with a secret key,
# and writes every service's configuration under local/ from config/; later
# runs keep them. Needs Docker, curl and openssl.
#
#   ./up.sh                  build and start everything
#   ./check.sh               check discovery, routing, tracing and withdrawal
#   docker compose down -v && rm -rf local     start over
set -eu

cd "$(dirname "$0")"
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
        echo "BELL_KEY=bk_$(openssl rand -hex 24)"
        echo "WEIR_KEY=$(openssl rand -base64 32)"
    } > local/secrets.env
    echo "wrote local/secrets.env"
fi
set -a
. ./local/secrets.env
[ -e local/app.env ] && . ./local/app.env
set +a
SIGNING_KEY=$(cat local/signing-key.pem)
export SIGNING_KEY

# render writes local/<file> from config/<file>, with each @NAME@ replaced
# by the variable NAME.
render() {
    awk '{
        while (match($0, /@[A-Z_]+@/)) {
            name = substr($0, RSTART + 1, RLENGTH - 2)
            $0 = substr($0, 1, RSTART - 1) ENVIRON[name] substr($0, RSTART + RLENGTH)
        }
        print
    }' "config/$1" > "local/$1.tmp"
    mv "local/$1.tmp" "local/$1"
}

# wait_for polls a URL until it answers, for at most two minutes.
wait_for() {
    i=0
    until curl -sf -o /dev/null "$1"; do
        i=$((i + 1))
        if [ "$i" -gt 120 ]; then
            echo "$1 did not answer" >&2
            exit 1
        fi
        sleep 1
    done
}

render ward.toml
docker compose up -d --build ward
wait_for http://127.0.0.1:18080/.well-known/jwks.json

if [ ! -e local/app.env ]; then
    admin="Authorization: Bearer $ADMIN_TOKEN"
    APP_ID=$(curl -sf -H "$admin" -H 'Content-Type: application/json' -d '{"name":"Demo"}' \
        http://127.0.0.1:18080/v1/apps | sed -n 's/.*"appId":"\([^"]*\)".*/\1/p')
    SECRET_KEY=$(curl -sf -H "$admin" -H 'Content-Type: application/json' -d '{}' \
        "http://127.0.0.1:18080/v1/apps/$APP_ID/secretKeys" | sed -n 's/.*"secret":"\([^"]*\)".*/\1/p')
    if [ -z "$APP_ID" ] || [ -z "$SECRET_KEY" ]; then
        echo "could not create the Demo app in ward" >&2
        exit 1
    fi
    printf 'APP_ID=%s\nSECRET_KEY=%s\n' "$APP_ID" "$SECRET_KEY" > local/app.env
    export APP_ID SECRET_KEY
    echo "created the ward app $APP_ID"
fi

for f in bell.toml lark.toml pier.toml weir.toml quay.toml; do
    render "$f"
done
docker compose up -d --build
wait_for http://127.0.0.1:9901/readyz

cat <<EOF

The platform is up:
  http://auth.localhost:8080    ward, through quay (app $APP_ID)
  http://api.localhost:8080     lark, for ward's users
  ws://ws.localhost:8080        pier
  http://models.localhost:8080  weir
  http://127.0.0.1:8500         Consul, where the services register
  http://127.0.0.1:16686        Jaeger, the traces
  http://127.0.0.1:8889/metrics the metrics of every service
  http://127.0.0.1:8025         Mailpit, the mail
Run ./check.sh to see them work together.
EOF
