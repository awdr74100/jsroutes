// Package fetch collects the scripts a page delivers to a browser: those
// its HTML references, inline scripts, and the scripts they load in turn,
// including chunks a bundler runtime loads by id. Fetching stays within a
// scope and a request rate, and within limits that hold whatever the site
// sends.
package fetch

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/awdr74100/jsroutes"
)

// Options configures and limits fetching.
type Options struct {
	Scope       Scope
	MaxRequests int           // requests per page, scripts and redirects included
	MaxScript   int64         // bytes read per page or script; the rest is dropped
	MaxBytes    int64         // bytes read per page and all its scripts
	Timeout     time.Duration // per request
	Rate        float64       // requests per second to one host; 0 for no limit
	Headers     http.Header   // sent only to the page's own site
	Host        string        // if set, Host header for the page's own host
	Proxy       *url.URL      // nil uses the proxy from the environment
	Insecure    bool          // accept any TLS certificate
	UserAgent   string
}

// Page is the result of fetching a page: its scripts, the base URL for
// relative routes, and non-fatal errors.
type Page struct {
	URL      *url.URL
	Base     *url.URL
	Scripts  []jsroutes.Script
	Warnings []error
	// Imports is the page's import maps: what a module specifier loads.
	Imports *ImportMap
}

// Fetcher fetches pages and their scripts. It is safe for concurrent use
// and caches scripts across pages.
type Fetcher struct {
	opts Options
	// Separate connection pools, so a connection opened for a page on a
	// private address never carries a public page's request.
	public, private, pages *http.Client
	pace                   *pacer // shared by every pool: the rate is per host

	mu        sync.Mutex
	cache     map[cacheKey]cached
	cacheSize int64
}

// Fixed limits.
const (
	cacheMax      = 256 << 20 // bytes of scripts cached across pages
	maxRedirects  = 5
	scriptWorkers = 8  // concurrent fetches per page; the host rate still applies
	maxRuntimes   = 16 // bundler runtimes followed per page
)

// New returns a Fetcher configured by opts.
func New(opts Options) *Fetcher {
	f := &Fetcher{opts: opts, cache: map[cacheKey]cached{}, pace: &pacer{due: map[string]time.Time{}}}
	if opts.Rate > 0 {
		f.pace.interval = time.Duration(float64(time.Second) / opts.Rate)
	}
	f.public = f.client(guarded)
	f.private = f.client(open)
	f.pages = f.client(firstDecides)
	return f
}

func (f *Fetcher) client(mode dialMode) *http.Client {
	choose := http.ProxyFromEnvironment
	if f.opts.Proxy != nil {
		choose = http.ProxyURL(f.opts.Proxy)
	}
	transport := &http.Transport{
		// the proxy is chosen per request, and recorded with the request,
		// so the dialer knows that dial is to a proxy and no other
		Proxy: func(req *http.Request) (*url.URL, error) {
			u, err := choose(req)
			if s := stateOf(req.Context()); s != nil {
				s.mu.Lock()
				s.proxy, s.host = "", req.URL.Hostname()
				if u != nil {
					s.proxy = hostPort(u)
				}
				s.mu.Unlock()
			}
			return u, err
		},
		DialContext:           f.dialer(mode),
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: f.opts.Insecure}, //nolint:gosec // opt-in, for targets with untrusted certificates
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   f.opts.Timeout,
		ResponseHeaderTimeout: f.opts.Timeout,
		// a page's connections are never pooled: one opened for a private
		// page must not carry another page's request
		DisableKeepAlives: mode == firstDecides,
	}
	return &http.Client{Transport: &paced{next: transport, pacer: f.pace, timeout: f.opts.Timeout}, CheckRedirect: f.redirect}
}

// clientFor returns the client for p's requests: the guarded one unless
// the page itself is on a private address.
func (f *Fetcher) clientFor(p *page) *http.Client {
	if p.private {
		return f.private
	}
	return f.public
}

