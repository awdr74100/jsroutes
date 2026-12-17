"""Score jsroutes against real web apps, each read from its live page.

For every app of apps.tsv that answers on 127.0.0.1 (start.sh), jsroutes
reads the app's page as a user would:

    <binary> -silent -jsonl -u <page>

through a recording proxy of this script's own, which keeps every script
jsroutes fetched and refuses every request but plain HTTP to 127.0.0.1 or
localhost. The truth is the app's own OpenAPI document (fetch-truth.sh,
truth/NAME.txt): its routes as METHOD PATH. A route found is a URL on the app's origin, its query dropped,
the API prefix the document's paths are relative to taken off, every
{name}, ${...} and :name one {x}, compared without case. A found path
matches a document path whose every segment equals it, a {x} of the
document standing for any one segment; where several match, the ones with
the fewest {x}. A partial route, {base}/rest, whose base the code reads
only at run time, matches a document path that is a base of up to three
whole segments, none a {x}, followed by the rest; a rest of one segment
only behind no base or the app's API prefix (apps.tsv), so that one word
does not match whatever ends with it; where several bases fit, the
shortest.

Per app this prints the document's routes found with their method, found by
path only, and the document's size; what jsroutes printed that the document
does not have, built apart from literal; and, as a baseline, how many of the
document's paths a plain reading of quoted literal paths in the same scripts
finds (bench/realworld's LITERAL rule). A front end does not call every
route its server has, so coverage of the document is a lower bound.

    python3 -I bench/apps/score.py [--binary PATH] [NAME ...] [-- jsroutes args]
    python3 -I bench/apps/score.py --extract [NAME ...]   # truth/raw -> truth/NAME.txt

With --snapshot, every response of the first reading is also kept in
snapshot/NAME/ - its body, and its status and headers in index.json - for
bench/gate to serve offline. It adds to what is there and changes no score.
"""

import argparse
import base64
import gzip
import hashlib
import http.cookiejar
import http.client
import http.server
import json
import os
import re
import subprocess
import sys
import threading
import urllib.parse
import urllib.request
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
TRUTH = os.path.join(HERE, "truth")
WORK = os.path.join(HERE, "work")
# HEAD and OPTIONS are left out: a front end calls neither by name, and a
# document that lists a CORS preflight for every route would double its size.
METHODS = ("get", "put", "post", "delete", "patch")


def apps():
    out = []
    with open(os.path.join(HERE, "apps.tsv"), encoding="utf-8") as f:
        for line in f:
            if line.startswith("#") or not line.strip():
                continue
            c = line.rstrip("\n").split("\t")
            out.append(
                {
                    "name": c[0],
                    "port": int(c[1]),
                    "image": c[2],
                    "frontend": c[3],
                    "bundler": c[4],
                    "backend": c[5],
                    "page": c[6],
                    "spec": c[7],
                    "base": "" if c[8] == "-" else c[8].rstrip("/"),
                    "prefix": "" if c[9] == "-" else c[9].rstrip("/"),
                }
            )
    return out


# ---- truth: the routes of an OpenAPI document


def yaml_paths(text):
    """The paths and methods of a YAML OpenAPI document, written in block
    style as generators write it; enough of YAML for that and no more."""
    routes = set()
    lines = text.splitlines()
    try:
        start = lines.index("paths:")
    except ValueError:
        return routes
    path_indent = method_indent = None
    path = None
    for line in lines[start + 1 :]:
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        indent = len(line) - len(line.lstrip(" "))
        if indent == 0:
            break
        if path_indent is None:
            path_indent = indent
        key = line.strip().split(":", 1)[0] if not line.strip().startswith(("'", '"')) else None
        if indent == path_indent:
            s = line.strip()
            if s[0] in "'\"":
                path = s[1 : s.index(s[0], 1)]
            else:
                path = s.rsplit(":", 1)[0]
            method_indent = None
        elif path is not None and indent > path_indent:
            if method_indent is None:
                method_indent = indent
            if indent == method_indent and key in METHODS:
                routes.add((key.upper(), path))
    return routes


def document_routes(path):
    with open(path, encoding="utf-8") as f:
        text = f.read()
    if path.endswith((".yaml", ".yml")):
        return yaml_paths(text)
    doc = json.loads(text)
    return {
        (m.upper(), p)
        for p, item in (doc.get("paths") or {}).items()
        if isinstance(item, dict)
        for m in item
        if m in METHODS
    }


