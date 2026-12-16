package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Redirects count against the page's request limit.
func TestPage_RedirectsCount(t *testing.T) {
	files := map[string]string{"/": `<script src="/a.js"></script><script src="/b.js"></script>`}
	for _, p := range []string{"a", "b"} {
		for k := range 4 {
			files[fmt.Sprintf("/%s%s.js", p, strings.Repeat("1", k))] = fmt.Sprintf("redirect:/%s%s.js", p, strings.Repeat("1", k+1))
		}
		files["/"+p+"1111.js"] = "x()"
	}
	s := serve(t, files, false)
	o := options()
	o.MaxRequests = 3
	fetchPage(t, o, s.URL+"/")
	if n := len(s.requests()); n > 3 {
		t.Errorf("%d requests for a limit of 3: %q", n, s.paths())
	}
}

// A cached script is limited by the page's remaining bytes; one truncated
// for an earlier page stays truncated with a warning; a redirected script
// resolves imports against its final URL.
func TestPage_Cache(t *testing.T) {
	pad := strings.Repeat(" ", 1000)
	s := serve(t, map[string]string{
		"/a": `<script src="/big.js"></script>`, "/b": `<script src="/big.js"></script>` + pad,
		"/big.js": strings.Repeat("a", 1000),
		"/c":      `<script src="/hop.js"></script>`, "/hop.js": "redirect:/dir/b.js", "/dir/b.js": `import("./c.js")`, "/dir/c.js": `x()`,
	}, false)
	o := options()
	o.MaxScript, o.MaxBytes = 1000, 1500
	f := New(o)
	defer f.Close()
	pa, _ := f.Page(t.Context(), s.URL+"/a")
	pb, _ := f.Page(t.Context(), s.URL+"/b")
	page := min(1000, len(`<script src="/big.js"></script>`)+len(pad)) // the page is truncated at 1000
	if n := len(pb.Scripts[0].Source) + page; n > 1500 || len(pa.Scripts[0].Source) != 1000 {
		t.Errorf("a page read %d bytes for a limit of 1500", n)
	}
	g := New(o)
	defer g.Close()
	_, _ = g.Page(t.Context(), s.URL+"/b")
	pa, _ = g.Page(t.Context(), s.URL+"/a")
	if len(pa.Scripts[0].Source) < 1000 && len(pa.Warnings) == 0 {
		t.Errorf("a script cut for another page was read as whole: %d bytes", len(pa.Scripts[0].Source))
	}
	h := New(options())
	defer h.Close()
	first, _ := h.Page(t.Context(), s.URL+"/c")
	second, _ := h.Page(t.Context(), s.URL+"/c")
	if a, b := names(first, s.URL), names(second, s.URL); !slices.Equal(a, b) || !slices.Contains(a, "/dir/c.js") {
		t.Errorf("first %q, second %q", a, b)
	}
}

// A public page's request to a private-looking host is refused before it
// reaches the proxy; a user's proxy on a private address is still used.
func TestPage_Proxy(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.String())
		mu.Unlock()
		if r.URL.Host == "public.example" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, `<script src="http://127.0.0.1:9/secret.js"></script><script src="http://169.254.169.254/latest/x.js"></script><script src="http://cdn.other.example/a.js"></script>`)
			return
		}
		_, _ = fmt.Fprint(w, "x()")
	}))
	defer proxy.Close()
	o := options()
	o.Scope = All
	o.Proxy, _ = url.Parse(proxy.URL)
	p := fetchPage(t, o, "http://public.example/")
	mu.Lock()
	defer mu.Unlock()
	for _, a := range asked {
		if strings.Contains(a, "127.0.0.1:9") || strings.Contains(a, "169.254") {
			t.Errorf("the proxy was asked for %s", a)
		}
	}
	if len(p.Scripts) != 1 {
		t.Errorf("through the proxy: %q", names(p, ""))
	}
}

