"""Score jsroutes against the client corpus build.sh built.

For each bundler's build, jsroutes reads it two ways - the directory on
disk (-f), and the build served as a site and read from its page (-u), as
a user would - and each route of truth.json is found with its method, or
its path only, or not at all.

    python3 -I bench/clients/score.py [path to a jsroutes binary]
"""

import functools
import http.server
import json
import os
import re
import subprocess
import sys
import threading

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))


class Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass


def serve(directory):
    handler = functools.partial(Quiet, directory=directory)
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def routes(binary, args, origin):
    out = subprocess.run([binary, "-silent", "-jsonl", *args], capture_output=True, text=True).stdout
    got = set()
    for line in out.splitlines():
        r = json.loads(line)
        url = r["url"][len(origin):] if origin and r["url"].startswith(origin) else r["url"]
        got.add((r.get("method", ""), url.split("?")[0]))
    return got


def main():
    binary = sys.argv[1] if len(sys.argv) > 1 else None
    if binary is None:
        os.makedirs(os.path.join(HERE, "work"), exist_ok=True)
        binary = os.path.join(HERE, "work", "jsroutes")
        subprocess.run(["go", "build", "-o", binary, "./cmd/jsroutes"], cwd=ROOT, check=True)
    truth = json.load(open(os.path.join(HERE, "truth.json")))["routes"]
    total = {}
    for bundler in ("vite", "webpack"):
        dist = os.path.join(HERE, "dist", bundler)
        srv = serve(dist)
        origin = f"http://127.0.0.1:{srv.server_port}"
        ways = {"-f": routes(binary, ["-f", dist], ""), "-u": routes(binary, ["-u", origin + "/"], origin)}
        srv.shutdown()
        print(f"\n== {bundler}")
        for way, got in ways.items():
            paths = {p for _, p in got}
            full = part = 0
            missed = []
            for lib, want in truth.items():
                for w in want:
                    m, p = w.split(" ", 1)
                    if (m, p) in got:
                        full += 1
                    elif p in paths:
                        part += 1
                        missed.append(f"{lib}: {w} (path only)")
                    else:
                        missed.append(f"{lib}: {w}")
            n = sum(len(v) for v in truth.values())
            total[(bundler, way)] = (full, part, n)
            print(f"  {way}: {full}/{n} with method, {part} path only")
            for m in missed:
                print("     missed", m)
    print("\nTOTAL", {f"{b} {w}": f"{f}/{n} (+{p} path only)" for (b, w), (f, p, n) in total.items()})


if __name__ == "__main__":
    main()