def extract(names):
    raw = os.path.join(TRUTH, "raw")
    for app in apps():
        if names and app["name"] not in names:
            continue
        for ext in ("json", "yaml"):
            src = os.path.join(raw, f"{app['name']}.{ext}")
            if os.path.exists(src):
                routes = sorted(
                    {(m, app["base"] + p) for m, p in document_routes(src)},
                    key=lambda r: (r[1], r[0]),
                )
                with open(os.path.join(TRUTH, app["name"] + ".txt"), "w", encoding="utf-8") as out:
                    out.writelines(f"{m} {p}\n" for m, p in routes)
                print(f"{app['name']}: {len(routes)} routes, {len({p for _, p in routes})} paths")


# ---- normalising and matching


def template(p):
    p = re.sub(r"\$\{[^}]*\}", "{x}", p)
    p = re.sub(r"\{[^}]*\}", "{x}", p)
    p = re.sub(r"(?<=/):[A-Za-z_][A-Za-z0-9_]*", "{x}", p)
    p = re.sub(r"/{2,}", "/", p)
    return (p.rstrip("/") or "/").lower()


def found_path(url, origin):
    """A found URL's path as a template, or None on another host."""
    u = urllib.parse.urlsplit(url)
    if u.scheme or u.netloc:
        if f"{u.scheme}://{u.netloc}" != origin:
            return None
    path = urllib.parse.unquote(u.path)
    if not path.startswith("/"):
        path = "/" + path
    return template(path)


def matcher(doc, prefix, page_dir):
    """Match a path template against the document, and say whether it was
    at the URL the app serves it at. A route not at its URL is matched by
    its path all the same, and counted apart, where the code wrote it
    without the API prefix its client puts in front at run time (/series
    for /api/v3/series), or as a relative URL, which jsroutes resolves
    against the page's directory (/web/Items for Items read from /web/)."""
    prefix, page_dir = template(prefix or "/"), template(page_dir or "/")

    def match(t):
        hits = doc.match(t)
        if hits:
            return hits, True
        tries = [t]
        if page_dir != "/" and t.startswith(page_dir + "/"):
            tries.append(t[len(page_dir) :])
        for u in tries:
            for v in (u, prefix + u) if prefix != "/" else (u,):
                hits = doc.match(v)
                if hits:
                    return hits, False
        return set(), False

    return match


# A partial route's URL starts with this: what comes before the rest is
# unknown.
PARTIAL = "{base}"
# The most segments a partial route's base is taken to have.
MAX_BASE = 3


class Document:
    def __init__(self, routes):
        self.routes = {(m, template(p)) for m, p in routes}
        self.paths = {}
        for _, t in self.routes:
            segs = t.split("/")
            rx = "/".join(re.escape(s).replace(r"\{x\}", "[^/]+") for s in segs)
            self.paths[t] = (re.compile(rx), t.count("{x}"))

    def match(self, t):
        if t in self.paths:
            return {t}
        hits = [(n, p) for p, (rx, n) in self.paths.items() if rx.fullmatch(t)]
        if not hits:
            return set()
        least = min(n for n, _ in hits)
        return {p for n, p in hits if n == least}

    def partial(self, rest, prefix):
        """Match the rest of a partial route: a document path that is a base
        of whole literal segments followed by the rest, segment for segment
        equal: a literal of the rest matches only the same literal - never a
        {x} of the document, which with a base free to choose would let any
        word land on a placeholder - and a {x} of the rest only a {x}, as a
        route printed whole does. A rest of one segment is
        matched only behind no base or the API prefix. Where several match,
        the ones behind the shortest base, then with the fewest {x}."""
        rs = template(rest).strip("/").split("/")
        prefix = template(prefix or "/")
        found = []
        for p in self.paths:
            ps = p.strip("/").split("/")
            n = len(ps) - len(rs)
            if n < 0 or n > MAX_BASE or any("{x}" in s for s in ps[:n]):
                continue
            base = "/" + "/".join(ps[:n]) if n else ""
            if len(rs) < 2 and base not in ("", prefix if prefix != "/" else ""):
                continue
            if rs == ps[n:]:
                found.append((n, p.count("{x}"), p))
        if not found:
            return set()
        least = min((n, x) for n, x, _ in found)
        return {p for n, x, p in found if (n, x) == least}