// The rate applies per host regardless of how the name is spelled.
func TestPage_RateByHost(t *testing.T) {
	s := serve(t, map[string]string{"/x.js": `x()`}, false)
	port := strings.TrimPrefix(s.URL, "http://127.0.0.1")
	var b strings.Builder
	for _, h := range []string{"localhost", "LOCALHOST", "Localhost", "localhost."} {
		fmt.Fprintf(&b, `<script src="http://%s%s/x.js?%s"></script>`, h, port, h)
	}
	page := serve(t, map[string]string{"/": b.String()}, false)
	o := options()
	o.Rate = 10
	start := time.Now()
	fetchPage(t, o, strings.Replace(page.URL, "127.0.0.1", "localhost", 1)+"/")
	if d := time.Since(start); d < 250*time.Millisecond {
		t.Errorf("4 requests to one host at 10 a second in %v", d)
	}
}

// Candidates skipped for lack of budget are tried once budget frees up.
func TestPage_TriedWithinBudget(t *testing.T) {
	s := serve(t, map[string]string{
		"/": `<script src="/a/b/c/main.js"></script>`, "/a/b/c/main.js": `import("x/g1.js");import("x/g2.js");import("y/g3.js")`,
		"/a/x/g1.js": `x()`, "/a/x/g2.js": `x()`, "/a/b/y/g3.js": `x()`,
	}, false)
	o := options()
	o.MaxRequests = 10
	if got := names(fetchPage(t, o, s.URL+"/"), s.URL); !slices.Contains(got, "/a/b/y/g3.js") {
		t.Errorf("scripts %q (requests %q)", got, s.paths())
	}
}

// Flooding scripts with runtimes and chunk ids costs time linear in the
// input, not cubic.
func TestPage_ChunkFlood(t *testing.T) {
	const n = 40
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = fmt.Fprint(w, `<script src="/s0.js"></script>`)
			return
		}
		var i int
		if _, err := fmt.Sscanf(r.URL.Path, "/s%d.js", &i); err != nil {
			http.NotFound(w, r)
			return
		}
		var b strings.Builder
		b.WriteString(`r.u=e=>"https://other.test/c/"+e+".js";`)
		for k := range 10000 {
			fmt.Fprintf(&b, "r.e(%d);", i*10000+k)
		}
		if i+1 < n {
			fmt.Fprintf(&b, `import("/s%d.js");`, i+1)
		}
		_, _ = fmt.Fprint(w, b.String())
	}))
	defer srv.Close()
	o := options()
	o.MaxRequests, o.MaxScript, o.MaxBytes = n+1, 1<<20, 1<<30
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	start := time.Now()
	fetchPage(t, o, srv.URL+"/")
	runtime.ReadMemStats(&m1)
	limit := 5 * time.Second
	if raceOn {
		limit = time.Minute
	}
	if d, mb := time.Since(start), (m1.TotalAlloc-m0.TotalAlloc)>>20; d > limit || mb > 2000 {
		t.Errorf("%d scripts: %v, %d MB", n, d, mb)
	}
}

// Output is identical across runs regardless of response timing, even
// when the budget cuts collection short.
func TestPage_SameEveryRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var i int
		switch {
		case r.URL.Path == "/":
			var b strings.Builder
			for k := range 10 {
				fmt.Fprintf(&b, `<script src="/s%d.js"></script>`, k)
			}
			_, _ = fmt.Fprint(w, b.String())
		case func() bool { _, err := fmt.Sscanf(r.URL.Path, "/s%d.js", &i); return err == nil }():
			time.Sleep(time.Duration(time.Now().UnixNano()%7) * time.Millisecond)
			_, _ = fmt.Fprintf(w, `import("/t%d_a.js");import("/t%d_b.js");`, i, i)
		default:
			_, _ = fmt.Fprint(w, "x()")
		}
	}))
	defer srv.Close()
	o := options()
	o.MaxRequests = 20
	seen := map[string]bool{}
	for range 10 {
		seen[strings.Join(names(fetchPage(t, o, srv.URL+"/"), srv.URL), ",")] = true
	}
	if len(seen) != 1 {
		t.Errorf("%d different outputs over 10 runs", len(seen))
	}
}

// Unusual names resolve as in a browser: an encoded slash stays encoded,
// and an explicit default port is the same origin.
func TestCandidates_Odd(t *testing.T) {
	from, _ := url.Parse("https://a.test/a%2Fb/page.html")
	if c := candidates(from, "main.js"); len(c) == 0 || c[0].String() != "https://a.test/a%2Fb/main.js" {
		t.Errorf("an encoded slash: %v", c)
	}
	given, _ := url.Parse("https://example.com/")
	explicit, _ := url.Parse("https://example.com:443/x.js")
	if p := (&page{given: given, final: given, scope: Origin}); !p.inScope(explicit) {
		t.Error(":443 taken for another origin")
	}
}

