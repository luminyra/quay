#!/bin/sh
# Checks that the services of up.sh work together:
#
#   1. each registers in Consul and passes its check;
#   2. quay routes to ward and lark, and follows Consul for the gRPC ones;
#   3. bell reaches ward through disc:///ward, in one trace across both;
#   4. a stopping service leaves Consul before it goes, and comes back;
#   5. while ward is down, bell's breaker for it opens, and closes after.
set -eu

cd "$(dirname "$0")"
set -a
. ./local/secrets.env
. ./local/app.env
set +a

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

# passing prints how many instances of a service pass their checks.
passing() {
    curl -sf "http://127.0.0.1:8500/v1/health/service/$1?passing=true" | grep -o '"Service": *{' | wc -l | tr -d ' '
}

# eventually runs a command once a second until it succeeds, for at most
# a minute.
eventually() {
    i=0
    until "$@"; do
        i=$((i + 1))
        [ "$i" -le 60 ] || return 1
        sleep 1
    done
}

registered() { [ "$(passing "$1")" -ge 1 ]; }
withdrawn() { [ "$(passing "$1")" -eq 0 ]; }

echo "1. Consul"
for s in ward bell lark pier weir; do
    eventually registered "$s" || fail "$s is not registered in Consul"
    echo "   $s: $(passing "$s") instance(s) passing"
done

echo "2. quay"
curl -sf http://auth.localhost:8080/.well-known/openid-configuration | grep -q '"issuer":"http://auth.localhost:8080"' ||
    fail "quay does not reach ward"
echo "   auth.localhost -> ward"
code=$(curl -s -o /dev/null -w '%{http_code}' http://api.localhost:8080/v1/conversations)
[ "$code" = 401 ] || fail "lark's route answered $code without a token, not 401"
echo "   api.localhost -> lark, which wants a token (401)"
status=$(curl -sf http://127.0.0.1:9901/status)
for c in ward-grpc lark-grpc pier-ws weir; do
    echo "$status" | grep -q "\"$c\"" || fail "quay has no cluster $c"
done
echo "$status" | grep -q 'ward:9090' || fail "quay's ward-grpc has not found ward:9090 in Consul"
echo "   ward-grpc, lark-grpc, pier-ws and weir follow Consul"

echo "3. bell -> ward"
user="check-$(date +%s)"
curl -sf http://127.0.0.1:18081/v1/notifications -H "Authorization: Bearer $BELL_KEY" -H 'Content-Type: application/json' -d '{
  "recipient": {"userId": "'"$user"'"},
  "template": "order.shipped",
  "data": {"order": "A-1"},
  "idempotencyKey": "'"$user"'"
}' > /dev/null || fail "bell did not take the notification"
traced() {
    since=$(date -u -v-10M +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '10 minutes ago' +%Y-%m-%dT%H:%M:%SZ)
    curl -sf "http://127.0.0.1:16686/api/v3/traces?query.service_name=bell&query.start_time_min=$since&query.start_time_max=$(date -u +%Y-%m-%dT%H:%M:%SZ)&query.search_depth=200" |
        grep -q '"stringValue":"ward"'
}
eventually traced || fail "no trace of bell's has a span of ward's"
echo "   a trace of bell's continues in ward, found over disc:///ward"


echo "4. withdrawal"
docker compose stop bell > /dev/null 2>&1
withdrawn bell || fail "bell is still registered after it stopped"
echo "   bell left Consul before it stopped"
docker compose start bell > /dev/null 2>&1
eventually registered bell || fail "bell did not come back"
echo "   bell registered again"

echo "5. ward down"
# send posts a notification to bell and prints its ID. bell plans it with a
# call to ward.
send() {
    curl -sf http://127.0.0.1:18081/v1/notifications -H "Authorization: Bearer $BELL_KEY" -H 'Content-Type: application/json' -d '{
      "recipient": {"userId": "'"$1"'"}, "template": "order.shipped", "data": {"order": "A-1"}, "idempotencyKey": "'"$1"'"
    }' | sed -n 's/.*"id":"\([^"]*\)".*/\1/p'
}
# planned reports whether bell has planned notification $1, past ACCEPTED.
planned() {
    curl -sf "http://127.0.0.1:18081/v1/notifications/$1" -H "Authorization: Bearer $BELL_KEY" | grep -q '"state":"NOTIFICATION_STATE_' &&
        ! curl -sf "http://127.0.0.1:18081/v1/notifications/$1" -H "Authorization: Bearer $BELL_KEY" | grep -q '"state":"NOTIFICATION_STATE_ACCEPTED"'
}
since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
docker compose stop ward > /dev/null 2>&1
withdrawn ward || fail "ward is still registered after it stopped"
echo "   ward left Consul"
n=0
opened() {
    n=$((n + 1))
    send "down-$$-$n" > /dev/null
    docker compose logs bell --since "$since" 2>&1 | grep -q 'circuit breaker is open'
}
eventually opened || fail "bell's breaker for ward did not open"
echo "   bell's breaker for ward opened: plans fail fast while ward is away"
docker compose start ward > /dev/null 2>&1
eventually registered ward || fail "ward did not come back"
id=$(send "up-$$")
[ -n "$id" ] || fail "bell did not take a notification"
eventually planned "$id" || fail "bell did not plan a notification after ward came back"
echo "   ward is back in Consul, and bell's breaker let its calls through again"

echo "OK"