def partial_rest(r):
    """The rest of a partial route, or None for any other."""
    if r.get("kind") == "partial" and r["url"].startswith(PARTIAL):
        return r["url"][len(PARTIAL) :]
    return None


# ---- the recording proxy

HOP = {
    "connection",
    "proxy-connection",
    "proxy-authorization",
    "keep-alive",
    "te",
    "trailer",
    "transfer-encoding",
    "upgrade",
    "accept-encoding",
}


class Recorder:
    def __init__(self, snapshot=None):
        self.lock = threading.Lock()
        self.fetched = []  # (url, status, content type, decoded body or None)
        self.refused = []
        self.snapshot = snapshot  # a directory to keep each response in, or None
        self.kept = {}  # url -> status, headers and body file, for index.json

    def keep(self, url, r, body):
        name = hashlib.sha256(url.encode()).hexdigest()[:24]
        with open(os.path.join(self.snapshot, name), "wb") as f:
            f.write(body)
        headers = {k: r.getheader(k) for k in ("Content-Type", "Content-Encoding", "Location") if r.getheader(k)}
        with self.lock:
            self.kept[url] = {"status": r.status, "headers": headers, "file": name}

    def write_index(self, page):
        path = os.path.join(self.snapshot, "index.json")
        index = {"page": page, "responses": {}}
        if os.path.exists(path):
            with open(path, encoding="utf-8") as f:
                index["responses"] = json.load(f)["responses"]
        index["responses"].update(self.kept)
        with open(path, "w", encoding="utf-8") as f:
            json.dump(index, f, indent=1, sort_keys=True)

    def proxy(self):
        rec = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.0"

            def log_message(self, *args):
                pass

            def do_CONNECT(self):
                with rec.lock:
                    rec.refused.append(self.path)
                self.send_error(403)

            def do_GET(self):
                u = urllib.parse.urlsplit(self.path)
                if u.scheme != "http" or u.hostname not in ("127.0.0.1", "localhost"):
                    with rec.lock:
                        rec.refused.append(self.path)
                    self.send_error(403, "the bench reaches 127.0.0.1 only")
                    return
                target = urllib.parse.urlunsplit(("", "", u.path or "/", u.query, ""))
                headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP}
                try:
                    conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=60)
                    conn.request(self.command, target, headers=headers)
                    r = conn.getresponse()
                    body = r.read()
                    conn.close()
                except (OSError, http.client.HTTPException) as e:
                    self.send_error(502, str(e))
                    return
                self.send_response(r.status, r.reason)
                for k, v in r.getheaders():
                    if k.lower() not in HOP | {"content-length", "date", "server"}:
                        self.send_header(k, v)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                if self.command != "HEAD":
                    self.wfile.write(body)
                    if rec.snapshot:
                        rec.keep(self.path, r, body)
                enc = (r.getheader("Content-Encoding") or "").lower()
                try:
                    text = {"": lambda b: b, "gzip": gzip.decompress, "deflate": zlib.decompress}[enc](body)
                    text = text.decode("utf-8", "replace")
                except (KeyError, OSError, zlib.error):
                    text = None
                with rec.lock:
                    rec.fetched.append((self.path, r.status, r.getheader("Content-Type") or "", text))

            do_HEAD = do_GET

        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        srv.daemon_threads = True
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        return srv

    def scripts(self):
        """The scripts fetched: whole scripts, and the inline ones of pages."""
        out = []
        for url, status, ctype, text in self.fetched:
            if text is None or status != 200:
                continue
            path = urllib.parse.urlsplit(url).path
            if "javascript" in ctype or path.endswith((".js", ".mjs")):
                out.append((url, text))
            elif "html" in ctype:
                for m in re.finditer(r"<script\b([^>]*)>(.*?)</script>", text, re.S | re.I):
                    if "src=" not in m.group(1) and m.group(2).strip():
                        out.append((url + "#inline", m.group(2)))
        return out


# bench/realworld's LITERAL rule: a quoted string that starts with a slash.
LITERAL = re.compile(r"""["'`](/[A-Za-z0-9_\-.~%/{}:$@!*+,;=?&#]{1,200})["'`]""")


def literal_paths(scripts):
    got = set()
    for _, src in scripts:
        for m in LITERAL.finditer(src):
            p = re.sub(r"\$\{[^}]*\}", "{x}", m.group(1))
            if re.search(r"[A-Za-z]{2}", p.replace("{x}", "")):
                got.add(p.split("?")[0].split("#")[0])
    return got


# ---- one app


