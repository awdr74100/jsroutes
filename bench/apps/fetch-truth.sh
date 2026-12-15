#!/bin/sh
# Fetch each app's OpenAPI document - from the running app where it serves
# one, else from its repository at the tag of its image - into truth/raw/,
# then write truth/NAME.txt, its routes as METHOD PATH lines, with score.py.
# Nothing here is written by hand: the truth is the app's own document.
#
#     bench/apps/fetch-truth.sh [NAME ...]   # after start.sh, for served ones
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tab=$(printf '\t')
pass=jsroutes-bench-pass # start.sh's
mkdir -p "$here/truth/raw"
if [ $# -eq 0 ]; then
  # shellcheck disable=SC2046 # names are single words, split on purpose
  set -- $(grep -v '^#' "$here/apps.tsv" | cut -f1)
fi
status=0
for app; do
  row=$(awk -F "$tab" -v n="$app" '$1 == n' "$here/apps.tsv")
  port=$(echo "$row" | cut -f2)
  spec=$(echo "$row" | cut -f8)
  case $spec in
  *.yaml | *.yml) out=$here/truth/raw/$app.yaml ;;
  *) out=$here/truth/raw/$app.json ;;
  esac
  rm -f "$here/truth/raw/$app.json" "$here/truth/raw/$app.yaml"
  case $app in # what serving the document asks for
  directus) auth="Authorization: Bearer $pass" ;;
  paperless) auth="Authorization: Basic $(printf 'admin:%s' "$pass" | base64)" ;;
  *) auth="X-Bench: none" ;;
  esac
  case $spec in
  https://*) url=$spec ;;
  *) url=http://127.0.0.1:$port$spec ;;
  esac
  if curl -fsS -m 60 -H "$auth" -o "$out" "$url"; then
    echo "$app: $url"
  else
    echo "$app: could not fetch $url" >&2
    rm -f "$out"
    status=1
  fi
done
python3 -I "$here/score.py" --extract "$@"
exit $status
