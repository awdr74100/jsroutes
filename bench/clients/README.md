# HTTP client benchmark

One small module per HTTP client library, each written the way that
library's documentation shows, with the routes it requests listed in
`truth.json` before jsroutes ran. The modules are built twice, with Vite
(Rollup's successor, rolldown) and webpack 5 in production mode, so the
code jsroutes reads is minified the way real sites ship it.

Libraries: axios, redaxios, ky, ofetch, wretch, openapi-fetch, superagent,
jQuery, `fetch`, `XMLHttpRequest`, `EventSource`, `sendBeacon`, a fetch
wrapper, graphql-request, and a lazily loaded chunk.

```sh
bench/clients/build.sh                      # needs Docker; output in dist/
python3 -I bench/clients/score.py [BINARY]  # builds jsroutes when no binary is given
```

Each build is read two ways: the directory on disk (`-f`), and served as a
site and read from its page (`-u`), which also tests finding the lazy
chunk. A route counts when its path and method both match.
