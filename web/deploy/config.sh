#!/bin/sh
# Writes config.json from QUAY_CONTROL, LOOK_DOMAIN and CONSOLES before nginx starts.
set -eu
printf '{"server":"%s","look_domain":"%s","consoles":%s}\n' "${QUAY_CONTROL:-}" "${LOOK_DOMAIN:-}" "${CONSOLES:-null}" > /usr/share/nginx/html/config.json
