#!/bin/sh
# Start the apps of apps.tsv - all, or those named - each from its pinned
# image with the least setup it runs with, published on 127.0.0.1 only, and
# wait until each answers its page. Every container is named
# jsroutes-bench-* and labelled jsroutes-bench=1, on a network of its own;
# stop.sh removes them and their volumes. The passwords below are for these
# throwaway local containers and nothing else.
#
#     bench/apps/start.sh [NAME ...]
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tab=$(printf '\t')
net=jsroutes-bench-net
pass=jsroutes-bench-pass

# Helper images, pinned like the apps.
valkey=docker.io/valkey/valkey:9@sha256:418652cfb58ef879d4978c33553735d7147016032d5aefaa14c828e611eb9dfd
immich_pg=ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0@sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23
postgres=postgres:17-alpine@sha256:69bacad2d537e24ac7f3e54cf875c3f0c2e8a985a40db3f63d27ab777748cd67

field() { # field NAME COLUMN: a column of an app's row
  awk -F "$tab" -v n="$1" -v c="$2" '$1 == n { print $c }' "$here/apps.tsv"
}

run() { # run NAME CONTAINER-PORT [docker options...] [-- command...]
  name=$1 cport=$2
  shift 2
  docker rm -f -v "jsroutes-bench-$name" >/dev/null 2>&1 || true
  docker run -d --name "jsroutes-bench-$name" --label jsroutes-bench=1 \
    --network "$net" --network-alias "$name" \
    -p "127.0.0.1:$(field "$name" 2):$cport" "$@" "$(field "$name" 3)" >/dev/null
}

helper() { # helper NAME IMAGE [docker options...]: a service no port reaches
  name=$1 image=$2
  shift 2
  docker rm -f -v "jsroutes-bench-$name" >/dev/null 2>&1 || true
  docker run -d --name "jsroutes-bench-$name" --label jsroutes-bench=1 \
    --network "$net" --network-alias "$name" "$@" "$image" >/dev/null
}

start() {
  port=$(field "$1" 2)
  url=http://127.0.0.1:$port
  case $1 in
  jellyfin) run jellyfin 8096 ;;
  gotify) run gotify 80 ;;
  vikunja)
    run vikunja 3456 -e "VIKUNJA_SERVICE_PUBLICURL=$url/" -e VIKUNJA_SERVICE_SECRET=$pass \
      -e VIKUNJA_DATABASE_PATH=/tmp/vikunja.db -e VIKUNJA_FILES_BASEPATH=/tmp/files
    ;;
  komga) run komga 25600 ;;
  kavita) run kavita 5000 ;;
  mealie) run mealie 9000 -e "BASE_URL=$url" ;;
  memos) run memos 5230 ;;
  sonarr) run sonarr 8989 -e PUID=1000 -e PGID=1000 -e TZ=Etc/UTC ;;
  grafana) run grafana 3000 ;;
  directus)
    run directus 8055 -e SECRET=$pass -e ADMIN_EMAIL=admin@example.com \
      -e ADMIN_PASSWORD=$pass -e ADMIN_TOKEN=$pass -e DB_CLIENT=sqlite3 \
      -e DB_FILENAME=/directus/database/data.db -e "PUBLIC_URL=$url"
    ;;
  paperless)
    helper paperless-redis "$valkey"
    run paperless 8000 -e PAPERLESS_REDIS=redis://paperless-redis:6379 \
      -e PAPERLESS_DBENGINE=sqlite -e PAPERLESS_SECRET_KEY=$pass \
      -e PAPERLESS_ADMIN_USER=admin -e PAPERLESS_ADMIN_PASSWORD=$pass \
      -e "PAPERLESS_URL=$url"
    ;;
  immich)
    helper immich-redis "$valkey"
    helper immich-db "$immich_pg" --shm-size 128m -e POSTGRES_PASSWORD=$pass \
      -e POSTGRES_USER=postgres -e POSTGRES_DB=immich -e POSTGRES_INITDB_ARGS=--data-checksums
    run immich 2283 -e DB_HOSTNAME=immich-db -e DB_USERNAME=postgres \
      -e DB_PASSWORD=$pass -e DB_DATABASE_NAME=immich -e REDIS_HOSTNAME=immich-redis \
      -e IMMICH_MACHINE_LEARNING_ENABLED=false
    ;;
  grocy) run grocy 80 -e PUID=1000 -e PGID=1000 -e TZ=Etc/UTC ;;
  audiobookshelf) run audiobookshelf 80 ;;
  karakeep)
    run karakeep 3000 -v /data -e DATA_DIR=/data -e NEXTAUTH_SECRET=$pass -e "NEXTAUTH_URL=$url"
    ;;
  unleash)
    helper unleash-db "$postgres" -e POSTGRES_PASSWORD=$pass -e POSTGRES_DB=unleash
    run unleash 4242 -e "DATABASE_URL=postgres://postgres:$pass@unleash-db:5432/unleash" \
      -e DATABASE_SSL=false
    ;;
  nocodb) run nocodb 8080 -e "NC_PUBLIC_URL=$url" ;;
  owncast) run owncast 8080 ;;
  answer) run answer 80 ;;
  *)
    echo "start.sh: no app named $1 in apps.tsv" >&2
    return 1
    ;;
  esac
}

if [ $# -eq 0 ]; then
  # shellcheck disable=SC2046 # names are single words, split on purpose
  set -- $(grep -v '^#' "$here/apps.tsv" | cut -f1)
fi
docker network inspect "$net" >/dev/null 2>&1 ||
  docker network create --label jsroutes-bench=1 "$net" >/dev/null
for app; do
  if start "$app"; then echo "$app: started"; else echo "$app: did not start" >&2; fi
done

# Wait for every page at once: an app is up once its page answers with
# anything but a gateway error.
deadline=$(($(date +%s) + ${JSROUTES_BENCH_WAIT:-420}))
pending=$*
while [ -n "$pending" ] && [ "$(date +%s)" -lt "$deadline" ]; do
  left=
  for app in $pending; do
    code=$(curl -s -o /dev/null -m 5 -w '%{http_code}' "http://127.0.0.1:$(field "$app" 2)$(field "$app" 7)" || true)
    case $code in
    2?? | 3?? | 401) echo "$app: up ($code) at http://127.0.0.1:$(field "$app" 2)$(field "$app" 7)" ;;
    *) left="$left $app" ;;
    esac
  done
  pending=${left# }
  [ -z "$pending" ] || sleep 3
done
for app in $pending; do
  echo "$app: not answering; docker logs jsroutes-bench-$app" >&2
done
[ -z "$pending" ]