// Public pages use the guarded client, which refuses private addresses;
// only private pages use the other.
func TestClientFor(t *testing.T) {
	f := New(options())
	defer f.Close()
	if f.clientFor(&page{}) != f.public || f.clientFor(&page{private: true}) != f.private {
		t.Error("a page's requests on the wrong pool")
	}
}

// TestPage_OutOfScopeSaid checks that scripts the page names outside the
// scope are counted in a warning that names the flag to read them.
func TestPage_OutOfScopeSaid(t *testing.T) {
	cdn := serve(t, map[string]string{"/a.js": `x()`, "/b.js": `x()`}, false)
	s := serve(t, map[string]string{"/": `<script src="` + cdn.other() + `/a.js"></script><script src="` + cdn.other() + `/b.js"></script>`}, false)
	p := fetchPage(t, options(), s.URL+"/")
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0].Error(), "2 scripts outside -scope") || !strings.Contains(p.Warnings[0].Error(), "-scope all") {
		t.Errorf("warnings %v", p.Warnings)
	}
	// on another port of the same site, -scope site is enough
	o := options()
	o.Scope = Origin
	if p := fetchPage(t, o, s.URL+"/"); len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0].Error(), "-scope all") {
		t.Errorf("another site's scripts: %v", p.Warnings)
	}
	port := serve(t, map[string]string{"/a.js": `x()`}, false)
	s2 := serve(t, map[string]string{"/": `<script src="` + port.URL + `/a.js"></script>`}, false)
	if p := fetchPage(t, o, s2.URL+"/"); len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0].Error(), "1 script outside -scope not fetched; -scope site reads it") {
		t.Errorf("another port's script: %v", p.Warnings)
	}
}

// TestPrivateHost checks that every form of a private address is private
// by its form, as a proxy or a resolver would read it.
func TestPrivateHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "127.0.0.1.": true, "127.1": true, "127.0.1": true, "0x7f.1": true,
		"0177.0.0.1": true, "2130706433": true, "0x7f000001": true, "10.1": true, "169.254.169.254.": true,
		"[::ffff:127.0.0.1]": true, "[64:ff9b::a9fe:a9fe]": true, "[fec0::1]": true, "198.18.0.1": true,
		"0.0.0.10": true, "localhost.localdomain": true, "intranet": true, "app.internal": true,
		"example.com": false, "8.8.8.8": false, "93.184.216.34": false, "[2606:4700::1]": false,
		"123.example.com": false, "0x7g.1": false, "256.1.1.1": false, "1.2.3.4.5": false,
	} {
		if got := privateHost(host); got != want {
			t.Errorf("privateHost(%q) = %v", host, got)
		}
	}
}

// TestPageState checks how a page's connections decide where its hops may
// go: the first connection that is made decides; after a public one, a
// connection to a private address - pooled or new - cancels the request;
// a proxied first hop is decided by its host's form; scripts are never
// decided.
func TestPageState(t *testing.T) {
	l4, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l4.Close() }()
	l6, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp6", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	defer func() { _ = l6.Close() }()
	conn := func(l net.Listener) net.Conn {
		c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return guard(c) // as the dialers hand out every connection
	}
	public := netip.MustParseAddr("127.0.0.1") // stands in for a public address
	privateConn = func(a netip.Addr) bool { return a != public && private(a) }
	defer func() { privateConn = private }()
	got := func(ctx context.Context, c net.Conn) {
		httptrace.ContextClientTrace(ctx).GotConn(httptrace.GotConnInfo{Conn: c})
	}
	for _, c := range []struct {
		name          string
		page          bool
		proxy, host   string
		first, second net.Listener
		refused, priv bool
	}{
		{name: "public then private", page: true, first: l4, second: l6, refused: true},
		{name: "private then public", page: true, first: l6, second: l4, priv: true},
		{name: "public then public", page: true, first: l4, second: l4},
		{name: "a script", first: l4, second: l6},
		{name: "proxied, private by form", page: true, proxy: "p:1", host: "intranet", first: l4, priv: true},
		{name: "proxied, public by form", page: true, proxy: "p:1", host: "example.com", first: l4},
	} {
		ctx, st := withState(t.Context(), 5, c.page)
		st.proxy, st.host = c.proxy, c.host
		got(ctx, conn(c.first))
		if c.second != nil {
			got(ctx, conn(c.second))
		}
		priv, _ := st.pagePrivate()
		if st.refused != c.refused || priv != c.priv || c.page && st.mayReach() != c.priv {
			t.Errorf("%s: refused %v, private %v", c.name, st.refused, priv)
		}
	}
}

