<!--
The PR title is the commit on main and drives the changelog:
`type(scope): subject`, a lowercase subject, and a scope from
CONTRIBUTING.md (resolve, fetch, cli, lib, bench, deps, repo).
-->

## Description

<!-- What this solves and why. Link the issue: Fixes #123. -->

## Checklist

- [ ] `task check` passes
- [ ] Each new rule has a test that finds a route and one that must not
- [ ] For changes to what is read: `task bench` before and after, totals below, none lower
- [ ] README / AGENTS.md updated where behaviour changed

## Benchmark

<!-- Before:  TOTAL {...}
     After:   TOTAL {...} -->
