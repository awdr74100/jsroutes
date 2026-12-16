#!/bin/sh
# Build REF (default origin/main) and the working tree, and run the gate
# between them: bench/gate fails on a crash, a timeout, a slowdown or a route
# the working tree no longer prints. Arguments after the ref go to the gate.
set -eu
root=$(git rev-parse --show-toplevel)
ref=${1:-origin/main}
[ $# -gt 0 ] && shift
tmp=$(mktemp -d)
trap 'git -C "$root" worktree remove --force "$tmp/old" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
git -C "$root" worktree add -q --detach "$tmp/old" "$ref"
(cd "$tmp/old" && go build -o "$tmp/jsroutes-old" ./cmd/jsroutes)
(cd "$root" && go build -o "$tmp/jsroutes-new" ./cmd/jsroutes)
cd "$root"
go run ./bench/gate -old "$tmp/jsroutes-old" -new "$tmp/jsroutes-new" "$@"
