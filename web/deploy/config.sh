#!/bin/sh
# Writes config.json from QUAY_CONTROL before nginx starts.
set -eu
printf '{"server":"%s"}\n' "${QUAY_CONTROL:-}" > /usr/share/nginx/html/config.json