// TestDialer_ProxyPerRequest checks that only a request that chose a proxy
// may dial it: another request to the same address is guarded.
func TestDialer_ProxyPerRequest(t *testing.T) {
	s := serve(t, map[string]string{"/a.js": `x()`}, false)
	addr := strings.TrimPrefix(s.URL, "http://")
	dial := New(options()).dialer(guarded)
	ctx, st := withState(t.Context(), 1, false)
	st.proxy = addr
	if c, err := dial(ctx, "tcp", addr); err != nil {
		t.Errorf("the request's own proxy: %v", err)
	} else {
		_ = c.Close()
	}
	other, _ := withState(t.Context(), 1, false)
	if _, err := dial(other, "tcp", addr); !Private(err) {
		t.Errorf("another request reached the proxy's private address: %v", err)
	}
}

// TestPage_RetriesCounted checks that the transport's own retry of a
// request whose pooled connection closed counts against the budget.
func TestPage_RetriesCounted(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked++
		reused := seen[r.RemoteAddr]
		seen[r.RemoteAddr] = true
		mu.Unlock()
		if reused {
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = c.Close() // a pooled connection closed before answering
			}
			return
		}
		if r.URL.Path == "/" {
			var b strings.Builder
			for i := range 30 {
				fmt.Fprintf(&b, `<script src="/s%d.js"></script>`, i)
			}
			_, _ = fmt.Fprint(w, b.String())
			return
		}
		_, _ = fmt.Fprint(w, `x()`)
	}))
	defer srv.Close()
	o := options()
	o.MaxRequests = 20
	fetchPage(t, o, srv.URL+"/")
	mu.Lock()
	defer mu.Unlock()
	if asked > 20 {
		t.Errorf("%d requests for a limit of 20", asked)
	}
}

// TestPage_RateWaitIsNoTimeout checks that time spent waiting for the rate
// does not count toward a request's timeout.
func TestPage_RateWaitIsNoTimeout(t *testing.T) {
	files := map[string]string{"/": ""}
	var b strings.Builder
	for i := range 8 {
		fmt.Fprintf(&b, `<script src="/s%d.js"></script>`, i)
		files[fmt.Sprintf("/s%d.js", i)] = `x()`
	}
	files["/"] = b.String()
	s := serve(t, files, false)
	o := options()
	o.Rate, o.Timeout = 8, 500*time.Millisecond
	if p := fetchPage(t, o, s.URL+"/"); len(p.Scripts) != 8 {
		t.Errorf("%d of 8 scripts, warnings %v", len(p.Scripts), p.Warnings)
	}
}

// TestPage_SlowBodyTimesOut checks that a server that stops sending after
// its headers is given up on after the timeout.
func TestPage_SlowBodyTimesOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = fmt.Fprint(w, `<script src="/slow.js"></script>`)
			return
		}
		_, _ = fmt.Fprint(w, "x(")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	o := options()
	o.Timeout = 300 * time.Millisecond
	start := time.Now()
	p := fetchPage(t, o, srv.URL+"/")
	if d := time.Since(start); d > 2*time.Second || len(p.Scripts) != 0 {
		t.Errorf("%v, %d scripts", d, len(p.Scripts))
	}
}

// TestPage_CacheKeepsWholeBodies checks that a script one page read only in
// part, for want of bytes, is read whole by the next.
func TestPage_CacheKeepsWholeBodies(t *testing.T) {
	big := strings.Repeat("a", 900)
	s := serve(t, map[string]string{
		"/a":      `<script src="/big.js"></script>` + strings.Repeat(" ", 900),
		"/b":      `<script src="/big.js"></script>`,
		"/big.js": big,
	}, false)
	o := options()
	o.MaxScript, o.MaxBytes = 1000, 1100
	f := New(o)
	defer f.Close()
	if _, err := f.Page(t.Context(), s.URL+"/a"); err != nil {
		t.Fatal(err)
	}
	pb, err := f.Page(t.Context(), s.URL+"/b")
	if err != nil {
		t.Fatal(err)
	}
	if len(pb.Scripts) != 1 || pb.Scripts[0].Source != big {
		t.Errorf("the second page read %d bytes of 900", len(pb.Scripts[0].Source))
	}
}

