# jsroutes — guide for contributors and coding agents

jsroutes finds the API routes a web client's JavaScript calls, including
routes it assembles from a base and a path across names, modules and
functions, and the parameters they are sent with. It reads scripts as text
and never executes them.

## Layout

| Path                    | Role                                                                     |
| ----------------------- | ------------------------------------------------------------------------ |
| `jsroutes.go`           | `Resolve`: reading scripts in parallel, the scan for routes, fragments, route shape, methods. |
| `lex.go`                | Tokens and templates; plain backquoted strings become strings.           |
| `scope.go`, `scopes.go` | Lexical scopes, bindings, writes, and what could change an object.       |
| `module.go`             | ES modules; webpack 3–5 module tables, export lists, the runtime's require; classes. |
| `eval.go`               | Values of expressions: concatenation, templates, `\|\|`, `??`, ternaries. |
| `wrap.go`               | Functions whose parameters reach a request, filled from their calls.     |
| `clients.go`            | HTTP clients given a base, however they are made and called.             |
| `params.go`             | Query and body parameter names.                                          |
| `apis.go`               | Request shapes of their own: RTK Query, tRPC, GraphQL clients.           |
| `chunks.go`             | `ReadLoads`: the scripts a script loads, and the chunks a bundler runtime names by id. |
| `internal/fetch`        | Fetching a page and its scripts: scope, budget, rate, headers, private addresses. |
| `internal/literal`      | Paths written out whole.                                                 |
| `cmd/jsroutes`          | The command: flags, input, output.                                       |
| `bench/realworld`       | Fifteen front ends of one app at pinned commits, truth from their source. |
| `bench/clients`         | One module per HTTP client library, built with Vite and webpack.         |
| `bench/apps`            | Real open-source apps in Docker, scored against their own OpenAPI documents. |
| `bench/wrappers`        | Eleven real front ends calling their API through an object or class client of their own, truth from their source. |
| `bench/gate`            | Two builds run over every real input, side by side: a crash, a slowdown or a route lost fails. |
| `scripts/release.sh`    | Cutting a release.                                                       |

## Rules of the reader

These hold for every change. A change that weakens one is a design change
and says so.

- **A value is known only where it cannot be otherwise.** A name stands for
  a value where it is bound once and nothing could change it; anything else
  is unknown, and an unknown in a route's path is `{x}` or no route.
  Leaving a route out is always preferred to reporting a wrong one. The one
  unknown that is reported is a base read at run time in front of a path
  the code shows: the route is partial (`Result.Partial`, `{base}` in the
  output), never put on the page's origin.
- **General rules only.** Every rule follows the language, a bundler's
  output format or an HTTP client's documented API, and rests on what
  survives minification: property names, option keys, call shapes — never
  the name of an imported function. Nothing is written for one
  application, site or benchmark.
- **Bounded.** Tokens per script, routes, recursion depth, nesting, chains,
  calls and fills have fixed limits. Work is linear in the input, and long
  passes stop when the context ends.
- **Deterministic.** The same scripts give the same routes in the same
  order. Map iteration order never reaches output.
- **Fragments are honest.** A literal is a fragment only if every
  appearance of it went into a route that was built, and none of those
  routes addresses an item of it: `/books` of `/books/{x}` is a path of
  its own.

## Rules of the command

- Fetches only GET, at most `-rate` a second per host, within `-scope`, a
  request budget per page (`-max-requests`, redirects counted) and fixed
  size limits.
- Headers from `-H` go only to the page's site, never down to plain HTTP,
  and are dropped from a redirect that leaves it.
- A public page never reaches a private address: checked on the address
  connected to, with separate connection pools for private pages.
- The same site gives the same output: a page's scripts are fetched in
  parallel but settled in the order they were started.
- Exit 0 when every input was read, 1 when one was not or `-o` could not
  be written, 2 for a wrong command line, 130 when interrupted (143 for
  SIGTERM). Warnings go to stderr, routes to stdout or `-o`; control
  characters in a route or a warning are escaped.
- The help text is written by hand in `usage`; tests hold it to the flags
  and to `README.md`.

## Commands

```sh
task check      # format, go.mod, lint, tests, race, build: what CI runs
task workflows  # lint the workflows and the release configuration
task bench      # the RealWorld and client benchmarks (Docker)
task bench:apps # real apps scored against their OpenAPI documents (Docker, ~45 min)
task release    # cut a release (maintainers)
```

## Verifying a change

1. `task check` passes.
2. A change to the reader or the fetcher passes `task bench:gate` (main
   against the working tree, over every real input, the bench/apps snapshot
   included): no crash, no timeout, no route lost that
   `bench/gate/allow-removed.txt` does not explain, nothing twice as slow.
   Its summary goes in the PR, with the totals of `bench/realworld`,
   `bench/clients` and `bench/wrappers` before and after; no total may drop
   and noise may not rise.
3. Each new rule has a table row that finds a route and one that must not,
   and the second fails if the rule's guard is removed. Check this by
   breaking the guard and watching a test fail.
4. Behaviour shown in `README.md` is run, not assumed.

## Conventions

- Comments are English, short, and say why, not what. Exported names are
  documented (`godoclint`).
- Errors wrap with `%w`.
- Every goroutine has an owner, a way to stop, and recovers from panics at
  its boundary.
- Tests sit beside the code, named `Test<Unit>_<Behaviour>`, as table rows
  where they can be.
- Commits follow Conventional Commits with a required scope; see
  `CONTRIBUTING.md`.
- No third-party project is named in code, comments or commits as the
  source of a design.

## Releasing

`task release` runs `scripts/release.sh`: it needs git-cliff (`brew install
git-cliff`), a clean `main` equal to `origin/main` and a terminal, offers the
version git-cliff infers (before 1.0 a feature bumps the minor, a fix the
patch; `v1.0.0` only by choice), runs the tests, adds the new release to the
top of `CHANGELOG.md` - each entry linked to its pull request, each
contributor to their account through the gh CLI's token - commits
`chore(release): vX.Y.Z`,
tags, and asks before pushing (default no). The maintainer's push to `main`
bypasses the pull-request rule for this one commit. The pushed tag starts
`release.yml`: tests, GoReleaser builds a draft release for every platform,
build provenance is attested, and only then is the release published with
the changelog's section as its notes.
