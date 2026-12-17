# jsroutes

[![CI](https://github.com/awdr74100/jsroutes/actions/workflows/ci.yml/badge.svg)](https://github.com/awdr74100/jsroutes/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/awdr74100/jsroutes.svg)](https://pkg.go.dev/github.com/awdr74100/jsroutes)

**Find every API endpoint a web app's JavaScript calls — with its HTTP
method and parameters — even when the URL is assembled from pieces.**

Modern front ends almost never write an API address in one piece. The base
lives in a config file, the path in a service module, the HTTP method in a
client call:

```js
// config.js
export const API = "/api/v2";

// users.js
import { API } from "./config.js";

const http = axios.create({ baseURL: API });

export const deleteUser = (id) => http.delete(`/users/${id}`);
export const invite = (email, role) => http.post("/invites", { email, role });
```

Searching this code for URLs finds `/api/v2`, `/users/${id}` and
`/invites` — none of which is an endpoint. jsroutes reads the code the way
the browser would run it, and reports what is actually requested:

```console
$ jsroutes -u http://localhost:8080
DELETE http://localhost:8080/api/v2/users/{x}
POST http://localhost:8080/api/v2/invites
```

It never runs the code; it reads it. `{x}` marks a part that varies, such
as an ID.

## Install

```sh
go install github.com/awdr74100/jsroutes/cmd/jsroutes@latest   # Go 1.26 or newer
```

Or download a binary for Linux, macOS or Windows from the
[releases page](https://github.com/awdr74100/jsroutes/releases). Each
release is built by GitHub Actions with signed build provenance:

```sh
gh attestation verify jsroutes_<version>_<os>_<arch>.tar.gz -R awdr74100/jsroutes   # .zip on Windows
```

## Use

Give it a page. It fetches the page, every script the page loads, and the
chunks those scripts load later (lazy routes, code splitting):

```sh
jsroutes -u https://app.example.com
```

Many pages at once, from a file or a pipe — it fits after other recon
tools:

```sh
jsroutes -l urls.txt
subfinder -d example.com | httpx -silent | jsroutes
```

Or point it at a build on disk — the bundled `.js` output, not the source:

```sh
jsroutes -f dist/ -base https://app.example.com
```

Scripts a page loads from another site (a CDN, say) are fetched only with
`-scope all`; jsroutes says how many it left out.

### Output

One route per line, with its method when the code says one. Add `-jsonl`
for everything jsroutes knows about each route — where it was found, and
the names of the query and body parameters it is sent with:

```console
$ jsroutes -u http://localhost:8080 -jsonl
{"url":"http://localhost:8080/api/v2/users/{x}","method":"DELETE","kind":"built","source":"http://localhost:8080/users.js","page":"http://localhost:8080/"}
{"url":"http://localhost:8080/api/v2/invites","method":"POST","kind":"built","source":"http://localhost:8080/users.js","page":"http://localhost:8080/","body":["email","role"]}
```

- `{x}` stands for a part of the path that varies — an ID, a slug. Replace
  it with a real value before sending requests.
- `kind` is `built` for a route read from code that sends or builds it,
  `partial` for one sent behind a base the code reads only at run time
  (below), and `literal` for a path that is only written in the code.
  `-built` keeps the first two.
- Each route is printed once, however many pages call it; with `-jsonl`,
  `source` and `page` name the first place it was found.
- With `-f` and no `-base`, routes are paths rather than full URLs, and
  `source` is a `file://` URL.

A route the code sends behind a base it reads only at run time - from
`window`, the page or a configuration file - is printed with `{base}` in
front of what the code does show:

```js
const api = axios.create({ baseURL: window.API_URL });
api.delete(`/tasks/${id}`);
```

```console
$ jsroutes -f app.js
DELETE {base}/tasks/{x}
/tasks/{x}
```

**A line starting with `{base}` is not a URL.** `{base}` stands for
whatever the page puts in front of the path when it runs - an origin, a
prefix such as `/api/v1`, or both; find it in the page (its config, its
`<base href>`, the requests it makes) before sending anything. Such a
route is printed only when the code sends it and shows its method, and
not when a route whose base is known already ends with it. In JSON Lines
its `kind` is `partial` and its `url` starts with `{base}`. A path the
code writes whole is still printed as a literal beside it.

The exit status is 0 when every input was read, 1 when one could not be
(the run carries on with the rest) or `-o` could not be written, 2 for a
mistake on the command line,
and 130 when interrupted (143 for SIGTERM) — with what was found so far
written out. A second interrupt ends it at once.

### Flags

```
Input:
  -u URL             page to read; repeat for more. A host alone is read
                     over HTTPS
  -l FILE            file of pages, one per line; - for standard input
  -f PATH            script, or directory of scripts, on disk; repeat for
                     more; - reads one script from standard input
                     With none of these, pages are read from standard input.

Output:
  -o FILE            write to FILE instead of standard output
  -jsonl             write JSON Lines: url, method, kind, source, page,
                     and the query and body parameter names it is sent with
  -built             only routes read from code that sends or builds them,
                     not paths that are merely written in the code
  -silent            print no warnings

Scripts:
  -base URL          with -f: the page's URL, to make routes absolute
  -scope SCOPE       which scripts a page loads to fetch: origin, site
                     (the page's domain and its subdomains) or all
                     (default site)
  -max-requests N    requests for one page and its scripts, at most
                     (default 500)

Requests:
  -c N               pages read at once (default 10)
  -rate N            requests per second to one host and port, at most
                     (default 10)
  -timeout DURATION  time one request may take (default 10s)
  -H 'Name: value'   header to send to the page's site; repeat for more.
                     Host sets the host asked for; Accept-Encoding is
                     refused
  -proxy URL         HTTP, HTTPS or SOCKS5 proxy (http://, https://,
                     socks5://, socks5h://); without it, HTTPS_PROXY,
                     HTTP_PROXY and NO_PROXY are honoured
  -insecure          accept any TLS certificate
  -user-agent UA     User-Agent to send (default jsroutes/VERSION)
```

To read pages behind a login, pass the session: `-H 'Cookie: session=…'`.
Headers you give are only ever sent to the page's own site.

## What it understands

- **Bundles:** webpack 3, 4 and 5 (including the newest export format),
  Vite and Rollup, esbuild, Turbopack; lazy chunks named by a bundler's
  runtime, Next.js build manifests, React Router manifests; ES modules
  named by an import map (Rails' default, and the import-map polyfill),
  each module it lists fetched and linked through it.
- **Frameworks:** React, Next.js, Vue, Nuxt, Angular, Svelte and
  SvelteKit, React Router, SolidStart, Qwik, Astro islands, plain pages
  with jQuery. Calls a framework makes on its server - loaders, server
  functions - never reach the browser, and are not in what it reads.
- **HTTP clients:** `fetch`, `XMLHttpRequest`, axios and redaxios, ky,
  ofetch and `$fetch`, wretch, superagent, jQuery, Angular `HttpClient`,
  openapi-fetch, RTK Query, tRPC, GraphQL
  clients, a client object whose verb methods each forward their own verb
  to one request function (`get: c("GET")`, as generated API clients
  write it), `EventSource`, `WebSocket`, `sendBeacon`, and forms - in the
  page's HTML and those a script renders; a request object made with its
  method (`new FetchRequest("post", url)`, as Rails' request.js writes it)
  where the scripts define the class and it sends.
- **Your own code:** constants across files, client instances shared
  between modules, wrapper functions a few levels deep, interceptors that
  add a base URL, environment-variable fallbacks; API clients written as a
  class - each instance with the base its constructor is given, also
  classes compiled for older browsers - or as an object of methods, and
  helpers that build a URL from their arguments.

When a value could be more than one thing, jsroutes leaves the route out
rather than guess: a wrong endpoint wastes more time than a missing one.
A base the code reads only at run time is not guessed either: the route
is printed with `{base}` in its place, where the code clearly puts a base
in front of a path - a client created with a base it cannot read, or a
value it cannot read joined to a path that starts with `/` or with a word
and `/` - and sends it with something known to send requests: `fetch`,
`XMLHttpRequest`, a call given the request's method, a client a factory
made, an HTTP library's global. A client object whose verb methods forward
their own verb to one request function takes its base from the function
that makes it, which is not read: its requests (`client.get({url})`) are
printed with `{base}`. Where more than the base is unknown - an
interceptor that rewrites a request's URL or method, a word joined to a
value (`size + "px"`), a `get` of an object that may be a cache, a form
or a client handed in from outside - the route is left out, and its path
is still printed as a literal if the code writes it whole.

## How well it works

Measured on three benchmarks in [`bench/`](bench), each with a truth
written independently of jsroutes:

| Benchmark | What it is | Literal strings alone | jsroutes |
| --- | --- | --- | --- |
| [`realworld`](bench/realworld) | 15 front ends of one app (React, Next.js, Angular with and without SSR, Vue 2 & 3, Svelte, TanStack Start, React Router 7 & 8, Nuxt 3, SolidStart, Qwik, Astro), truth from their source | 57 / 122 paths | **122 / 122 paths, 192 / 194 with the right method**, 5 routes not in the API |
| [`wrappers`](bench/wrappers) | 11 open-source front ends whose API client is a class or an object of their own, truth from their source | — | **124 / 216 with the right method, 0 printed with a wrong base** |
| [`clients`](bench/clients) | one module per HTTP client library, built with Vite 8 and webpack 5 | — | **36–37 / 38 with the right method** |
| [`apps`](bench/apps) | 19 open-source apps in Docker, read from their live page, truth from their own OpenAPI documents | 1197 / 2882 paths | **1536 / 2882 paths, 1114 / 3803 routes with the right method** |

The `apps` numbers are a lower bound: a front end rarely calls every
endpoint its server has. Some apps learn their API base only at run time;
their routes are printed as partial (`{base}/...`) and matched by what
follows the base.

**Speed.** A page's scripts are fetched in parallel — each host's rate
limit still holds — and parsed in parallel on every CPU core, in time
linear in their size. On an Apple M2 Max, the 3 MB of scripts of
[OWASP Juice Shop](https://owasp.org/www-project-juice-shop/) are read in
about 0.45 s; `go test -bench .` measures a synthetic bundle of 500
modules.

## Safe to point at anything

jsroutes is built to read hostile sites: work and memory are bounded,
parsing is linear-time, requests are GET-only and rate-limited, credentials
never leave the page's site, a public page cannot make it connect to your
private network (through a proxy, only by the host's form), and a script
cannot forge or garble its output. See [SECURITY.md](SECURITY.md) for the
exact guarantees.

## Go library

```go
import "github.com/awdr74100/jsroutes"

res := jsroutes.Resolve(ctx, []jsroutes.Script{
	{URL: "https://app.example.com/config.js", Source: configJS},
	{URL: "https://app.example.com/users.js", Source: usersJS},
}, nil)
for _, r := range res.Routes {
	fmt.Println(r.Method, r.Path, r.Body) // DELETE /api/v2/users/{x} []
}
```

Routes sent behind a base read only at run time are in `res.Partial`, with
`Path` the part after the base; they are never in `res.Routes`.

See the [package documentation](https://pkg.go.dev/github.com/awdr74100/jsroutes).
Until 1.0, minor releases may change the API.

## Contributing

Bug reports with the smallest script that shows a missed or wrong route are
the most useful thing you can send. See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE)
