#!/bin/sh
# Build the client corpus with each bundler, in a container of its own: no
# capabilities, the source read-only, only the build written back to dist/.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$here/dist"
docker run --rm --cap-drop ALL --security-opt no-new-privileges \
  -v "$here:/src:ro" -v "$here/dist:/out" node:22 sh -c '
    set -e
    cp -r /src /w && cd /w && rm -rf dist node_modules
    npm install --no-audit --no-fund >/tmp/install.log 2>&1 || { tail -20 /tmp/install.log; exit 1; }
    npx vite build >/tmp/vite.log 2>&1 || { tail -20 /tmp/vite.log; exit 1; }
    npx webpack --config webpack.config.cjs >/tmp/webpack.log 2>&1 || { tail -20 /tmp/webpack.log; exit 1; }
    printf "<!doctype html><html><head><script src=\"/%s\"></script></head></html>\n" "$(cd dist/webpack && ls main.*.js)" > dist/webpack/index.html
    rm -rf /out/vite /out/webpack && cp -r dist/vite dist/webpack /out/'
for b in vite webpack; do echo "$b: $(find "$here/dist/$b" -name '*.js' | wc -l | tr -d ' ') scripts"; done
