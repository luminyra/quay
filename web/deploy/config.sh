#!/bin/sh
# Writes config.json from QUAY_CONTROL and LOOK_DOMAIN before nginx starts.
set -eu
printf '{"server":"%s","look_domain":"%s"}\n' "${QUAY_CONTROL:-}" "${LOOK_DOMAIN:-}" > /usr/share/nginx/html/config.json