// TestPage_InlineScriptsBounded checks that a page of countless inline
// scripts is read as a bounded number of them, none of their code lost.
func TestPage_InlineScriptsBounded(t *testing.T) {
	var b strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&b, `<script>fetch("/api/n%d")</script>`, i)
	}
	s := serve(t, map[string]string{"/": b.String()}, false)
	o := options()
	o.MaxScript, o.MaxBytes = 1<<20, 1<<20
	p := fetchPage(t, o, s.URL+"/")
	if len(p.Scripts) > maxInlines {
		t.Errorf("%d scripts", len(p.Scripts))
	}
	var all strings.Builder
	for _, sc := range p.Scripts {
		all.WriteString(sc.Source)
	}
	if !strings.Contains(all.String(), `"/api/n0"`) || !strings.Contains(all.String(), `"/api/n4999"`) {
		t.Error("inline code was lost")
	}
}

// TestPage_DecidedByConnection checks that a page is public or private by
// the address its own connection reached: a public page's scripts on a
// private address are refused, and a private page's are read. 127.0.0.1
// stands in for a public address, and the scripts are served on ::1.
func TestPage_DecidedByConnection(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp6", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	script := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `fetch("/api/a")`)
	}))
	script.Listener = l
	script.Start()
	defer script.Close()
	page := serve(t, map[string]string{"/": `<script src="` + script.URL + `/a.js"></script>`}, false)
	o := options()
	o.Scope = All
	if p := fetchPage(t, o, page.URL+"/"); len(p.Scripts) != 1 {
		t.Fatalf("a private page's script: %d scripts, %v", len(p.Scripts), p.Warnings)
	}
	public := netip.MustParseAddr("127.0.0.1")
	privateConn = func(a netip.Addr) bool { return a != public && private(a) }
	defer func() { privateConn = private }()
	p := fetchPage(t, o, page.URL+"/")
	if len(p.Scripts) != 0 || len(p.Warnings) == 0 || !Private(p.Warnings[0]) {
		t.Errorf("a public page read a private script: %d scripts, %v", len(p.Scripts), p.Warnings)
	}
}

// TestPage_ConnectionsNotPooled checks that no two pages share a
// connection, so one opened for a private page never carries another's.
func TestPage_ConnectionsNotPooled(t *testing.T) {
	var mu sync.Mutex
	var from []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		from = append(from, r.RemoteAddr)
		mu.Unlock()
		_, _ = fmt.Fprint(w, "<p>")
	}))
	defer srv.Close()
	f := New(options())
	defer f.Close()
	for range 2 {
		if _, err := f.Page(t.Context(), srv.URL+"/"); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(from) != 2 || from[0] == from[1] {
		t.Errorf("pages came from %v", from)
	}
}

// TestGet_RedirectsWithinAllowance checks that a redirect past a request's
// allowance is never sent.
func TestGet_RedirectsWithinAllowance(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		http.Redirect(w, r, r.URL.Path+"x", http.StatusFound)
	}))
	defer srv.Close()
	f := New(options())
	defer f.Close()
	u, _ := url.Parse(srv.URL + "/a")
	for range 3000 { // the race it guards is rare
		mu.Lock()
		hits = 0
		mu.Unlock()
		_, err := f.get(t.Context(), &page{given: u, final: u, private: true, scope: All}, u, 1<<10, 2, false)
		mu.Lock()
		h := hits
		mu.Unlock()
		if !errors.Is(err, errLimit) || h > 2 {
			t.Fatalf("%d requests for an allowance of 2: %v", h, err)
		}
	}
}

// TestRedact checks that credentials are taken out of addresses that do
// not parse as well as of those that do.
func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"http://bob:hunter2@bad host/":        "http://bad host/",
		"ftp://bob:hunter2@127.0.0.1/x?a=b@c": "ftp://127.0.0.1/x?a=b@c",
		"https://a@b@c.example#x@y":           "https://c.example#x@y",
		"https://example.com/p@q":             "https://example.com/p@q",
		"example.com":                         "example.com",
		"https://u:p@[::1]:8080":              "https://[::1]:8080",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