def read(binary, page, extra, snapshot=None):
    rec = Recorder(snapshot)
    srv = rec.proxy()
    proxy = f"http://127.0.0.1:{srv.server_port}"
    try:
        out = subprocess.run(
            [binary, "-silent", "-jsonl", "-proxy", proxy, "-u", page, *extra],
            capture_output=True,
            text=True,
            timeout=900,
        )
    finally:
        srv.shutdown()
    if snapshot:
        rec.write_index(page)
    records = [json.loads(line) for line in out.stdout.splitlines() if line.strip()]
    return records, rec, out.returncode, out.stderr.strip()


# ---- signing in, for the apps whose page is a server-rendered sign-in form

PASS = "jsroutes-bench-pass"  # start.sh's


def form_login(origin, path, fields):
    """Sign in with a form, as a browser would, and return the cookies."""
    jar = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(jar))
    with opener.open(origin + path, timeout=30) as r:
        page = r.read().decode("utf-8", "replace")
    token = re.search(r'name="csrfmiddlewaretoken" value="([^"]+)"', page)
    if token:
        fields = {"csrfmiddlewaretoken": token.group(1), **fields}
    req = urllib.request.Request(
        origin + path, urllib.parse.urlencode(fields).encode(), headers={"Referer": origin + path}
    )
    with opener.open(req, timeout=30) as r:
        r.read()
    return "; ".join(f"{c.name}={c.value}" for c in jar)


SIGN_IN = {
    "paperless": lambda o: form_login(o, "/accounts/login/", {"login": "admin", "password": PASS}),
    "grocy": lambda o: form_login(
        o, "/login", {"username": "admin", "password_base64": base64.b64encode(b"admin").decode()}
    ),
}


def up(url):
    u = urllib.parse.urlsplit(url)
    try:
        c = http.client.HTTPConnection(u.hostname, u.port, timeout=5)
        c.request("GET", u.path or "/")
        status = c.getresponse().status
        c.close()
        return status < 500
    except OSError:
        return False