// Close releases idle connections.
func (f *Fetcher) Close() {
	f.public.CloseIdleConnections()
	f.private.CloseIdleConnections()
	f.pages.CloseIdleConnections()
}

var (
	errOutOfScope = errors.New("out of scope")
	errLimit      = errors.New("request limit for the page reached")
)

type (
	pageKey struct{} // marks the request for the page itself
)

// redirect checks each hop against the scope and the page's request
// budget. It strips user-supplied headers from hops that leave the page's
// site and never sends a Referer.
func (f *Fetcher) redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("too many redirects")
	}
	ctx := req.Context()
	p := pageOf(ctx)
	if p == nil {
		return nil
	}
	isPage, _ := ctx.Value(pageKey{}).(bool)
	if isPage && !p.pageHop(req.URL) || !isPage && !p.inScope(req.URL) {
		return fmt.Errorf("redirect to %s: %w", shown(req.URL), errOutOfScope)
	}
	private := p.private
	if s := stateOf(ctx); isPage && s != nil {
		if priv, decided := s.pagePrivate(); decided {
			private = priv // the page's own first connection decides its hops
		}
	}
	if !private && privateHost(req.URL.Hostname()) {
		return fmt.Errorf("redirect to %s: %w", shown(req.URL), errPrivate)
	}
	req.Header.Del("Referer")
	if !p.trusted(req.URL) {
		for k := range f.opts.Headers {
			req.Header.Del(k)
		}
		req.Header.Set("User-Agent", f.opts.UserAgent)
	}
	if !p.hostOverride(req.URL) {
		req.Host = ""
	}
	return nil
}

// Page fetches the page at and collects its scripts. A page given
// without a scheme is fetched over HTTPS.
func (f *Fetcher) Page(ctx context.Context, at string) (*Page, error) {
	u, err := pageURL(at)
	if err != nil {
		return nil, err
	}
	// until its connection says otherwise, a page is judged by its host's form
	pg := &page{given: u, final: u, scope: f.opts.Scope, private: privateHost(u.Hostname()), host: f.opts.Host}
	ctx = context.WithValue(ctx, ctxKey{}, pg)
	g := &gather{f: f, pg: pg, budget: f.opts.MaxRequests, room: f.opts.MaxBytes, out: &Page{}}
	got, err := f.get(context.WithValue(ctx, pageKey{}, true), pg, u, f.opts.MaxScript, g.budget, true)
	if err != nil {
		return nil, err
	}
	g.budget, g.room = g.budget-got.asked, g.room-int64(len(got.body))
	if got.truncated {
		g.warn(fmt.Errorf("%s: read only the first %d bytes", shown(u), f.opts.MaxScript))
	}
	pg.final = got.at
	// the page is what its final connection reached; through a proxy,
	// only its host's form can tell
	if got.proxied {
		pg.private = privateHost(got.at.Hostname())
	} else {
		pg.private = got.private
	}
	doc := readHTML(ctx, got.body, got.at)
	g.out.URL, g.out.Base, g.out.Imports = got.at, doc.base, &ImportMap{}
	for _, m := range doc.maps {
		g.out.Imports.add(m, doc.base)
	}
	g.queue = &queue{seen: map[string]bool{}, tried: map[string]bool{}, good: map[string]bool{}, max: 2 * max(f.opts.MaxRequests, 1)}
	g.idSeen, g.have = map[string]bool{}, map[string]bool{}
	for _, src := range doc.srcs {
		g.push(doc.base, src, true)
	}
	for k, code := range inlines(doc.inlines) {
		s := jsroutes.Script{URL: shown(got.at) + "#inline-" + strconv.Itoa(k), Source: code}
		g.out.Scripts = append(g.out.Scripts, s)
		g.read(s, doc.base)
	}
	if code := formsScript(doc.forms, doc.base, got.at); code != "" {
		s := jsroutes.Script{URL: shown(got.at) + "#forms", Source: code}
		g.out.Scripts = append(g.out.Scripts, s)
	}
	// every module the import map names is one the page may load: a
	// loader may import them by the keys the map lists, as a bundler's
	// runtime loads the chunks its map lists. After the page's own
	// scripts, which say what is loaded first.
	for _, addr := range g.out.Imports.addresses() {
		g.push(doc.base, addr, true)
	}
	g.run(ctx)
	return g.out, nil
}