type servedKey struct{}

// TestPage_BudgetNeverExceeded is a smoke test of -max-requests under
// retries, a whole page at a time: a server that drops every request on a
// reused connection makes the client retry on another. The race it covers
// rarely shows here; TestDial_RefusedPastAllowance and
// TestGet_RetryOnPooledConnNotWritten hold each guard deterministically.
func TestPage_BudgetNeverExceeded(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served := r.Context().Value(servedKey{}).(*int) // requests this connection carried
		mu.Lock()
		asked++
		*served++
		reused := *served > 1
		mu.Unlock()
		if reused {
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = c.Close() // a pooled connection closed before answering
			}
			return
		}
		if r.URL.Path == "/" {
			var b strings.Builder
			for i := range 12 {
				fmt.Fprintf(&b, `<script src="/s%d.js"></script>`, i)
			}
			_, _ = fmt.Fprint(w, b.String())
			return
		}
		_, _ = fmt.Fprint(w, `x()`)
	}))
	srv.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, servedKey{}, new(int))
	}
	srv.Start()
	defer srv.Close()
	o := options()
	o.MaxRequests = 6
	for i := range 500 {
		mu.Lock()
		asked = 0
		mu.Unlock()
		f := New(o) // no cache shared between pages: every page asks the server
		_, err := f.Page(t.Context(), srv.URL+"/")
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		n := asked
		mu.Unlock()
		if n > o.MaxRequests {
			t.Fatalf("page %d: %d requests for a limit of %d", i, n, o.MaxRequests)
		}
	}
}

// TestGet_RetryPastAllowanceNotWritten makes the race deterministic: the
// server drops the request a pooled connection carries, the transport
// retries it on a new connection, and the cancel that should stop that
// retry is made to lose its race with the write. The connection itself
// must refuse to write it, over plain HTTP and beneath TLS.
func TestGet_RetryPastAllowanceNotWritten(t *testing.T) {
	for _, tls := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%v", tls), func(t *testing.T) { retryPastAllowance(t, tls) })
	}
}

func retryPastAllowance(t *testing.T, tls bool) {
	cancelOnOverflow = false
	defer func() { cancelOnOverflow = true }()
	var mu sync.Mutex
	asked := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served := r.Context().Value(servedKey{}).(*int)
		mu.Lock()
		asked++
		*served++
		reused := *served > 1
		mu.Unlock()
		if reused {
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = c.Close()
			}
			return
		}
		_, _ = fmt.Fprint(w, `x()`)
	}))
	srv.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, servedKey{}, new(int))
	}
	o := options()
	if tls {
		srv.StartTLS()
		o.Insecure = true
	} else {
		srv.Start()
	}
	defer srv.Close()
	f := New(o)
	defer f.Close()
	u, _ := url.Parse(srv.URL + "/a.js")
	p := &page{given: u, final: u, private: true, scope: All}
	if _, err := f.get(t.Context(), p, u, 1<<10, 5, false); err != nil {
		t.Fatal(err) // leaves its connection idle in the pool
	}
	mu.Lock()
	before := asked
	mu.Unlock()
	b, _ := url.Parse(srv.URL + "/b.js")
	_, err := f.get(t.Context(), p, b, 1<<10, 1, false)
	mu.Lock()
	sent := asked - before
	mu.Unlock()
	if sent > 1 || !errors.Is(err, errLimit) {
		t.Errorf("%d requests written for an allowance of 1: %v", sent, err)
	}
}

// TestGuardConn_RefusesPastAllowance holds the guard itself: a socket
// carrying a request past its allowance writes nothing; for one within it,
// or for no request yet (a proxy's CONNECT), it writes.
func TestGuardConn_RefusesPastAllowance(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	g := &guardConn{Conn: a}
	go func() { _, _ = io.Copy(io.Discard, b) }()
	if _, err := g.Write([]byte("CONNECT")); err != nil {
		t.Errorf("no request yet: %v", err)
	}
	within := &reqState{allowed: 1, conns: 1}
	g.carry(within)
	if _, err := g.Write([]byte("GET /a")); err != nil {
		t.Errorf("within the allowance: %v", err)
	}
	g.carry(&reqState{allowed: 1, conns: 2, overflow: true})
	if n, err := g.Write([]byte("GET /b")); n != 0 || !errors.Is(err, errLimit) {
		t.Errorf("past the allowance: wrote %d, %v", n, err)
	}
}

