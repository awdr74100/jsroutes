# Regression gate

Two builds of jsroutes, run over every real input this repository has, side
by side. The gate fails when the new build

- crashes (a non-zero exit, a panic or a fatal error) or times out on any
  input,
- no longer prints a route the old build printed, unless
  [`allow-removed.txt`](allow-removed.txt) says why that route was wrong,
- or takes more than twice as long, and more than a second, on any input.

Routes only the new build prints are listed and pass: read them for noise.

```sh
task bench:gate                 # origin/main against the working tree
task bench:gate -- v0.1.0 -v    # another ref, and every line removed and added
```

| Input | Read as |
| --- | --- |
| `apps/NAME` | the page of each app in `bench/apps`, served offline from `bench/apps/snapshot/NAME/` (see below) through a proxy of the gate's own, with `-u` |
| `realworld/NAME`, `wrappers/NAME` | each built front end, with `-f` (`-base` as `bench/wrappers/score.py` gives it) |
| `clients/vite`, `clients/webpack` | each build with `-f`, and its page served, with `-u` |
| anything in `inputs.local` | local corpora, one per line: `dir NAME PATH [-base URL]` or `site NAME PATH PAGEPATH` (not committed) |

Both builds read the same inputs concurrently, one input per core, each run
cut off after `-timeout` (two minutes). A slowdown measured beside other runs
is measured again alone before it fails.

## The snapshot

`bench/apps` needs nineteen containers and about 45 minutes; its snapshot
is what jsroutes fetched from each app - the page and every script, with
their status and headers - saved once:

```sh
bench/apps/start.sh
python3 -I bench/apps/score.py --binary OLD --snapshot --no-scope-all
python3 -I bench/apps/score.py --binary NEW --snapshot --no-scope-all
bench/apps/stop.sh
```

Each reading adds what it fetched, so snapshot with every build the gate is
to compare: what one build asks for and the snapshot lacks is answered 404.
The snapshot holds the apps' own code: it is not committed.
