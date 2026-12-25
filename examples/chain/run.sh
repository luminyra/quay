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
# Without a go.work there, as in CI, it builds the services alone, with the
# libraries that their go.mod files name.
set -eu
cd "$(dirname "$0")"
beside=$(cd ../../.. && pwd)
workspace=${LUMINYRA_WORKSPACE:-$beside}
mkdir -p .run/bin
# The modules of the workspace's go.work, or of the services, and this one.
modules() {
    if [ -e "$workspace/go.work" ]; then
        sed -n 's/^[[:space:]]*\.\/\(.*\)$/\1/p' "$workspace/go.work"
        return
    fi
    for repo in quay ward weir till bell mast crate murmur pier lark atoll; do
        dir=$beside/$repo
        [ -d "$dir" ] || dir=$workspace/$repo
        if [ ! -e "$dir/go.mod" ]; then
            echo "run.sh: $repo is neither in $beside nor in $workspace" >&2
            return 1
        fi
        (cd "$dir" && find . -name go.mod -not -path '*/examples/*' -not -path '*/integration/*' -not -path '*/node_modules/*' | sed "s|^\./|$repo/|; s|/go\.mod\$||")
    done
}
modules > .run/modules
{
    echo 'go 1.27.5'
    echo 'use ('
    echo '	..'
    while read -r m; do
        case ${m%%/*} in berth | coffer | isle | keel) continue ;; esac
        if [ -d "$beside/${m%%/*}" ]; then dir=$beside/$m; else dir=$workspace/$m; fi
        if [ -e "$dir/go.mod" ]; then echo "	$dir"; fi
    done < .run/modules
    echo ')'
} > .run/go.work
if [ -e "$workspace/go.work.sum" ]; then
    cp "$workspace/go.work.sum" .run/go.work.sum
fi
GOWORK=$PWD/.run/go.work; export GOWORK
go build -o .run/bin/chain ./cmd/chain
exec .run/bin/chain "$@"