def score(app, binary, extra, doc, scope_all=True, snapshot=False):
    origin = f"http://127.0.0.1:{app['port']}"
    page = origin + app["page"]
    keep = None
    if snapshot:
        keep = os.path.join(HERE, "snapshot", app["name"])
        os.makedirs(keep, exist_ok=True)
    records, rec, code, err = read(binary, page, extra, keep)
    match = matcher(doc, app["prefix"], app["page"].rsplit("/", 1)[0])
    other_host = set()
    with_method, by_path, full, methodless = set(), set(), set(), set()
    noise = {"built": set(), "literal": set(), "partial": set()}
    partial_paths = set()
    for r in records:
        m = (r.get("method") or "").upper()
        rest = partial_rest(r)
        if rest is not None:
            hits, under = doc.partial(rest, app["prefix"]), False
            if not hits:
                noise["partial"].add(PARTIAL + template(rest))
            partial_paths |= hits
        else:
            t = found_path(r["url"], origin)
            if t is None:
                other_host.add(r["url"])
                continue
            hits, under = match(t)
            if not hits:
                noise[r["kind"]].add(t)
        for p in hits:
            by_path.add(p)
            if under:
                full.add(p)
            if not m:
                methodless.add(p)
            elif (m, p) in doc.routes:
                with_method.add((m, p))
    # Path only: a document route not found with its method whose path was
    # printed with no method; a path printed with another method is a miss.
    path_only = {(m, p) for m, p in doc.routes if p in methodless} - with_method

    scripts = rec.scripts()
    literal, literal_full = set(), set()
    for p in literal_paths(scripts):
        hits, under = match(template(p))
        literal |= hits
        if under:
            literal_full |= hits

    # -scope all: does the page load scripts from another host?
    signed_in = None
    if app["name"] in SIGN_IN:
        try:
            cookie = SIGN_IN[app["name"]](origin)
        except OSError as e:
            print(f"   {app['name']}: could not sign in: {e}", file=sys.stderr)
            cookie = ""
        recs, rec_in, _, _ = read(binary, page, ["-H", f"Cookie: {cookie}", *extra])
        hit, meth = set(), set()
        for r in recs:
            rest = partial_rest(r)
            if rest is not None:
                hits = doc.partial(rest, app["prefix"])
            else:
                t = found_path(r["url"], origin)
                if t is None:
                    continue
                hits, _ = match(t)
            hit |= hits
            m = (r.get("method") or "").upper()
            meth |= {(m, p) for p in hits if (m, p) in doc.routes}
        lit = set()
        for p in literal_paths(rec_in.scripts()):
            lit |= match(template(p))[0]
        signed_in = {
            "with_method": len(meth),
            "found_paths": len(hit),
            "literal": len(lit),
            "scripts": len(rec_in.scripts()),
            "cookie": bool(cookie),
        }

    if scope_all:
        records_all, rec_all, _, _ = read(binary, page, ["-scope", "all", *extra])
        scope_all = {
            "extra": len({r["url"] for r in records_all} - {r["url"] for r in records}),
            "refused": sorted(set(rec_all.refused)),
        }
    else:
        scope_all = {"extra": 0, "refused": []}

    detail = os.path.join(WORK, app["name"])
    os.makedirs(detail, exist_ok=True)
    with open(os.path.join(detail, "found.jsonl"), "w", encoding="utf-8") as f:
        f.writelines(json.dumps(r) + "\n" for r in records)
    with open(os.path.join(detail, "fetched.txt"), "w", encoding="utf-8") as f:
        f.writelines(f"{s} {len(t or '')} {u}\n" for u, s, _, t in rec.fetched)
    hit_paths = by_path
    with open(os.path.join(detail, "missed.txt"), "w", encoding="utf-8") as f:
        f.writelines(f"{m} {p}\n" for m, p in sorted(doc.routes, key=lambda r: r[1]) if p not in hit_paths)
    with open(os.path.join(detail, "noise.txt"), "w", encoding="utf-8") as f:
        for kind in ("built", "literal", "partial"):
            f.writelines(f"{kind} {t}\n" for t in sorted(noise[kind]))

    return {
        "routes": len(doc.routes),
        "paths": len(doc.paths),
        "with_method": len(with_method),
        "path_only": len(path_only),
        "found_paths": len(by_path),
        "full_paths": len(full),
        "partial_paths": len(partial_paths),
        "literal": len(literal),
        "literal_full": len(literal_full),
        "noise_built": len(noise["built"]),
        "noise_literal": len(noise["literal"]),
        "noise_partial": len(noise["partial"]),
        "noise": noise,
        "printed": len(records),
        "other_host": len(other_host),
        "scripts": len(scripts),
        "script_kb": sum(len(s) for _, s in scripts) // 1024,
        "requests": len(rec.fetched),
        "code": code,
        "err": err,
        "scope_all": scope_all,
        "signed_in": signed_in,
    }


KEYS = (
    "with_method",
    "path_only",
    "routes",
    "found_paths",
    "full_paths",
    "literal",
    "literal_full",
    "paths",
    "noise_built",
    "noise_literal",
    "noise_partial",
)


def describe(app, s):
    page = f"http://127.0.0.1:{app['port']}{app['page']}"
    print(f"\n== {app['name']}  [{app['frontend']}, {app['bundler']}; {app['backend']}]  {page}")
    print(
        f"   read {s['scripts']} scripts, {s['script_kb']} KiB, in {s['requests']} requests;"
        f" printed {s['printed']} routes ({s['other_host']} on other hosts); exit {s['code']}"
    )
    print(
        f"   document: {s['routes']} routes on {s['paths']} paths | jsroutes:"
        f" {s['with_method']} with method, +{s['path_only']} path only;"
        f" {s['found_paths']}/{s['paths']} paths ({s['full_paths']} at the full URL)"
        f" | literal baseline: {s['literal']}/{s['paths']} paths ({s['literal_full']} at the full URL)"
    )
    print(
        f"   not in the document: {s['noise_built']} built, {s['noise_literal']} literal,"
        f" {s.get('noise_partial', 0)} partial ({s.get('partial_paths', 0)} paths found as partial)"
    )
    for kind in ("built", "literal", "partial"):
        if s["noise"].get(kind):
            print(f"     {kind}:", ", ".join(sorted(s["noise"][kind])[:8]))
    si = s.get("signed_in")
    if si:
        print(
            f"   signed in: read {si['scripts']} scripts; {si['with_method']} routes with method;"
            f" {si['found_paths']}/{s['paths']} paths | literal baseline: {si['literal']}/{s['paths']} paths"
        )
    sa = s["scope_all"]
    if sa["extra"] or sa["refused"]:
        print(f"   -scope all: {sa['extra']} more routes; off-host requests refused: {sa['refused'][:5]}")
    if s["err"]:
        print("   stderr:", s["err"][:300])