// pageURL parses a user-supplied page: a URL, or a bare host that is
// fetched over HTTPS.
func pageURL(at string) (*url.URL, error) {
	at = strings.TrimSpace(at)
	if !strings.Contains(at, "://") {
		at = "https://" + at
	}
	u, err := url.Parse(at)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("not an http(s) URL: %q", Redact(at))
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// Redact removes a user name and password from an address written as
// text, which need not parse: scheme://user:password@host/... is given as
// scheme://host/....
func Redact(s string) string {
	_, after, ok := strings.Cut(s, "://")
	if !ok {
		return s
	}
	start := len(s) - len(after)
	end := start + len(after)
	if i := strings.IndexAny(after, "/?#"); i >= 0 {
		end = start + i
	}
	if at := strings.LastIndex(s[start:end], "@"); at >= 0 {
		return s[:start] + s[start+at+1:]
	}
	return s
}

// shown is u as messages and script names give it: without userinfo,
// which may hold a password.
func shown(u *url.URL) string {
	c := *u
	c.User = nil
	return c.String()
}

// maxInlines bounds the inline scripts kept apart; the rest are joined
// into one. Classic inline scripts share one global scope, so joining
// them reads them as the browser runs them.
const maxInlines = 64

func inlines(codes []string) []string {
	if len(codes) <= maxInlines {
		return codes
	}
	out := append([]string{}, codes[:maxInlines-1]...)
	return append(out, strings.Join(codes[maxInlines-1:], "\n;\n"))
}

// gather holds the state of collecting one page's scripts. Only run's
// goroutine touches it; fetches report back over a channel.
type gather struct {
	f      *Fetcher
	pg     *page
	out    *Page
	queue  *queue
	ids    []string         // chunk ids requested from bundler runtimes
	idSeen map[string]bool  // deduplicates ids
	have   map[string]bool  // addresses of scripts kept
	loads  []jsroutes.Loads // bundler runtimes found so far
	budget int              // requests left
	room   int64            // bytes left
	found  []ranked         // scripts fetched
	// outOfScope counts scripts the page names outside -scope, and
	// offSite those of them outside its site too
	outOfScope, offSite int
}

// maxIDs caps the chunk ids followed per page. Ids beyond what the
// request budget can fetch only waste time.
func (g *gather) maxIDs() int { return min(4*max(g.f.opts.MaxRequests, 1), 10000) }

// read queues the scripts s loads. Each runtime/id pair is resolved
// once: a new runtime against known ids, a new id against known runtimes.
func (g *gather) read(s jsroutes.Script, from *url.URL) {
	l := jsroutes.ReadLoads(s.Source)
	// a bare import the import map names loads the file it maps to, and is
	// not tried as a path besides; one it does not name may still be a
	// bundle's file, named relative to a directory
	mapped := map[string]bool{}
	for _, spec := range l.Imports {
		if addr, ok := g.out.Imports.Resolve(spec, s.URL); ok {
			mapped[spec] = !urlLike(spec)
			g.push(from, addr, false)
		}
	}
	for _, name := range l.Files {
		if !mapped[name] {
			g.push(from, name, false)
		}
	}
	var fresh []string
	for _, id := range l.IDs {
		if !g.idSeen[id] && len(g.ids) < g.maxIDs() {
			g.idSeen[id] = true
			g.ids = append(g.ids, id)
			fresh = append(fresh, id)
		}
	}
	for _, rt := range g.loads {
		for _, name := range rt.Chunks(fresh) {
			g.push(from, name, false)
		}
	}
	if l.Runtime() && len(g.loads) < maxRuntimes {
		g.loads = append(g.loads, l)
		for _, name := range append(l.Listed(), l.Chunks(g.ids)...) {
			g.push(from, name, false)
		}
	}
}

// push queues a script referenced by the page or by another script.
// Names from the page's HTML resolve against its base, as in a browser.
func (g *gather) push(from *url.URL, name string, named bool) {
	if g.queue.full() {
		g.queue.dropped++
		return
	}
	cands := candidates(from, name)
	if named {
		cands = cands[:min(len(cands), 1)]
	}
	guessed := len(cands) > 1
	inScope := slices.DeleteFunc(slices.Clone(cands), func(c *url.URL) bool { return !g.pg.inScope(c) })
	if named && len(cands) > 0 && len(inScope) == 0 {
		g.outOfScope++
		if site(cands[0].Hostname()) != site(g.pg.given.Hostname()) {
			g.offSite++
		}
	}
	cands = inScope
	ref := ""
	if guessed {
		ref = strings.TrimSpace(name)
	}
	g.queue.push(job{cands: cands, named: named, ref: ref})
}

// candidates returns the URLs a script name may refer to. An absolute
// URL or root-relative path has one candidate; ./ and ../ resolve against
// the referring script, as an import does. Any other relative name may be
// relative to the script or to the bundle's public path, so each
// ancestor directory up to the root is a candidate.
func candidates(from *url.URL, name string) []*url.URL {
	name = strings.TrimSpace(name)
	ref, err := url.Parse(name)
	if err != nil {
		return nil
	}
	ref.Fragment, ref.RawFragment = "", ""
	if ref.Scheme != "" || ref.Host != "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../") {
		return []*url.URL{from.ResolveReference(ref)}
	}
	var out []*url.URL
	dir := path.Dir(from.EscapedPath())
	for range 8 {
		base, err := url.Parse(strings.TrimSuffix(dir, "/") + "/")
		if err != nil {
			break
		}
		out = append(out, from.ResolveReference(base).ResolveReference(ref))
		if dir == "/" || dir == "." || dir == "" {
			break
		}
		dir = path.Dir(dir)
	}
	return out
}

