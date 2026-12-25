# The ports of this machine that the platform is reached at, for up.sh and
# check.sh to source. Another one is given in the environment, or, for docker
# compose on its own to have it too, in a file .env beside this one, a NAME=port
# to a line. The environment wins, as it does for compose. COMPOSE_PROJECT_NAME
# there keeps the containers and volumes apart from those of another platform.
if [ -e .env ]; then
    while IFS='=' read -r name value; do
        case $name in
        PORT_*[!A-Z_]* | COMPOSE_PROJECT_NAME?*) ;;
        PORT_* | COMPOSE_PROJECT_NAME)
            eval "[ -n \"\${$name:-}\" ] || $name=\$value"
            ;;
        esac
    done < .env
fi
[ -z "${COMPOSE_PROJECT_NAME:-}" ] || export COMPOSE_PROJECT_NAME
# quay, at one port in and outside of the containers: it is part of ward's
# issuer, which all of them compare.
export PORT_PUBLIC="${PORT_PUBLIC:-8080}"
export PORT_PIER="${PORT_PIER:-7000}"             # pier's raw TCP, through quay
export PORT_QUAY_ADMIN="${PORT_QUAY_ADMIN:-9901}" # quay's status and metrics
export PORT_WARD="${PORT_WARD:-18080}"
export PORT_BELL="${PORT_BELL:-18081}"
export PORT_TILL="${PORT_TILL:-18082}"
export PORT_COFFER="${PORT_COFFER:-18083}"
export PORT_MAST="${PORT_MAST:-18084}"
export PORT_CRATE="${PORT_CRATE:-18085}"
export PORT_MURMUR="${PORT_MURMUR:-18086}"
export PORT_STORAGE="${PORT_STORAGE:-8333}"
export PORT_STRIPE="${PORT_STRIPE:-12111}" # the fake Stripe
export PORT_CONSUL="${PORT_CONSUL:-8500}"
export PORT_JAEGER="${PORT_JAEGER:-16686}"
export PORT_METRICS="${PORT_METRICS:-8889}"
export PORT_MAILPIT="${PORT_MAILPIT:-8025}"