def table(rows):
    total = dict.fromkeys(KEYS, 0)
    print(
        "\n| app | front end | backend | document routes | with method | + path only"
        " | paths found (at full URL) | literal baseline (at full URL) | not in doc (built / literal / partial) |"
    )
    print("|---|---|---|---|---|---|---|---|---|")
    for app, s in rows:
        print(
            f"| {app['name']} | {app['frontend']} ({app['bundler']}) | {app['backend']} | {s['routes']} |"
            f" {s['with_method']} | {s['path_only']} | {s['found_paths']}/{s['paths']} ({s['full_paths']}) |"
            f" {s['literal']}/{s['paths']} ({s['literal_full']}) | {s['noise_built']} / {s['noise_literal']}"
            f" / {s.get('noise_partial', 0)} |"
        )
        for k in KEYS:
            total[k] += s.get(k, 0)
    print(
        f"\nTOTAL {len(rows)} apps: {total['with_method']}/{total['routes']} routes with method,"
        f" +{total['path_only']} path only; {total['found_paths']}/{total['paths']} paths"
        f" ({total['full_paths']} at the full URL); literal baseline {total['literal']}/{total['paths']} paths"
        f" ({total['literal_full']} at the full URL);"
        f" not in the documents {total['noise_built']} built, {total['noise_literal']} literal,"
        f" {total['noise_partial']} partial"
    )
    signed = [(app, s) for app, s in rows if s.get("signed_in")]
    if signed:
        print("\nSigned in (the page read with the session cookie of start.sh's account; not in TOTAL):")
        print("\n| app | scripts | with method | paths found | literal baseline |")
        print("|---|---|---|---|---|")
        for app, s in signed:
            si = s["signed_in"]
            print(
                f"| {app['name']} | {si['scripts']} | {si['with_method']}/{s['routes']} |"
                f" {si['found_paths']}/{s['paths']} | {si['literal']}/{s['paths']} |"
            )


def main():
    argv = sys.argv[1:]
    extra = []
    if "--" in argv:
        i = argv.index("--")
        argv, extra = argv[:i], argv[i + 1 :]
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--binary", help="the jsroutes binary; built from this repository if not given")
    ap.add_argument("--extract", action="store_true", help="write truth/NAME.txt from truth/raw")
    ap.add_argument(
        "--table",
        action="store_true",
        help="print the table of every app's last score (work/NAME/score.json), running nothing",
    )
    ap.add_argument("--no-scope-all", action="store_true", help="skip the second reading with -scope all")
    ap.add_argument("--snapshot", action="store_true", help="keep what the first reading fetched in snapshot/NAME/")
    ap.add_argument("names", nargs="*")
    args = ap.parse_args(argv)
    chosen = [a for a in apps() if not args.names or a["name"] in args.names]
    if args.extract:
        extract(args.names)
        return
    if args.table:
        rows = []
        for app in chosen:
            path = os.path.join(WORK, app["name"], "score.json")
            if os.path.exists(path):
                with open(path, encoding="utf-8") as f:
                    rows.append((app, json.load(f)))
        table(rows)
        return
    binary = args.binary
    if binary is None:
        binary = os.path.join(WORK, "jsroutes")
        os.makedirs(WORK, exist_ok=True)
        subprocess.run(["go", "build", "-o", binary, "./cmd/jsroutes"], cwd=ROOT, check=True)

    rows = []
    for app in chosen:
        name = app["name"]
        page = f"http://127.0.0.1:{app['port']}{app['page']}"
        truth = os.path.join(TRUTH, name + ".txt")
        if not os.path.exists(truth):
            print(f"\n== {name}: no truth (run bench/apps/fetch-truth.sh {name})")
            continue
        if not up(page):
            print(f"\n== {name}: not running (run bench/apps/start.sh {name})")
            continue
        with open(truth, encoding="utf-8") as f:
            doc = Document(tuple(line.split(" ", 1)) for line in f.read().splitlines() if line)
        s = score(app, binary, extra, doc, not args.no_scope_all, args.snapshot)
        s["noise"] = {k: sorted(v) for k, v in s["noise"].items()}
        with open(os.path.join(WORK, name, "score.json"), "w", encoding="utf-8") as f:
            json.dump(s, f, indent=1)
        rows.append((app, s))
        describe(app, s)
    table(rows)


if __name__ == "__main__":
    main()