// TestGuardOf_Unwraps finds the socket under what a request is handed -
// TLS, TLS inside a proxy's TLS - and nothing under a wrapper it cannot
// see through, which the trace then refuses to use.
func TestGuardOf_Unwraps(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	g := guard(a)
	inner := tls.Client(g, &tls.Config{InsecureSkipVerify: true}) // no handshake is made
	outer := tls.Client(inner, &tls.Config{InsecureSkipVerify: true})
	for name, c := range map[string]net.Conn{"socket": g, "TLS": inner, "TLS in TLS": outer} {
		if guardOf(c) != g {
			t.Errorf("%s: socket not found", name)
		}
	}
	if guardOf(opaqueConn{g}) != nil {
		t.Error("a wrapper with no way under it was taken for the socket")
	}
}

type opaqueConn struct{ net.Conn }

// countConns starts srv counting the connections clients open to it, and
// returns the count.
func countConns(srv *httptest.Server) func() int {
	var mu sync.Mutex
	n := 0
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			mu.Lock()
			n++
			mu.Unlock()
		}
	}
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// dropReused is a server that answers the first request on each
// connection and drops any later one, as a server closing a pooled
// connection does; asked counts the requests it was sent.
func dropReused(t *testing.T, before func(*httptest.Server)) (srv *httptest.Server, asked func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served := r.Context().Value(servedKey{}).(*int)
		mu.Lock()
		n++
		*served++
		reused := *served > 1
		mu.Unlock()
		if r.URL.Path == "/hold" {
			time.Sleep(100 * time.Millisecond) // two at once open two connections
		}
		if reused {
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = c.Close()
			}
			return
		}
		_, _ = fmt.Fprint(w, `x()`)
	}))
	srv.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, servedKey{}, new(int))
	}
	if before != nil {
		before(srv)
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

// TestDial_RefusedPastAllowance: a retry past the allowance opens no
// connection at all - no handshake, no name sent in a TLS hello.
func TestDial_RefusedPastAllowance(t *testing.T) {
	var conns func() int
	srv, asked := dropReused(t, func(s *httptest.Server) { conns = countConns(s) })
	f := New(options())
	defer f.Close()
	p := privatePage(srv.URL)
	if _, err := f.get(t.Context(), p, mustURL(srv.URL+"/a.js"), 1<<10, 5, false); err != nil {
		t.Fatal(err) // leaves its connection idle in the pool
	}
	c0, a0 := conns(), asked()
	_, err := f.get(t.Context(), p, mustURL(srv.URL+"/b.js"), 1<<10, 1, false)
	if opened, sent := conns()-c0, asked()-a0; opened != 0 || sent != 1 || !errors.Is(err, errLimit) {
		t.Errorf("past the allowance: %d connections opened, %d requests sent, %v", opened, sent, err)
	}
}

// TestGet_RetryOnPooledConnNotWritten: a retry the transport makes on
// another connection already in the pool needs no dial, so only the socket
// can refuse it; the cancel is made to lose its race.
func TestGet_RetryOnPooledConnNotWritten(t *testing.T) {
	cancelOnOverflow = false
	defer func() { cancelOnOverflow = true }()
	srv, asked := dropReused(t, nil)
	f := New(options())
	defer f.Close()
	p := privatePage(srv.URL)
	var wg sync.WaitGroup
	for i := range 2 { // two at once: two connections left idle
		wg.Go(func() {
			if _, err := f.get(t.Context(), p, mustURL(fmt.Sprintf("%s/hold?%d", srv.URL, i)), 1<<10, 5, false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	a0 := asked()
	_, err := f.get(t.Context(), p, mustURL(srv.URL+"/b.js"), 1<<10, 1, false)
	if sent := asked() - a0; sent > 1 || !errors.Is(err, errLimit) {
		t.Errorf("%d requests written for an allowance of 1: %v", sent, err)
	}
}

// TestFetcher_CloseReleasesIdle: Close closes the connections left idle.
func TestFetcher_CloseReleasesIdle(t *testing.T) {
	var mu sync.Mutex
	open := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `x()`)
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch st {
		case http.StateNew:
			open++
		case http.StateClosed, http.StateHijacked:
			open--
		default:
		}
	}
	srv.Start()
	defer srv.Close()
	f := New(options())
	if _, err := f.get(t.Context(), privatePage(srv.URL), mustURL(srv.URL+"/a.js"), 1<<10, 5, false); err != nil {
		t.Fatal(err)
	}
	f.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := open
		mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections still open after Close", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

func privatePage(at string) *page {
	u := mustURL(at)
	return &page{given: u, final: u, private: true, scope: All}
}

// TestTrace_UnguardedRefused: a connection whose socket the guard cannot
// find under it is not used - the request is cancelled and said to be.
func TestTrace_UnguardedRefused(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	ctx, st := withState(t.Context(), 5, false)
	httptrace.ContextClientTrace(ctx).GotConn(httptrace.GotConnInfo{Conn: opaqueConn{guard(a)}})
	if !st.unguarded || ctx.Err() == nil {
		t.Errorf("unguarded %v, cancelled %v", st.unguarded, ctx.Err() != nil)
	}
}

// TestReqState_DoneReleasesItsSocket: a request that is done lets go of
// its socket, and leaves alone a socket another request now carries.
func TestReqState_DoneReleasesItsSocket(t *testing.T) {
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	g := guard(a).(*guardConn) //nolint:forcetypeassert // guard returns a *guardConn
	first, second := &reqState{guard: g}, &reqState{guard: g}
	g.carry(first)
	first.done()
	if g.s != nil {
		t.Error("a request that is done still holds its socket")
	}
	g.carry(second)
	first.done()
	if g.s != second {
		t.Error("a request that is done let go of another's socket")
	}
}

// TestGet_ReleasesItsConnection: once a request is read, the connection
// left idle in the pool holds no request.
func TestGet_ReleasesItsConnection(t *testing.T) {
	s := serve(t, map[string]string{"/a.js": `x()`}, false)
	f := New(options())
	defer f.Close()
	tr := f.private.Transport.(*paced).next.(*http.Transport) //nolint:forcetypeassert // as New builds it
	var mu sync.Mutex
	var socks []*guardConn
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if g, ok := c.(*guardConn); ok {
			mu.Lock()
			socks = append(socks, g)
			mu.Unlock()
		}
		return c, err
	}
	if _, err := f.get(t.Context(), privatePage(s.URL), mustURL(s.URL+"/a.js"), 1<<10, 5, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(socks) == 0 {
		t.Fatal("no connection was dialled")
	}
	for _, g := range socks {
		g.mu.Lock()
		held := g.s != nil
		g.mu.Unlock()
		if held {
			t.Error("an idle connection still holds the request it carried")
		}
	}
}

// TestReqState_Stopped names why the trace stopped a request - a cancel
// alone would say only that the request was cancelled - and whether the
// connections it used stand as counted.
func TestReqState_Stopped(t *testing.T) {
	for i, c := range []struct {
		s       *reqState
		want    error
		counted bool
	}{
		{&reqState{unguarded: true, overflow: true}, errUnguarded, false},
		{&reqState{refused: true, overflow: true}, errPrivate, false},
		{&reqState{overflow: true}, errLimit, true},
		{&reqState{}, nil, false},
	} {
		if err, counted := c.s.stopped(); !errors.Is(err, c.want) || err == nil && c.want != nil || counted != c.counted {
			t.Errorf("row %d: %v, %v; want %v, %v", i, err, counted, c.want, c.counted)
		}
	}
}

// TestGet_UnguardedSaysSo: a request on a connection whose socket the
// guard cannot find fails as that, not as a bare cancellation.
func TestGet_UnguardedSaysSo(t *testing.T) {
	s := serve(t, map[string]string{"/a.js": `x()`}, false)
	f := New(options())
	defer f.Close()
	tr := f.private.Transport.(*paced).next.(*http.Transport) //nolint:forcetypeassert // as New builds it
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return opaqueConn{c}, nil
	}
	if _, err := f.get(t.Context(), privatePage(s.URL), mustURL(s.URL+"/a.js"), 1<<10, 5, false); !errors.Is(err, errUnguarded) {
		t.Errorf("err = %v", err)
	}
}