// fetched is the outcome of fetching one job.
type fetched struct {
	n         int // position in dispatch order
	j         job
	script    jsroutes.Script
	at        *url.URL
	found     *url.URL // candidate that served the script
	errs      []error
	asked     int   // requests made, redirects included
	allowed   int   // request budget
	room      int64 // byte budget
	truncated bool
}

// run fetches the queued scripts, and what they load in turn,
// concurrently while the budget lasts. Results are consumed in dispatch
// order, and new fetches start only then, so output is deterministic
// regardless of response timing.
func (g *gather) run(ctx context.Context) {
	l := &loop{results: make(chan fetched, scriptWorkers), pending: map[int]fetched{}} // buffered: workers never block, even if run panics
	for {
		g.dispatch(ctx, l)
		if l.started == l.settled {
			break
		}
		res := l.next()
		g.budget += res.allowed - res.asked
		g.room += res.room - int64(len(res.script.Source))
		if res.j.ref != "" {
			l.guessing--
		}
		g.queue.jobs, l.held = append(l.held, g.queue.jobs...), nil
		if ctx.Err() == nil {
			g.settle(res)
		}
	}
	g.leftover(ctx)
	g.order()
}

// loop is run's dispatch state.
type loop struct {
	results          chan fetched
	pending          map[int]fetched // results that arrived out of order
	started, settled int
	guessing         int   // in-flight fetches with a guessed base
	held             []job // guesses deferred until the base is known
}

// next returns the next result in dispatch order.
func (l *loop) next() fetched {
	for {
		if res, ok := l.pending[l.settled]; ok {
			delete(l.pending, l.settled)
			l.settled++
			return res
		}
		res := <-l.results
		l.pending[res.n] = res
	}
}

