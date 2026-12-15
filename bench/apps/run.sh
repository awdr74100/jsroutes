#!/bin/sh
# The whole benchmark, a group of apps at a time so that all of them need
# not fit in memory at once: start a group, fetch its truth, score it, stop
# it; then print the table of every app.
#
#     bench/apps/run.sh [path to a jsroutes binary]
#     JSROUTES_BENCH_GROUP=7   apps started at once
set -eu
here=$(cd "$(dirname "$0")" && pwd)
size=${JSROUTES_BENCH_GROUP:-7}
binary=${1:-}
if [ -z "$binary" ]; then
  mkdir -p "$here/work"
  binary=$here/work/jsroutes
  (cd "$here/../.." && go build -o "$binary" ./cmd/jsroutes)
fi

group() {
  # shellcheck disable=SC2086 # a list of single-word names, split on purpose
  {
    "$here/start.sh" $1 || echo "run.sh: not every app of [$1] started" >&2
    "$here/fetch-truth.sh" $1 || echo "run.sh: not every document of [$1] was fetched" >&2
    python3 -I "$here/score.py" --binary "$binary" $1 || true
  }
  "$here/stop.sh" >/dev/null
}

"$here/stop.sh" >/dev/null
rm -f "$here"/work/*/score.json
batch='' n=0
# shellcheck disable=SC2013 # names are single words
for app in $(grep -v '^#' "$here/apps.tsv" | cut -f1); do
  batch="$batch $app" n=$((n + 1))
  if [ "$n" -ge "$size" ]; then
    group "$batch"
    batch='' n=0
  fi
done
[ -z "$batch" ] || group "$batch"
python3 -I "$here/score.py" --table
