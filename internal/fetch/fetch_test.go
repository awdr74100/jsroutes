package fetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// server serves files and records each request's path and the headers
// the tests check.
type server struct {
	*httptest.Server
	mu    sync.Mutex
	asked []request
}

type request struct {
	path, token, referer, agent string
}

// serve answers each path from files. A "redirect:URL" value redirects;
// a missing path is 404, or the page at / when spa is set.
func serve(t *testing.T, files map[string]string, spa bool) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.asked = append(s.asked, request{r.URL.Path, r.Header.Get("X-Token"), r.Referer(), r.UserAgent()})
		s.mu.Unlock()
		body, ok := files[r.URL.Path]
		if to, isRedirect := strings.CutPrefix(body, "redirect:"); ok && isRedirect {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		if !ok && spa {
			body, ok = files["/"], true
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(body, "<") {
			w.Header().Set("Content-Type", "text/html")
		} else {
			w.Header().Set("Content-Type", "text/javascript")
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) requests() []request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func (s *server) paths() []string {
	var out []string
	for _, r := range s.requests() {
		out = append(out, r.path)
	}
	return out
}

// other returns s's URL on another site: localhost for 127.0.0.1.
func (s *server) other() string { return strings.Replace(s.URL, "127.0.0.1", "localhost", 1) }

func options() Options {
	return Options{
		Scope: Site, MaxRequests: 100, MaxBytes: 1 << 20, MaxScript: 1 << 16, Timeout: 5 * time.Second,
		Headers: http.Header{"X-Token": {"secret"}}, UserAgent: "jsroutes-test",
	}
}

func fetchPage(t *testing.T, o Options, at string) *Page {
	t.Helper()
	f := New(o)
	defer f.Close()
	p, err := f.Page(t.Context(), at)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func names(p *Page, prefix string) []string {
	var out []string
	for _, s := range p.Scripts {
		out = append(out, strings.TrimPrefix(s.URL, prefix))
	}
	return out
}

// Page collects scripts as a browser parser finds them: src (quoted or
// not, against <base>), preloads, inline code but not data, and what they
// load. A missing script is a warning; custom headers go on every request.
func TestPage(t *testing.T) {
	s := serve(t, map[string]string{
		"/": `<html><head><base href="/app/"><script>import("/app/lazy.js")</script>` +
			`<script type="application/json">{"x":"/app/not.js"}</script>` +
			`<script src=main.js></script><link rel=modulepreload href="pre.mjs">` +
			`<img data-src="/img.js"><script type="text/template" src="/tpl.js"></script>` +
			`<script src="missing.js"></script></head></html>`,
		"/app/main.js":    `import("./chunk-1.js")`,
		"/app/pre.mjs":    `export const x=1`,
		"/app/lazy.js":    `x()`,
		"/app/chunk-1.js": `x()`,
	}, false)
	p := fetchPage(t, options(), s.URL+"/")
	// the page's scripts in page order, then loaded ones by URL, so order
	// does not depend on response timing
	want := []string{"/#inline-0", "/app/main.js", "/app/pre.mjs", "/app/chunk-1.js", "/app/lazy.js"}
	if got := names(p, s.URL); !slices.Equal(got, want) {
		t.Errorf("scripts %q, want %q", got, want)
	}
	if p.Base.String() != s.URL+"/app/" {
		t.Errorf("base %s", p.Base)
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0].Error(), "missing.js: 404") {
		t.Errorf("warnings %v", p.Warnings)
	}
	for _, r := range s.requests() {
		if r.token != "secret" || r.agent != "jsroutes-test" {
			t.Errorf("%+v asked without the headers given", r)
		}
	}
}

// Bundler chunks are found via the runtime's id map, ids requested by
// other scripts, and names relative to the bundle's base, which is
// guessed once and then tried first. An SPA fallback page is not taken
// for a script.
func TestPage_Chunks(t *testing.T) {
	s := serve(t, map[string]string{
		"/":                                      `<html><script src="/_next/static/runtime.js"></script><script src="/_next/static/b1/_buildManifest.js"></script></html>`,
		"/_next/static/runtime.js":               `r.u=e=>"static/chunks/"+e+"."+{214:"8f3a",587:"c2d9"}[e]+".js";r.e(901)`,
		"/_next/static/b1/_buildManifest.js":     `self.__BUILD_MANIFEST={"/admin":["static/chunks/pages/admin-1a.js"]}`,
		"/_next/static/chunks/214.8f3a.js":       `x()`,
		"/_next/static/chunks/587.c2d9.js":       `x()`,
		"/_next/static/chunks/pages/admin-1a.js": `x()`,
	}, true)
	p := fetchPage(t, options(), s.URL+"/")
	got := names(p, s.URL)
	for _, w := range []string{"/_next/static/chunks/214.8f3a.js", "/_next/static/chunks/587.c2d9.js", "/_next/static/chunks/pages/admin-1a.js"} {
		if !slices.Contains(got, w) {
			t.Errorf("%s not gathered: %q", w, got)
		}
	}
	if slices.Contains(got, "/_next/static/chunks/901.undefined.js") || len(got) != 5 {
		t.Errorf("scripts %q", got)
	}
	// The page and its 2 scripts; the first relative name is tried up its
	// script's directories until /_next/ serves it (two tries from the
	// runtime, three from the manifest, depending on which answers first);
	// later names try /_next/ first, one request each. Without that: ten.
	if n := len(s.requests()); n > 8 {
		t.Errorf("%d requests: %q", n, s.paths())
	}
	if len(p.Warnings) != 0 {
		t.Errorf("guesses that missed were said: %v", p.Warnings)
	}
}

// The scope decides which scripts are fetched, redirects included;
// custom headers go only to the page's site, and no Referer is sent.
func TestPage_Scope(t *testing.T) {
	cdn := serve(t, map[string]string{"/cdn.js": `x()`, "/hop.js": "redirect:/cdn.js"}, false)
	port := serve(t, map[string]string{"/port.js": `x()`}, false)
	s := serve(t, map[string]string{
		"/": `<script src="` + cdn.other() + `/cdn.js"></script>` +
			`<script src="` + port.URL + `/port.js"></script><script src="/local.js"></script>` +
			`<script src="/away.js"></script>`,
		"/local.js": `x()`,
		"/away.js":  "redirect:" + cdn.other() + "/hop.js",
	}, false)
	for _, c := range []struct {
		scope Scope
		want  []string
	}{
		{Origin, []string{"/local.js"}},
		{Site, []string{port.URL + "/port.js", "/local.js"}},
		// /away.js redirects to /cdn.js, which is read once
		{All, []string{cdn.other() + "/cdn.js", port.URL + "/port.js", "/local.js"}},
	} {
		o := options()
		o.Scope = c.scope
		got := names(fetchPage(t, o, s.URL+"/?token=q"), s.URL)
		if !slices.Equal(got, c.want) {
			t.Errorf("scope %d: %q, want %q", c.scope, got, c.want)
		}
	}
	for _, r := range cdn.requests() {
		if r.token != "" || r.referer != "" {
			t.Errorf("another site was sent %+v", r)
		}
	}
	if len(cdn.requests()) == 0 {
		t.Error("the other site was never asked: the test shows nothing")
	}
}

// A page redirected to another site is refused under origin and site
// scope; under all, scripts there get no custom headers.
func TestPage_RedirectedAway(t *testing.T) {
	away := serve(t, map[string]string{"/": `<script src="/evil.js"></script>`, "/evil.js": `x()`}, false)
	s := serve(t, map[string]string{"/": "redirect:" + away.other() + "/"}, false)
	f := New(options())
	defer f.Close()
	if _, err := f.Page(t.Context(), s.URL+"/"); err == nil {
		t.Error("a page redirected off its site was read")
	}
	o := options()
	o.Scope = All
	p := fetchPage(t, o, s.URL+"/")
	if len(p.Scripts) != 1 {
		t.Errorf("scripts %v", names(p, ""))
	}
	for _, r := range away.requests() {
		if r.token != "" {
			t.Errorf("the other site was sent the token: %+v", r)
		}
	}
}

// A public page cannot reach a private address in any form or via any
// resolution, nor reuse a private page's connection; a private page can.
func TestDialer_Private(t *testing.T) {
	s := serve(t, map[string]string{"/a.js": `x()`}, false)
	port := strings.TrimPrefix(s.URL, "http://127.0.0.1")
	f := New(options())
	defer f.Close()
	get := func(c *http.Client, at string) error {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, at, nil)
		res, err := c.Do(req)
		if err == nil {
			_ = res.Body.Close()
		}
		return err
	}
	if err := get(f.private, s.URL+"/a.js"); err != nil {
		t.Fatalf("a private page's request: %v", err)
	}
	for _, h := range []string{"127.0.0.1", "localhost", "0.0.0.0", "[::ffff:127.0.0.1]", "[::1]", "127.1"} {
		// 127.1 resolves to loopback on some systems and to nothing on
		// others: either way it is not reached
		err := get(f.public, "http://"+h+port+"/a.js")
		var dns *net.DNSError
		unresolved := h == "127.1" && errors.As(err, &dns) && dns.IsNotFound
		if !Private(err) && !unresolved {
			t.Errorf("%s from a public page: %v", h, err)
		}
	}
}

// Requests, failed ones included, never exceed the limit; the queue
// holds at most twice the limit; the remainder is reported.
func TestPage_Bounds(t *testing.T) {
	var b strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&b, `import("/c%d.js");`, i)
	}
	s := serve(t, map[string]string{"/": `<script src="/main.js"></script>`, "/main.js": b.String()}, false)
	o := options()
	o.MaxRequests = 20
	p := fetchPage(t, o, s.URL+"/")
	if n := len(s.requests()); n > 20 {
		t.Errorf("%d requests", n)
	}
	said := fmt.Sprint(p.Warnings)
	if !strings.Contains(said, "-max-requests") || !strings.Contains(said, "not followed") {
		t.Errorf("warnings %s", said)
	}
	// one name with four candidates and budget for one more request: the
	// limit holds within a job as well as across jobs
	deep := serve(t, map[string]string{"/": `<script src="/a/b/c/main.js"></script>`, "/a/b/c/main.js": `import("x/chunk.js")`}, false)
	o.MaxRequests = 3
	fetchPage(t, o, deep.URL+"/")
	if n := len(deep.requests()); n > 3 {
		t.Errorf("%d requests for a limit of 3: %q", n, deep.paths())
	}
	o.MaxRequests, o.MaxScript = 100, 40
	s2 := serve(t, map[string]string{"/": `<script src="/a.js"></script>`, "/a.js": strings.Repeat("a", 100)}, false)
	p = fetchPage(t, o, s2.URL+"/")
	if len(p.Scripts) != 1 || len(p.Scripts[0].Source) != 40 || len(p.Warnings) != 1 {
		t.Errorf("a script past the limit: %v %v", p.Scripts, p.Warnings)
	}
}

