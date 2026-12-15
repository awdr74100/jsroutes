# RealWorld benchmark

Seven front ends of the same app — the [RealWorld](https://github.com/gothinkster/realworld)
"Conduit" clone, written by different authors in React, Next.js, Angular,
Vue 2, Vue 3 and Svelte — each calling the same documented API. They cover
webpack 3 and 4, esbuild, and Vite with rolldown and with Rollup, and the most common ways of
calling an API: wrapper functions, `axios.defaults.baseURL`, constants
imported into templates, an Angular interceptor, generated clients.

| File | Role |
| --- | --- |
| `apps.tsv` | Each front end: repository, pinned commit, Node image, build output |
| `truth.json` | The API routes each front end calls, written from its source before jsroutes ran |
| `build.sh [NAME ...]` | Clones each front end (or those named) at its commit, with its submodules, and builds it in a container of its own |
| `score.py` | Runs jsroutes on each build and scores it against `truth.json` |

```sh
bench/realworld/build.sh                      # needs Docker; output in work/
python3 -I bench/realworld/score.py [BINARY]  # builds jsroutes when no binary is given
```

For each front end, `score.py` counts the API paths found, the routes
found with the right method, and routes reported that are not in the API
(`noise`), beside a baseline of reading literal path strings alone. The
SvelteKit app calls its API from the server, so its client has no API
calls: it is scored for noise only.