// dispatch starts fetches while workers, requests and bytes remain.
func (g *gather) dispatch(ctx context.Context, l *loop) {
	for l.started-l.settled < scriptWorkers && g.budget > 0 && g.room > 0 && ctx.Err() == nil {
		j, ok := g.queue.pop()
		if !ok {
			return
		}
		if j.ref != "" && len(g.queue.good) == 0 && l.guessing > 0 {
			// The bundle's base is unknown: guess one at a time until a
			// guess succeeds, then send the rest straight there.
			l.held = append(l.held, j)
			continue
		}
		cands := g.queue.untried(j)
		if len(cands) == 0 {
			continue
		}
		allowed := min(len(cands)+maxRedirects, g.budget)
		if take := min(len(cands), allowed); take < len(cands) {
			g.queue.release(cands[take:])
			g.queue.jobs = append([]job{{seq: j.seq, cands: cands[take:], named: j.named, ref: j.ref}}, g.queue.jobs...)
			cands = cands[:take]
		}
		room := min(g.f.opts.MaxScript, g.room)
		g.budget, g.room = g.budget-allowed, g.room-room
		if j.ref != "" {
			l.guessing++
		}
		go g.fetch(ctx, fetched{n: l.started, j: j, allowed: allowed, room: room}, cands, l.results)
		l.started++
	}
}

// fetch tries a job's candidates in order until one serves the script.
func (g *gather) fetch(ctx context.Context, res fetched, cands []*url.URL, out chan<- fetched) {
	defer func() {
		if p := recover(); p != nil {
			res.errs = append(res.errs, fmt.Errorf("%v (a bug: please report it)", p))
		}
		out <- res
	}()
	for _, u := range cands {
		got, err := g.f.get(ctx, g.pg, u, res.room, res.allowed-res.asked, false)
		res.asked += got.asked
		if err == nil {
			res.script, res.at, res.found, res.truncated = jsroutes.Script{URL: shown(got.at), Source: got.body}, got.at, u, got.truncated
			return
		}
		res.errs = append(res.errs, err)
		if ctx.Err() != nil || res.asked >= res.allowed {
			return
		}
	}
}

// settle records a fetch result: it keeps the script, queues what it
// loads, remembers which base served a relative name, and reports
// warnings.
func (g *gather) settle(res fetched) {
	if res.found == nil {
		switch {
		case !res.j.named || len(res.errs) == 0:
		case res.j.ref == "":
			g.warn(res.errs[0])
		default:
			g.warn(fmt.Errorf("%s: not found under any of its directories", shown(res.j.cands[0])))
		}
		return
	}
	if res.j.ref != "" {
		g.queue.good[baseOf(res.found, res.j.ref)] = true
	}
	if g.have[res.script.URL] {
		return // two names, one script: redirected to the same address
	}
	g.have[res.script.URL] = true
	if res.truncated {
		g.warn(fmt.Errorf("%s: read only the first %d bytes", shown(res.found), len(res.script.Source)))
	}
	g.found = append(g.found, ranked{res.j.named, res.j.seq, res.script})
	g.read(res.script, res.at)
}

// leftover warns about scripts the limits left unfetched.
func (g *gather) leftover(ctx context.Context) {
	if ctx.Err() != nil {
		g.warn(ctx.Err())
		return
	}
	if g.outOfScope > 0 {
		wider := "-scope site"
		if g.offSite > 0 {
			wider = "-scope all"
		}
		g.warn(fmt.Errorf("%s: %s outside -scope not fetched; %s reads %s", shown(g.out.URL), count(g.outOfScope, "script"), wider, them(g.outOfScope)))
	}
	if left := g.queue.len(); left > 0 {
		why := fmt.Sprintf("the limit of %d requests for a page (-max-requests)", g.f.opts.MaxRequests)
		if g.room <= 0 {
			why = fmt.Sprintf("the limit of %d bytes read for a page", g.f.opts.MaxBytes)
		}
		g.warn(fmt.Errorf("%s: %s not fetched: %s was reached", shown(g.out.URL), count(left, "script"), why))
	}
	if g.queue.dropped > 0 {
		g.warn(fmt.Errorf("%s: %s not followed: more than %d were queued", shown(g.out.URL), count(g.queue.dropped, "script name"), g.queue.max))
	}
}

