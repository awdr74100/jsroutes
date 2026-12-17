# Real apps

How many of a real web app's API routes does jsroutes find from its live
page? Each app here is an open-source product run from its own official
image, pinned by digest, on 127.0.0.1; the truth is the app's own OpenAPI
document, served by the running app or taken from its repository at the tag
of the image. Nothing in the truth is written by hand, and nothing in it was
chosen after looking at what jsroutes prints.

| File | What it is |
|---|---|
| `apps.tsv` | Each app: port, image by digest, front end, bundler, backend, the page read, where its OpenAPI document comes from, the base the document's paths are relative to, and the API prefix its client puts in front of what the code writes |
| `start.sh [NAME ...]` | Starts the apps (all by default) with the least setup each runs with - sqlite where it can, a redis or postgres beside it where it must - on `127.0.0.1` only, as containers named `jsroutes-bench-*` labelled `jsroutes-bench=1` on a network of their own, and waits until each page answers |
| `stop.sh` | Removes those containers, their volumes and the network; keeps the images |
| `fetch-truth.sh [NAME ...]` | Fetches each OpenAPI document into `truth/raw/` and writes `truth/NAME.txt`, its routes as `METHOD /path` |
| `score.py` | Reads each running app's page with jsroutes and scores what it printed |
| `run.sh [BINARY]` | All of it, seven apps at a time: start, fetch the truth, score, stop; then the table of all |

## Running it

```sh
bench/apps/run.sh [path to a jsroutes binary]   # about 45 minutes, ~4 GB at most
```

or by hand, for some of the apps:

```sh
bench/apps/start.sh immich grafana              # all of them takes ~7 GB
bench/apps/fetch-truth.sh immich grafana        # the served documents need the apps up
python3 -I bench/apps/score.py [--binary PATH] [--no-scope-all] immich grafana [-- more jsroutes flags]
bench/apps/stop.sh
python3 -I bench/apps/score.py --table          # every app's last score
python3 -I bench/apps/score.py --binary PATH --snapshot --no-scope-all   # keep what was fetched in snapshot/, for bench/gate
```

Without `--binary`, `score.py` and `run.sh` build jsroutes from this
repository into `work/`. Each app's detail is kept in
`work/NAME/`: what jsroutes printed (`found.jsonl`), every request it made
(`fetched.txt`), the document's routes it did not find (`missed.txt`) and
what it printed that the document does not have (`noise.txt`).

## What is measured

For each app, `score.py` runs

    <binary> -silent -jsonl -u <page> -proxy <recorder>

where the recorder is a small HTTP proxy in `score.py` that keeps every
response jsroutes fetched and refuses every request but plain HTTP to
127.0.0.1 or localhost. It runs the same once more with `-scope all` and
says whether that found more, and which other hosts the page's scripts
came from (refused by the recorder: the bench reaches no host but this
machine). For the two apps whose page is a
server-rendered sign-in form (Paperless-ngx, Grocy) it also signs in with
start.sh's account and reads the page again with the session cookie
(`-H 'Cookie: ...'`); that is reported apart and not in the TOTAL.

The truth is the document's routes with its own base put in front
(`truth/NAME.txt`), so each is the URL the app serves. A route jsroutes
printed is a URL on the app's origin, made a path template: the query
dropped, every `{name}`, `${...}` and `:name` one `{x}`, compared without
case (the two .NET backends route without case).
It matches a document path whose every segment equals it, a `{x}` of the
document standing for any one segment; where several match, the ones with
the fewest `{x}`. HEAD and OPTIONS are left out of the documents.
A partial route - `{base}/rest`, printed where the code puts a base it
reads only at run time in front of a path - matches a document path that
is a base of up to three whole segments, none a `{x}`, followed by the
rest segment for segment: a literal of the rest only the same literal,
never a `{x}` of the document - with a base free to choose, any word would
otherwise land on a placeholder - and a `{x}` only a `{x}`. Where several
bases fit, the shortest. A rest of one segment is matched only behind no
base or the app's API prefix, so that one word does not match every path
that ends with it. Holding each app to a single base, the most common,
gives the same count. `python3 -I bench/apps/score_test.py` tests the
matching.

- **with method**: document routes (method + path) found with the right method.
- **+ path only**: document routes not found with their method whose path jsroutes printed with no method; a path printed only with another method counts as neither.
- **paths found**: document paths found at all; in brackets, those found at the URL the app serves them at. A route the code writes without the API prefix its client adds at run time (`/series` for `/api/v3/series`, the prefix column of `apps.tsv`), or as a relative URL that jsroutes resolves against the page's directory (`/web/Items` for `Items` read from `/web/`), is matched by its path all the same and counted only outside the brackets.
- **literal baseline**: document paths a plain reading of quoted literal paths in the same scripts finds - `bench/realworld`'s `LITERAL` rule, run over the bodies the recorder kept (whole scripts, and the inline scripts of pages).
- **not in doc**: distinct paths jsroutes printed on the app's origin that match no document path, `built` apart from `literal` and `partial`. Most literal ones are the front end's own page routes (`/login`, `/settings`), which no API document lists; a built one is more often a real miss of the matching or a wrong route.

