#!/bin/sh
# Runs the whole platform chain once, apart from everything else that runs
# on this machine, and cleans up.
#
#   ./run.sh                 build, start, check everything, stop, delete
#   ./run.sh -keep           the same, but leave it running until Ctrl-C
#   ./run.sh -only login,pay only the named groups (setup always runs)
#   ./run.sh clean           remove what an interrupted run left behind
#
# It builds the repositories beside quay. LUMINYRA_WORKSPACE names another
# workspace, whose repositories stand in for those that are not beside it.
set -eu
cd "$(dirname "$0")"
beside=$(cd ../../.. && pwd)
workspace=${LUMINYRA_WORKSPACE:-$beside}
mkdir -p .run/bin
# The modules of the workspace's go.work, and this one.
{
    echo 'go 1.27.5'
    echo 'use ('
    echo '	..'
    sed -n 's/^[[:space:]]*\.\/\(.*\)$/\1/p' "$workspace/go.work" | while read -r m; do
        case ${m%%/*} in berth | coffer | atoll | isle | keel | lark) continue ;; esac
        if [ -d "$beside/${m%%/*}" ]; then dir=$beside/$m; else dir=$workspace/$m; fi
        if [ -e "$dir/go.mod" ]; then echo "	$dir"; fi
    done
    echo ')'
} > .run/go.work
cp "$workspace/go.work.sum" .run/go.work.sum
GOWORK=$PWD/.run/go.work; export GOWORK
go build -o .run/bin/chain ./cmd/chain
exec .run/bin/chain "$@"
