# Contributing

Thanks for helping. Bug reports with a script that shows the problem are the
most useful thing you can send: the smallest JavaScript that gives a wrong
route, or misses one, and the route you expected.

## Development

Go (the version in `go.mod`), [golangci-lint](https://golangci-lint.run) and
[Task](https://taskfile.dev).

```sh
task check   # what CI runs: format, go.mod, lint, tests, race, build
task bench         # the RealWorld and client benchmarks; need Docker and Python 3
task bench:apps    # real apps scored against their OpenAPI documents; about 45 minutes
```

## What a change must show

- **Equal or better.** A change to what is read must not lose a route the
  last release found. Run `task bench` before and after and put both totals
  in the PR (and `task bench:apps` for larger changes). A change that drops
  something on purpose says why that is better.
- **No guessing.** A route is reported only where the code shows it. When a
  value could be more than one thing, leave the route out.
- **No rule for one app.** Every rule follows the language or how bundlers
  and HTTP clients work, and must hold for code nobody has seen. Nothing is
  written for one framework's app, one site or one benchmark.
- **Tests both ways.** Each rule gets a table row where it finds a route
  and one where the same code, changed in one place, must not. A test that
  would still pass with the rule removed is not a test of it.

## Commits and pull requests

[Conventional Commits](https://www.conventionalcommits.org/): `type(scope): subject`.
PRs are squash-merged and the PR title becomes the commit on `main`, so the
title is checked (`semantic-pr.yml`). The changelog and the version are
derived from these commits.

**Type:** `feat` `fix` `perf` `refactor` `docs` `test` `ci` `build` `chore` `style`.
There is no `revert`: type a revert by its effect (`fix(resolve): …`).

**Scope (required):** what a reader of the changelog sees change.

| Scope     | Covers                                                                        |
| --------- | ----------------------------------------------------------------------------- |
| `resolve` | What is read from scripts: values, modules, bundlers, clients, wrappers       |
| `fetch`   | What is requested: pages, scripts, scope, headers, limits                     |
| `cli`     | The command: flags, output, exit status                                       |
| `lib`     | The Go API                                                                    |
| `bench`   | The benchmark and its corpus                                                  |
| `deps`    | Dependency updates                                                            |
| `repo`    | CI, release tooling, repository docs                                          |
| `release` | The release commit `scripts/release.sh` makes; never used by hand             |

**Subject:** imperative, lowercase first letter, no period.

## License

By contributing you agree that your contributions are licensed under the
[MIT License](LICENSE).