// ranked is a fetched script with its sort key: scripts the page names,
// in page order, then the rest by URL.
type ranked struct {
	named  bool
	seq    int
	script jsroutes.Script
}

func (g *gather) order() {
	slices.SortStableFunc(g.found, func(a, b ranked) int {
		switch {
		case a.named != b.named:
			if a.named {
				return -1
			}
			return 1
		case a.named:
			return cmp.Compare(a.seq, b.seq)
		}
		return cmp.Compare(a.script.URL, b.script.URL)
	})
	for _, r := range g.found {
		g.out.Scripts = append(g.out.Scripts, r.script)
	}
}

// baseOf returns the directory under which ref resolved to u.
func baseOf(u *url.URL, ref string) string {
	r, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + hostKey(u) + strings.TrimSuffix(u.EscapedPath(), r.EscapedPath())
}

func (g *gather) warn(err error) { g.out.Warnings = append(g.out.Warnings, err) }

// got is the result of one request.
type got struct {
	private   bool // the final connection reached a private address
	proxied   bool // ... through a proxy
	body      string
	at        *url.URL // final URL after redirects
	truncated bool
	asked     int // requests made, redirects included
}

// get fetches u for page p, reading at most limit bytes and making at
// most allowed requests, redirects included. Cached scripts cost no
// requests. User-supplied headers go only to the page's site. An HTML
// response to a script request counts as not found, since many servers
// answer every unknown path with the app page.
func (f *Fetcher) get(ctx context.Context, p *page, u *url.URL, limit int64, allowed int, isPage bool) (got, error) {
	if allowed <= 0 {
		return got{}, errLimit
	}
	if !p.private && privateHost(u.Hostname()) {
		return got{}, fmt.Errorf("%s: %w", shown(u), errPrivate)
	}
	key := cacheKey{url: u.String(), trusted: p.trusted(u), private: p.private}
	if !isPage {
		if c, ok := f.cached(key); ok {
			body, truncated := c.body, c.truncated
			if int64(len(body)) > limit {
				body, truncated = body[:limit], true
			}
			// a cached script costs a request all the same, so a page reads
			// the same scripts whichever page came first
			return got{body: body, at: c.at, truncated: truncated, asked: 1}, nil
		}
	}
	ctx, st := withState(ctx, allowed, isPage)
	defer st.cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return got{}, err
	}
	if p.trusted(u) {
		maps.Copy(req.Header, f.opts.Headers)
	}
	if p.hostOverride(u) {
		req.Host = f.opts.Host
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", f.opts.UserAgent)
	}
	client := f.clientFor(p)
	if isPage {
		client = f.pages
	}
	res, err := client.Do(req)
	st.mu.Lock()
	asked, overflow, proxied, refused := min(st.conns, allowed), st.overflow, st.proxied, st.refused
	priv := st.last.IsValid() && privateConn(st.last) // where the final connection went
	st.mu.Unlock()
	if refused {
		if res != nil {
			_ = res.Body.Close()
		}
		return got{asked: max(asked, 1)}, fmt.Errorf("%s: %w", shown(u), errPrivate)
	}
	if overflow {
		if res != nil {
			_ = res.Body.Close()
		}
		return got{asked: asked}, fmt.Errorf("%s: %w", shown(u), errLimit)
	}
	if err != nil {
		return got{asked: max(asked, 1)}, fmt.Errorf("%s: %w", shown(u), unwrapURLError(err))
	}
	defer func() { _ = res.Body.Close() }() // nothing more is read
	if res.StatusCode/100 != 2 {
		return got{asked: asked}, fmt.Errorf("%s: %s", shown(u), res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return got{asked: asked}, fmt.Errorf("%s: %w", shown(u), err)
	}
	truncated := int64(len(b)) > limit
	if truncated {
		b = b[:limit]
	}
	if !isPage && isHTML(res.Header.Get("Content-Type"), b) {
		return got{asked: asked}, fmt.Errorf("%s: answered with a page, not a script", shown(u))
	}
	r := got{body: string(b), at: res.Request.URL, truncated: truncated, asked: asked, private: priv, proxied: proxied}
	if !isPage && (!truncated || limit >= f.opts.MaxScript) {
		// a body cut short by one page's budget is not what the next page
		// would read: only whole bodies, or ones cut at the script limit
		// every page has, are kept
		f.keep(key, cached{body: r.body, at: r.at, truncated: truncated})
	}
	return r, nil
}