## Caveats

- **Coverage of the document is a lower bound.** A front end does not call
  every route its server has - the documents hold admin, integration and
  public-API routes no page calls - so no app reaches 100%, and a
  difference between apps says as much about the app as about jsroutes.
- **The page is read as an anonymous visitor.** What a page does not load
  before sign-in is not read: a server-rendered login page (Grocy,
  Paperless-ngx's first page) loads none of the app's scripts.
- **A document's paths are relative to its own prefix**, and a route the
  code builds from a base it only knows at run time (read from the page,
  from `window`, from a config response) is printed without it, or not at
  all.
- Two apps speak to their server in another protocol than the one the
  document describes (see the notes below); their scores say that, not
  how well jsroutes reads them.
- `-max-requests` (500 by default) bounds what jsroutes fetches for one
  page; an app whose chunks are more than that is read in part. The run
  output gives the number of requests.

## The apps

Every image is the project's own (or linuxserver.io's, for Sonarr and
Grocy) at the version in `apps.tsv`. Candidates left out: Documenso (React
Router v7) and Umami (Next.js) - the first talks to its server over tRPC,
which no OpenAPI document describes, and needs more setup than it would
show; the second has no OpenAPI document. Portainer publishes none in its
repository. No Angular SSR or TanStack Start app with a document was found.

What each one shows, from its `work/NAME/` detail and its scripts:

- **jellyfin** - the SDK is generated by openapi-generator: each route is
  a literal template such as `'/Items/{itemId}'` that the code fills with
  `.replace()` and sends through a base known at run time, so the paths are
  found as literals (237) and none with a method. The older client builds
  `Notifications/` relative URLs from a server address known at run time.
  Its chunks are more than `-max-requests` allows.
- **gotify** - every call is `config.get('url') + 'application'`, the base
  being read at run time, through axios's own instance, which the bundle
  makes in a way the reader does not know for a client: those routes stay
  out. The two sent through `axios.create().request({url, method})` are
  printed as partial routes with their method.
- **vikunja** - the client is generated by @hey-api/openapi-ts:
  `client.get({url: '/projects/{project}/shares'})`, a `{name}` template
  in an object, sent through a client whose verb methods forward their
  own verb to one request function, with the base (`window.API_URL` +
  `/api/v2`) set at run time; jsroutes prints them as partial routes
  (`{base}/projects/{x}/shares`). The app calls `/api/v2`, while the
  document it serves is the `/api/v1` one: each partial route matches the
  document behind `/api/v1`, a base the scorer is free to choose, and
  none would behind the `/api/v2` the app sends.
- **komga** - hand-written axios services with a shared base: the case
  jsroutes is built for (120 routes with their method).
- **kavita**, **paperless** (signed in) - Angular, with the API base made
  at run time from `<base href>` (`` `${baseHref}api/` ``): each service's
  `this.baseUrl + 'account/...'` is sent through the framework's client,
  injected (`this.httpClient = inject(HttpClient)`) from a class in another
  module that the reader does not follow, so it is not known to be a
  client and the routes are left out.
- **mealie** - route tables of template literals with a shared prefix:
  180 paths to the literal baseline's 28; the method is only known where
  the call names it (126).
- **memos** - the document is the REST gateway generated from its protobuf
  services; the front end calls those services through a generated RPC
  client, and what jsroutes prints are resource names (`/memos/{x}`,
  `/instance/settings/{x}`), not the gateway's `/api/v1/...` paths.
- **sonarr** - `createAjaxRequest({url: '/series'})` with
  `window.Sonarr.apiRoot` put in front at run time: 55 paths found as
  literals, one at its full URL; the routes themselves are left out, since
  their base is unknown.
- **grafana** - most document paths are found by path, few at their full
  URL: much of the code writes routes relative to an `/api` base.
- **directus** - the client's base is worked out at run time from the
  page's address (`axios.create({baseURL: getRootPath()})`); its routes
  are printed as partial routes with their method (72) - here the base
  happens to be the root. Its request interceptor only adds an id, so it
  does not make them unknown.
- **immich** - the SDK is generated by oazapfts: its client is made from
  options bound to a name first (`m = {baseUrl: '/api'}, h = u(m)`), read
  as if written in the call, so its routes have `/api` and their method
  (35); those of a client whose base is set at run time are found as
  literals.
- **grocy** - server-rendered PHP with jQuery; the sign-in page loads
  none of the app's calls, and signed in none resolves either.
- **audiobookshelf** - Nuxt 2; a small document (31 paths).
- **karakeep** - the web front end calls tRPC (`/api/trpc/...`), the
  document describes the public REST API; and the first page is the
  sign-in page.
- **unleash** - more than three times the literal baseline, with methods.
- **nocodb** - the SDK generated from this same document is in the bundle,
  so every path is there to read, 157 routes with their method.
- **owncast** - Next.js static export (Turbopack chunks).
- **answer** - the first page is the install wizard, but the whole SPA is
  loaded (132 routes with their method).

Results move with jsroutes' own fetching: an app over `-max-requests`
(jellyfin, komga, nocodb, owncast) is read in part, and which part can
differ from run to run.
