#!/bin/sh
# Checks that the services of up.sh work together:
#
#   1. each registers in Consul and passes its check;
#   2. quay routes to ward, lark and till, and follows Consul for the gRPC
#      ones;
#   3. bell reaches ward through disc:///ward, in one trace across both;
#   4. till takes a top-up, on a payment page and on a Checkout page of the
#      fake Stripe, credits it, and bills a subscription; with Stripe's test
#      mode, it takes a top-up paid with a test card; bell turns till's
#      events into receipts in the customer's inbox;
#   5. a stopping service leaves Consul before it goes, and comes back;
#   6. while ward is down, bell's breaker for it opens, and closes after;
#   7. the services call each other with mutual TLS and service tokens:
#      a caller without a certificate is refused, ward issues service
#      tokens, lets only coffer and atoll look principals up, and
#      coffer reaches ward through disc:///ward-http;
#   8. mast releases a flag, serves it to the app's key, which can change
#      nothing, and has till's payments as events;
#   9. a file uploaded for a user goes to the storage and into a post of
#      theirs, and once ward deletes the user, both are gone.
set -eu

cd "$(dirname "$0")"
. ./ports.sh
set -a
. ./local/secrets.env
. ./local/app.env
. ./local/bell.env
. ./local/mast.env
. ./local/stripe.env
set +a

certs=local/certs
# mtls is curl with check.sh's certificate, spiffe://luminyra.internal/check.
mtls() { curl --cacert "$certs/ca.pem" --cert "$certs/check.pem" --key "$certs/check.key" "$@"; }

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

