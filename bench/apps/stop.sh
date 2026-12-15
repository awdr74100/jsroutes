#!/bin/sh
# Remove what start.sh started: the containers labelled jsroutes-bench=1
# whose names begin jsroutes-bench-, their volumes, and the network. Nothing
# else is touched; the images stay, so the corpus can be started again.
set -eu
docker ps -a --filter label=jsroutes-bench=1 --format '{{.Names}}' |
  while read -r name; do
    case $name in
    jsroutes-bench-*) docker rm -f -v "$name" >/dev/null && echo "removed $name" ;;
    esac
  done
if docker network inspect jsroutes-bench-net >/dev/null 2>&1; then
  docker network rm jsroutes-bench-net >/dev/null && echo "removed jsroutes-bench-net"
fi
