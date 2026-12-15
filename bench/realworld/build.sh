#!/bin/sh
# Build every RealWorld front end in apps.tsv, each at its pinned commit and
# in a container of its own: no capabilities, the source read-only, only the
# build output written back. Output goes to work/dist/NAME. Names given as
# arguments build only those.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
work=$here/work
mkdir -p "$work/src" "$work/dist" "$work/logs"
grep -v '^#' "$here/apps.tsv" | while IFS="$(printf '\t')" read -r name repo commit image out; do
  if [ $# -gt 0 ]; then
    case " $* " in *" $name "*) ;; *) continue ;; esac
  fi
  src=$work/src/$name
  if [ ! -d "$src/.git" ]; then
    git init -q "$src"
    git -C "$src" remote add origin "$repo"
  fi
  git -C "$src" fetch -q --depth 1 origin "$commit"
  git -C "$src" checkout -q --force FETCH_HEAD
  # some front ends take their theme or API types from a submodule
  git -C "$src" submodule -q update --init --depth 1 --recursive
  rm -rf "$work/dist/$name"
  mkdir -p "$work/dist/$name"
  if docker run --rm --cap-drop ALL --security-opt no-new-privileges -e CI=false \
    -v "$src:/src:ro" -v "$work/dist/$name:/out" "$image" sh -c "
      cp -r /src /w && cd /w && rm -rf .git node_modules &&
      npm install --no-audit --no-fund --legacy-peer-deps &&
      npm run build && cp -r $out/. /out/" >"$work/logs/$name.log" 2>&1; then
    echo "$name: $(find "$work/dist/$name" -name '*.js' | wc -l | tr -d ' ') scripts"
  else
    echo "$name: build failed, see $work/logs/$name.log" >&2
  fi
done