func unwrapURLError(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return err
}

// bom is the UTF-8 byte order mark.
const bom = "\uFEFF"

// isHTML reports whether a response is HTML, by content type or by a
// leading tag. JavaScript can only start with "<" as "<!--".
func isHTML(contentType string, b []byte) bool {
	if strings.Contains(strings.ToLower(contentType), "text/html") {
		return true
	}
	s := strings.TrimLeft(strings.TrimPrefix(string(b[:min(len(b), 512)]), bom), " \t\r\n")
	return strings.HasPrefix(s, "<") && !strings.HasPrefix(s, "<!--")
}

// cacheKey separates responses fetched with the page's credentials, or
// for a private page, from those another page would get.
type cacheKey struct {
	url              string
	trusted, private bool
}

type cached struct {
	body      string
	at        *url.URL
	truncated bool
}

func (f *Fetcher) cached(k cacheKey) (cached, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.cache[k]
	return c, ok
}

func (f *Fetcher) keep(k cacheKey, c cached) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.cache[k]; ok || f.cacheSize+int64(len(c.body)) > cacheMax {
		return
	}
	f.cache[k] = c
	f.cacheSize += int64(len(c.body))
}

// queue holds the scripts still to fetch for a page, each once, up to
// max.
type queue struct {
	jobs    []job
	seen    map[string]bool // jobs, keyed by first candidate
	tried   map[string]bool // candidates fetched or being fetched
	good    map[string]bool // directories that served a relative name
	max     int
	dropped int
	next    int
}

type job struct {
	seq   int // queue order
	cands []*url.URL
	named bool   // referenced by the page itself; failures are reported
	ref   string // name relative to an unknown base; candidates are guesses
}

func (q *queue) full() bool { return len(q.jobs) >= q.max }

func (q *queue) push(j job) {
	if len(j.cands) == 0 || q.seen[j.cands[0].String()] {
		return
	}
	if q.full() {
		q.dropped++
		return
	}
	q.seen[j.cands[0].String()] = true
	j.seq = q.next
	q.next++
	q.jobs = append(q.jobs, j)
}

func (q *queue) pop() (job, bool) {
	if len(q.jobs) == 0 {
		return job{}, false
	}
	j := q.jobs[0]
	q.jobs = q.jobs[1:]
	return j, true
}

func (q *queue) len() int { return len(q.jobs) }

// untried returns j's unfetched candidates, preferring directories that
// already served a relative name, and marks them as fetched.
func (q *queue) untried(j job) []*url.URL {
	var out []*url.URL
	for _, c := range q.order(j.cands, j.ref) {
		if !q.tried[c.String()] {
			q.tried[c.String()] = true
			out = append(out, c)
		}
	}
	return out
}

// release unmarks candidates a job could not fetch within its budget.
func (q *queue) release(cands []*url.URL) {
	for _, c := range cands {
		delete(q.tried, c.String())
	}
}

// order moves candidates under directories that already served a
// relative name to the front.
func (q *queue) order(cands []*url.URL, ref string) []*url.URL {
	var first, rest []*url.URL
	for _, c := range cands {
		if ref != "" && q.good[baseOf(c, ref)] {
			first = append(first, c)
		} else {
			rest = append(rest, c)
		}
	}
	return append(first, rest...)
}

// Private reports whether err is a refused request from a public page to
// a private address.
func Private(err error) bool { return errors.Is(err, errPrivate) }

// count writes n things, singular or plural.
func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return strconv.Itoa(n) + " " + thing + "s"
}

func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}