// Non-HTTP URLs, missing pages and a done context are errors; a bare
// host is fetched over HTTPS.
func TestPage_Refusals(t *testing.T) {
	f := New(options())
	defer f.Close()
	for _, p := range []string{"file:///etc/passwd", "javascript:alert(1)", "http://", "ftp://x/y"} {
		if _, err := f.Page(t.Context(), p); err == nil {
			t.Errorf("%q taken", p)
		}
	}
	s := serve(t, nil, false)
	if _, err := f.Page(t.Context(), s.URL+"/"); err == nil {
		t.Error("a page not found taken")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Page(ctx, s.URL+"/"); err == nil {
		t.Error("a page fetched after its context ended")
	}
	if u, err := pageURL("app.example.com/x"); err != nil || u.String() != "https://app.example.com/x" {
		t.Errorf("a host alone: %v %v", u, err)
	}
}

// Requests to one host, redirects included, follow the rate; scripts
// cached from an earlier page are not requested again.
func TestPage_RateAndCache(t *testing.T) {
	s := serve(t, map[string]string{"/": `<script src="/a.js"></script><script src="/hop.js"></script>`, "/a.js": "", "/hop.js": "redirect:/b.js", "/b.js": ""}, false)
	o := options()
	o.Rate = 20
	f := New(o)
	defer f.Close()
	start := time.Now()
	if _, err := f.Page(t.Context(), s.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.requests()); n != 4 || time.Since(start) < 3*time.Second/20 {
		t.Errorf("%d requests in %v", n, time.Since(start))
	}
	if _, err := f.Page(t.Context(), s.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if n := len(s.requests()); n != 5 {
		t.Errorf("the second page asked %q", s.paths()[4:])
	}
}

// A name resolves as a browser would; a name relative to an unknown base
// yields one candidate per ancestor directory of the script.
func TestCandidates(t *testing.T) {
	from, _ := url.Parse("https://a.test/_next/static/b1/m.js")
	for _, c := range []struct {
		name string
		want []string
	}{
		{"/x/y.js", []string{"https://a.test/x/y.js"}},
		{"./y.js", []string{"https://a.test/_next/static/b1/y.js"}},
		{"../y.js", []string{"https://a.test/_next/static/y.js"}},
		{"https://cdn.test/y.js", []string{"https://cdn.test/y.js"}},
		{"static/chunks/y.js", []string{
			"https://a.test/_next/static/b1/static/chunks/y.js", "https://a.test/_next/static/static/chunks/y.js",
			"https://a.test/_next/static/chunks/y.js", "https://a.test/static/chunks/y.js",
		}},
	} {
		var got []string
		for _, u := range candidates(from, c.name) {
			got = append(got, u.String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// HTML is detected by content type or by a leading tag.
func TestIsHTML(t *testing.T) {
	for _, c := range []struct {
		ct, body string
		want     bool
	}{
		{"text/html; charset=utf-8", "x()", true},
		{"", "\uFEFF  <!doctype html>", true},
		{"application/javascript", "<!-- old -->\nx()", false},
		{"", "x()", false},
	} {
		if got := isHTML(c.ct, []byte(c.body)); got != c.want {
			t.Errorf("%q %q: %v", c.ct, c.body, got)
		}
	}
}

// Sites are compared by registrable domain, so subdomains of a public
// suffix are separate sites; custom headers stay on the named site and
// never downgrade from HTTPS to HTTP.
func TestSite(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"app.example.com", "static.example.com", true},
		{"a.example.co.uk", "b.example.co.uk", true},
		{"example.co.uk", "other.co.uk", false},
		{"me.github.io", "you.github.io", false},
		{"127.0.0.1", "localhost", false},
		{"App.Example.COM.", "static.example.com", true},
	} {
		if got := site(c.a) == site(c.b); got != c.same {
			t.Errorf("%s, %s: %v", c.a, c.b, got)
		}
	}
	given, _ := url.Parse("https://app.example.com/")
	p := &page{given: given, final: given}
	for u, want := range map[string]bool{
		"https://static.example.com/x.js": true,
		"http://static.example.com/x.js":  false,
		"https://example.org/x.js":        false,
	} {
		v, _ := url.Parse(u)
		if p.trusted(v) != want {
			t.Errorf("trusted %s: %v", u, !want)
		}
	}
}

// ParseScope accepts only the documented scope names.
func TestParseScope(t *testing.T) {
	for in, want := range map[string]Scope{"origin": Origin, "site": Site, "all": All} {
		if got, err := ParseScope(in); err != nil || got != want {
			t.Errorf("%q: %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "Site", "any"} {
		if _, err := ParseScope(in); err == nil {
			t.Errorf("%q taken", in)
		}
	}
}

// TestPage_Forms checks that the page's own forms are read as a browser
// submits them: each action against the base, no action to the page
// itself, and what submits nowhere left out.
func TestPage_Forms(t *testing.T) {
	s := serve(t, map[string]string{"/p/": `<base href="/app/">` +
		`<form method="post" action="/api/login"></form><form action="search"></form>` +
		`<form action="javascript:void(0)"></form><form method="dialog"></form>` +
		"<form method=\"POST\" action=\"https://u:pw@other.example/hook?x=`${1}`\"></form><form></form>"}, false)
	p := fetchPage(t, options(), s.URL+"/p/")
	var forms string
	for _, sc := range p.Scripts {
		if strings.HasSuffix(sc.URL, "#forms") {
			forms = sc.Source
		}
	}
	for _, want := range []string{
		`<form method="post" action="` + s.URL + `/api/login">`, `<form method="get" action="` + s.URL + `/app/search">`,
		`<form method="post" action="https://other.example/hook?x=%60%24{1}%60">`, `<form method="get" action="` + s.URL + `/p/">`,
	} {
		if !strings.Contains(forms, want) {
			t.Errorf("no %s in %s", want, forms)
		}
	}
	if strings.Count(forms, "<form") != 4 || strings.Contains(forms, "pw") {
		t.Errorf("forms: %s", forms)
	}
}