# passing prints how many instances of a service pass their checks.
passing() {
    curl -sf "http://127.0.0.1:$PORT_CONSUL/v1/health/service/$1?passing=true" | grep -o '"Service": *{' | wc -l | tr -d ' '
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
for s in quay ward ward-http bell lark pier weir till mast crate murmur coffer atoll; do
    eventually registered "$s" || fail "$s is not registered in Consul"
    echo "   $s: $(passing "$s") instance(s) passing"
done

echo "2. quay"
curl -sf http://auth.localhost:$PORT_PUBLIC/.well-known/openid-configuration | grep -q '"issuer":"http://auth.localhost:'"$PORT_PUBLIC"'"' ||
    fail "quay does not reach ward"
echo "   auth.localhost -> ward"
code=$(curl -s -o /dev/null -w '%{http_code}' http://api.localhost:$PORT_PUBLIC/v1/conversations)
[ "$code" = 401 ] || fail "lark's route answered $code without a token, not 401"
echo "   api.localhost -> lark, which wants a token (401)"
code=$(curl -s -o /dev/null -w '%{http_code}' http://pay.localhost:$PORT_PUBLIC/v1/payments)
[ "$code" = 401 ] || fail "till's route answered $code without a token, not 401"
echo "   pay.localhost -> till, which wants a token (401)"
code=$(curl -s -o /dev/null -w '%{http_code}' "http://flags.localhost:$PORT_PUBLIC/v1/edge/apps/$APP_ID/envs/prod/snapshot")
[ "$code" = 401 ] || fail "mast's route answered $code without a token, not 401"
echo "   flags.localhost -> mast, which wants a token (401)"
code=$(curl -s -o /dev/null -w '%{http_code}' http://files.localhost:$PORT_PUBLIC/v1/files)
[ "$code" = 401 ] || fail "crate's route answered $code without a token, not 401"
code=$(curl -s -o /dev/null -w '%{http_code}' http://feed.localhost:$PORT_PUBLIC/v1/feed/posts)
[ "$code" = 401 ] || fail "murmur's route answered $code without a token, not 401"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST http://feed.localhost:$PORT_PUBLIC/v1/feed/posts)
[ "$code" = 404 ] || [ "$code" = 405 ] || fail "quay lets a client post past the app: $code"
echo "   files.localhost -> crate and feed.localhost -> murmur, which want a token (401); no route to post past the app"
status=$(curl -sf http://127.0.0.1:$PORT_QUAY_ADMIN/status)
for c in ward-grpc lark-grpc till-grpc pier-ws weir; do
    echo "$status" | grep -q "\"$c\"" || fail "quay has no cluster $c"
done
echo "$status" | grep -q 'ward:9090' || fail "quay's ward-grpc has not found ward:9090 in Consul"
echo "$status" | grep -q 'till:9090' || fail "quay's till-grpc has not found till:9090 in Consul"
echo "   ward-grpc, lark-grpc, till-grpc, pier-ws and weir follow Consul"

echo "3. bell -> ward"
user="check-$(date +%s)"
mtls -sf https://127.0.0.1:$PORT_BELL/v1/notifications -H "Authorization: Bearer $BELL_KEY" -H 'Content-Type: application/json' -d '{
  "recipient": {"userId": "'"$user"'"},
  "template": "order.shipped",
  "data": {"order": "A-1"},
  "idempotencyKey": "'"$user"'"
}' > /dev/null || fail "bell did not take the notification"
traced() {
    since=$(date -u -v-10M +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '10 minutes ago' +%Y-%m-%dT%H:%M:%SZ)
    curl -sf "http://127.0.0.1:$PORT_JAEGER/api/v3/traces?query.service_name=bell&query.start_time_min=$since&query.start_time_max=$(date -u +%Y-%m-%dT%H:%M:%SZ)&query.search_depth=200" |
        grep -q '"stringValue":"ward"'
}
eventually traced || fail "no trace of bell's has a span of ward's"
echo "   a trace of bell's continues in ward, found over disc:///ward"

echo "4. till -> Stripe ($STRIPE_MODE)"
# till calls till's backend API with the Demo app's till key; $2 is a JSON
# body to post.
till() {
    if [ $# -gt 1 ]; then
        mtls -sf "https://127.0.0.1:$PORT_TILL$1" -H "Authorization: Bearer $TILL_KEY" -H 'Content-Type: application/json' -d "$2"
    else
        mtls -sf "https://127.0.0.1:$PORT_TILL$1" -H "Authorization: Bearer $TILL_KEY"
    fi
}
# field prints the string field $1 of the JSON on stdin, the first one.
field() { sed -n 's/.*"'"$1"'":"\([^"]*\)".*/\1/p' | head -n 1; }
# The customer is a user of ward's with a verified address, so that bell
# finds where to send till's receipts.
email="check-$(date +%s)-$$@example.test"
customer=$(mtls -sf -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
    -d '{"email":"'"$email"'","emailVerified":true}' "https://127.0.0.1:$PORT_WARD/v1/apps/$APP_ID/users" | field userId)
[ -n "$customer" ] || fail "ward did not create the customer"
topup() {
    till /v1/payments '{"customerId":"'"$customer"'","purpose":"PURPOSE_TOP_UP","amount":'"$1"',"currency":"USD","idempotencyKey":"'"$customer-$2"'"'"$3"'}'
}
paid() { till "/v1/payments/$1" | grep -q '"status":"PAYMENT_STATUS_SUCCEEDED"'; }
credited() { till "/v1/customers/$customer/balances/USD" | grep -q '"balance":"'"$1"'"'; }

payment=$(topup 2000 1 '') || fail "till did not take a top-up"
id=$(echo "$payment" | sed -n 's/^{"id":"\([^"]*\)".*/\1/p')
intent=$(echo "$payment" | field stripePaymentIntentId)
[ -n "$id" ] && [ -n "$intent" ] || fail "till's top-up has no PaymentIntent: $payment"
if [ "$STRIPE_MODE" = fake ]; then
    # What Stripe.js does with the client secret, on the fake's payment page.
    curl -sf -o /dev/null -X POST "http://127.0.0.1:$PORT_STRIPE/pay/$(echo "$payment" | field clientSecret)" -d payment_method=pm_card_visa ||
        fail "the fake Stripe did not take the payment"
else
    . ./local/stripe-cli.env
    curl -sf -o /dev/null -u "$STRIPE_API_KEY:" "https://api.stripe.com/v1/payment_intents/$intent/confirm" \
        -d payment_method=pm_card_visa -d return_url=http://localhost/ || fail "Stripe did not confirm $intent"
fi
eventually paid "$id" || fail "till's top-up $id did not succeed"
# bell turns till's payment.succeeded into a receipt in the customer's inbox.
# bell turns till's payment.succeeded into a receipt: in the customer's
# inbox, and mailed to their address in Mailpit.
receipt() {
    mtls -sf https://127.0.0.1:$PORT_BELL/v1/inbox -H "Authorization: Bearer $BELL_KEY" -H "Bell-User-Id: $customer" | grep -q '20\.00'
}
mailed() { curl -sf "http://127.0.0.1:$PORT_MAILPIT/api/v1/search?query=to:$email" | grep -q '"messages_count":[1-9]'; }
eventually receipt || fail "bell did not put till's receipt for $id in the customer's inbox"
eventually mailed || fail "bell did not mail till's receipt for $id to $email"
eventually credited 2000 || fail "the top-up did not credit 2000 cents"
echo "   a top-up of 20.00 USD, paid with a test Visa, succeeded and credited the customer; bell put its receipt in the inbox and mailed it"

if [ "$STRIPE_MODE" = fake ]; then
    payment=$(topup 1000 2 ',"flow":"FLOW_CHECKOUT","successUrl":"http://localhost/paid"') || fail "till did not take a Checkout top-up"
    id=$(echo "$payment" | sed -n 's/^{"id":"\([^"]*\)".*/\1/p')
    url=$(echo "$payment" | field checkoutUrl)
    curl -sf "$url" | grep -q '10.00 USD' || fail "the Checkout page $url does not answer"
    location=$(curl -s -o /dev/null -w '%{redirect_url}' -X POST "$url" -d payment_method=pm_card_visa)
    [ "$location" = http://localhost/paid ] || fail "the Checkout page sent the customer to '$location'"
    eventually paid "$id" || fail "till's Checkout top-up $id did not succeed"
    eventually credited 3000 || fail "the Checkout top-up did not credit 1000 cents"
    echo "   a top-up on the Checkout page at $url succeeded too: 30.00 USD credited"

    sub=$(till /v1/subscriptions '{"customerId":"'"$customer"'","planId":"pro-monthly","trialDays":-1,"idempotencyKey":"'"$customer-sub"'"}') ||
        fail "till did not take a subscription"
    sid=$(echo "$sub" | sed -n 's/^{"id":"\([^"]*\)".*/\1/p')
    curl -sf -o /dev/null -X POST "http://127.0.0.1:$PORT_STRIPE/fake/payment_intents/$(echo "$sub" | field clientSecret)/confirm" ||
        fail "the fake Stripe did not take the first invoice"
    active() { till "/v1/subscriptions/$sid" | grep -q '"status":"SUBSCRIPTION_STATUS_ACTIVE"'; }
    eventually active || fail "the subscription $sid did not become active"
    stripe_sub=$(till "/v1/subscriptions/$sid" | field stripeSubscriptionId)
    curl -sf -o /dev/null -X POST "http://127.0.0.1:$PORT_STRIPE/fake/subscriptions/$stripe_sub/renew" || fail "the fake Stripe did not renew $stripe_sub"
    invoices() { [ "$(till "/v1/subscriptions/$sid/invoices" | grep -o '"status":"INVOICE_STATUS_PAID"' | wc -l | tr -d ' ')" -ge 2 ]; }
    eventually invoices || fail "the renewal of $sid was not paid"
    echo "   a Pro subscription is active, and its second period was billed and paid"
fi
tilltraced() { curl -sf http://127.0.0.1:$PORT_JAEGER/api/v3/services | grep -q '"till"'; }
eventually tilltraced || fail "Jaeger has no traces of till's"
echo "   till's traces are in Jaeger"

echo "5. withdrawal"
docker compose stop bell > /dev/null 2>&1
withdrawn bell || fail "bell is still registered after it stopped"
echo "   bell left Consul before it stopped"
docker compose start bell > /dev/null 2>&1
eventually registered bell || fail "bell did not come back"
echo "   bell registered again"

echo "6. ward down"
# send posts a notification to bell and prints its ID. bell plans it with a
# call to ward.
send() {
    mtls -sf https://127.0.0.1:$PORT_BELL/v1/notifications -H "Authorization: Bearer $BELL_KEY" -H 'Content-Type: application/json' -d '{
      "recipient": {"userId": "'"$1"'"}, "template": "order.shipped", "data": {"order": "A-1"}, "idempotencyKey": "'"$1"'"
    }' | sed -n 's/.*"id":"\([^"]*\)".*/\1/p'
}
# planned reports whether bell has planned notification $1, past ACCEPTED.
planned() {
    mtls -sf "https://127.0.0.1:$PORT_BELL/v1/notifications/$1" -H "Authorization: Bearer $BELL_KEY" | grep -q '"state":"NOTIFICATION_STATE_' &&
        ! mtls -sf "https://127.0.0.1:$PORT_BELL/v1/notifications/$1" -H "Authorization: Bearer $BELL_KEY" | grep -q '"state":"NOTIFICATION_STATE_ACCEPTED"'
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

echo "7. service identity"
code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:$PORT_WARD/readyz)
[ "$code" = 400 ] || fail "ward answered $code to plain HTTP, not 400"
curl -s -o /dev/null --cacert "$certs/ca.pem" https://127.0.0.1:$PORT_WARD/readyz &&
    fail "ward served a caller without a certificate"
mtls -sf -o /dev/null https://127.0.0.1:$PORT_WARD/readyz || fail "ward refused check's certificate"
echo "   ward serves mutual TLS only: plain HTTP and callers without a certificate are refused"
# token prints the service token that ward issues to $1 with secret $2.
token() {
    mtls -s -u "$1:$2" https://127.0.0.1:$PORT_WARD/oauth2/token -d grant_type=client_credentials -d audience=ward | field access_token
}
# claims prints the claims of the JWT $1.
claims() {
    payload=$(echo "$1" | cut -d. -f2 | tr '_-' '/+')
    while [ $((${#payload} % 4)) -ne 0 ]; do payload="$payload="; done
    echo "$payload" | openssl base64 -d -A
}
service_token=$(token coffer "$COFFER_SERVICE_SECRET")
[ -n "$service_token" ] || fail "ward issued coffer no service token"
claims "$service_token" | grep -q '"sub":"spiffe://luminyra.internal/coffer"' ||
    fail "coffer's service token does not name it: $(claims "$service_token")"
[ -z "$(token coffer wrong-secret)" ] || fail "ward issued a service token for a wrong secret"
echo "   ward issues coffer a service token for spiffe://luminyra.internal/coffer, and none for a wrong secret"
code=$(mtls -s -o /dev/null -w '%{http_code}' https://127.0.0.1:$PORT_WARD/v1/authz/principals -d '{}' -H 'Authorization: Bearer not-a-token')
[ "$code" = 403 ] || fail "ward's principal lookups answered $code to check, not 403"
code=$(curl -s -o /dev/null -w '%{http_code}' --cacert "$certs/ca.pem" --cert "$certs/coffer.pem" --key "$certs/coffer.key" \
    -H "Service-Authorization: Bearer $service_token" -H 'Authorization: Bearer not-a-token' https://127.0.0.1:$PORT_WARD/v1/authz/principals -d '{}')
[ "$code" = 401 ] || fail "ward's principal lookups answered $code to coffer with a bad user token, not 401"
code=$(curl -s -o /dev/null -w '%{http_code}' --cacert "$certs/ca.pem" --cert "$certs/atoll.pem" --key "$certs/atoll.key" \
    -H "Service-Authorization: Bearer $service_token" https://127.0.0.1:$PORT_WARD/v1/authz/principals -d '{}')
[ "$code" = 401 ] || fail "ward took atoll's certificate with coffer's token: $code, not 401"
echo "   ward's principal lookups refuse check (403) and take coffer, whose user they check next (401), and ward refuses a certificate and token of two services"
# coffer asks ward who the bearer is, through disc:///ward-http with its
# certificate and token: ward's answer, no such user, makes coffer refuse
# (403); had coffer not reached ward, it would answer 503.
code=$(mtls -s -o /dev/null -w '%{http_code}' https://127.0.0.1:$PORT_COFFER/v1/credentials -H 'Authorization: Bearer not-a-token' \
    -H 'Idempotency-Key: check' -H 'Content-Type: application/json' -d '{}')
[ "$code" = 403 ] || fail "coffer answered $code for a token ward does not know, not 403"
cofferward() {
    since=$(date -u -v-10M +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '10 minutes ago' +%Y-%m-%dT%H:%M:%SZ)
    curl -sf "http://127.0.0.1:$PORT_JAEGER/api/v3/traces?query.service_name=coffer&query.start_time_min=$since&query.start_time_max=$(date -u +%Y-%m-%dT%H:%M:%SZ)&query.search_depth=200" |
        grep -q '"stringValue":"ward"'
}
eventually cofferward || fail "no trace of coffer's has a span of ward's"
echo "   coffer asked ward over disc:///ward-http with mutual TLS, in one trace across both"

echo "8. mast"
# mast calls mast's API with key $1; $3 is a JSON body to post. It prints
# the answer and then its status.
mast() {
    mtls -s -w '\n%{http_code}' "https://127.0.0.1:$PORT_MAST/v1/apps/$APP_ID$2" -H "Authorization: Bearer $1" ${3:+-H 'Content-Type: application/json' -d "$3"}
}
base=$(mast "$MAST_OPERATOR" /envs/prod/releases | grep -o '"version":"[0-9]*"' | head -n 1 | tr -dc 0-9)
release='{"documentJson":"{\"flags\":{\"new-page\":{\"default\":\"on\"}}}","comment":"check.sh","expectedBaseVersion":"'"${base:-0}"'"}'
mast "$MAST_KEY" /envs/prod/releases "$release" | grep -q '^403$' || fail "mast let the app's read-only key publish"
published=$(mast "$MAST_OPERATOR" /envs/prod/releases "$release")
echo "$published" | grep -q '^200$' || fail "mast did not publish: $published"
mast "$MAST_KEY" /envs/prod:evaluate '{"flagKey":"new-page","caller":{"subject":"'"$customer"'"}}' | grep -q '"variant":"on"' ||
    fail "the flag is not on for the app"
echo "   a release turned a flag on for the app; its read-only key may read it and not publish"
arrived() { mast "$MAST_OPERATOR" "/events?env=prod&name=till.payment.succeeded&subject_id=$customer" | grep -q '"till.payment.succeeded"'; }
eventually arrived || fail "mast has no event of the customer's payment"
echo "   mast has till's event of the customer's payment"

echo "9. crate and murmur"
# crate and murmur call the services' backend APIs with the Demo app's keys;
# $2 is a JSON body to post.
crate() { mtls -sf "https://127.0.0.1:$PORT_CRATE$1" -H "Authorization: Bearer $CRATE_KEY" ${2:+-H 'Content-Type: application/json' -d "$2"}; }
murmur() { mtls -sf "https://127.0.0.1:$PORT_MURMUR$1" -H "Authorization: Bearer $MURMUR_KEY" ${2:+-H 'Content-Type: application/json' -d "$2"}; }
upload=$(crate /v1/backend/files/uploads '{"uploader":"'"$customer"'","purpose":"post","contentType":"image/png","size":5}') || fail "crate allowed no upload"
key=$(echo "$upload" | field key)
# The address is JSON text, in which & may be \u0026.
url=$(echo "$upload" | field url | sed 's/\\u0026/\&/g')
[ -n "$key" ] && [ -n "$url" ] || fail "crate's upload has no address: $upload"
printf 'a cat' | curl -sf -o /dev/null -T - -H 'Content-Type: image/png' -H 'Content-Length: 5' -H 'Transfer-Encoding:' "$url" ||
    fail "the storage did not take the file"
crate "/v1/backend/files/$key:complete" '{}' > /dev/null || fail "crate does not find the file in the storage"
url=$(crate /v1/backend/files/downloads '{"keys":["'"$key"'"]}' | field url | sed 's/\\u0026/\&/g')
[ "$(curl -sf "$url")" = 'a cat' ] || fail "the storage does not serve the file"
post=$(murmur /v1/backend/posts '{"author":"'"$customer"'","requestId":"check","content":{"text":"A cat","visibility":"VISIBILITY_EVERYONE","attachments":[{"key":"'"$key"'","contentType":"image/png"}]}}' |
    grep -o '"id":"[^"]*"' | head -n 1 | cut -d'"' -f4)
[ -n "$post" ] || fail "murmur made no post"
murmur "/v1/backend/posts/$post" | grep -q "\"$key\"" || fail "the post $post has no file"
echo "   a file went to the storage at localhost:$PORT_STORAGE and into a post"
mtls -sf -o /dev/null -X POST "https://127.0.0.1:$PORT_WARD/v1/apps/$APP_ID/users/$customer:delete" -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' -d '{}' ||
    fail "ward did not delete the user"
unposted() { ! murmur "/v1/backend/posts/$post" > /dev/null; }
eventually unposted || fail "the post of the deleted user stays"
unstored() { [ "$(curl -s -o /dev/null -w '%{http_code}' "$url")" = 404 ]; }
eventually unstored || fail "the file of the deleted user stays"
echo "   ward deleted the user: the post and the file are gone"

echo "OK"
