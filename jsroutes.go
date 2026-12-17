// Package jsroutes finds the HTTP routes a web client's scripts request:
// the addresses they build by joining strings, the requests they send
// through fetch, XMLHttpRequest and HTTP clients with a base URL, and the
// endpoints of RTK Query, tRPC and GraphQL clients. ReadLoads finds the
// scripts a script loads.
//
// Routes are often split across names: a base URL in one variable and a
// path in another, possibly in an imported module. Scanning string
// literals alone misses such routes or reports their pieces as routes.
//
// The package reads scripts statically and never executes them. It
// follows the rules of JavaScript and of how bundlers emit modules, never
// assumptions about a particular application. A name stands for a value
// only when it is bound once and nothing can reassign it. Anything that
// cannot be determined is left out: a route is reported only when the
// code shows it, since a wrong route sends follow-up work nowhere. The one
// exception is a base the code reads only at run time - from window, from
// the page, from configuration - in front of a path it shows: such a
// route is reported apart, as what follows the base (Result.Partial).
package jsroutes

import (
	"context"
	"maps"
	"net/url"
	"path"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Limits on input and output.
const (
	MaxTokens = 4_000_000 // tokens read from one script
	MaxRoutes = 10000     // routes returned by Resolve
)

// Script is a script served to a client. URL identifies it and is also
// the address other scripts use to import it.
type Script struct {
	URL    string
	Source string
}

// Route is an HTTP route the scripts build.
// Path is absolute on the origin, relative to the page, or a full URL on
// another origin, with {x} for each unknown segment. Method is set when
// the code shows it: named in the request, the verb of the client method
// called, or what the call sends by default (fetch, $.ajax, EventSource
// and WebSocket a GET, sendBeacon a POST). From is the URL of the script
// the route was found in.
type Route struct {
	Path   string
	Method string
	From   string
	Query  []string // query parameter names the code sends, sorted
	Body   []string // body field names the code sends, sorted
}

// Relative resolves spec against the script at from the way a browser
// resolves an import: relative to the importing script, without the
// fragment. A from with no scheme or host is a file path: spec is joined
// as a path whatever characters it holds, and its query is dropped, so
// b.js imported from a.js is b.js, not /b.js. A spec that does not parse
// as a URL is returned unchanged.
func Relative(from, spec string) string {
	if !hasScheme.MatchString(from) && !strings.HasPrefix(from, "//") {
		// a file path: join as a path whatever characters it holds
		if hasScheme.MatchString(spec) || strings.HasPrefix(spec, "/") {
			s, _, _ := strings.Cut(spec, "#")
			return s
		}
		s, _, _ := strings.Cut(spec, "#")
		if s, _, _ = strings.Cut(s, "?"); s == "" {
			return from
		}
		return path.Join(path.Dir(from), s)
	}
	u, err := url.Parse(from)
	if err != nil {
		return spec
	}
	r, err := u.Parse(spec)
	if err != nil {
		return spec
	}
	r.Fragment = ""
	return r.String()
}

var hasScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// Result holds the routes the scripts build and their fragments.
// A fragment is a string or template, as the code writes it with {x} for
// each substitution, that went into a built route everywhere it appears,
// a client's base included: part of a route, not a route of its own,
// although a scan of literals alone would report it as one.
//
// Partial holds the routes the scripts send behind a base whose value is
// read only at run time - window.API_URL + "/tasks", a client created with
// a base from run-time configuration. Their Path is what follows the base,
// starting with a slash; the base is unknown, so Path is no address on the
// page's origin and is never in Routes. Each is sent with a method the code
// shows, and none is the end of a route in Routes with the same method.
type Result struct {
	Routes    []Route
	Fragments []string
	Partial   []Route
}

// Resolve returns the routes the scripts build. resolve maps an import to
// a module key: the address spec names, imported from the script at from.
// A nil resolve uses Relative, which is how a browser finds the module.
// Scripts are read in parallel, so resolve must be safe for concurrent
// use. Resolve stops when ctx is done and returns what it found so far.
func Resolve(ctx context.Context, scripts []Script, resolve func(from, spec string) string) Result {
	if resolve == nil {
		resolve = Relative
	}
	r := &resolver{ctx: ctx, units: map[string]*unit{}, dup: map[string]bool{}, memo: map[memoKey][]string{}, busy: map[memoKey]bool{}, filled: map[fillKey]int{}, cyclic: map[memoKey]bool{}, fed: map[*file]map[int]bool{}, sends: map[classKey]bool{}}
	var files []*file
	for _, f := range readAll(ctx, scripts, resolve) {
		if f != nil {
			r.register(f)
			files = append(files, f)
		}
	}
	r.files = files
	r.aliases()
	r.spread()
	return r.routes(files)
}

// readAll reads the scripts in parallel, up to GOMAXPROCS at a time. Each
// script is read independently, and the results keep the input order.
// A panic in any read is re-raised here, as if the reads were sequential.
func readAll(ctx context.Context, scripts []Script, resolve func(from, spec string) string) []*file {
	files := make([]*file, len(scripts))
	panics := make([]any, len(scripts))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(scripts)) {
		wg.Go(func() {
			for i := range next {
				func() {
					defer func() { panics[i] = recover() }()
					if ctx.Err() == nil {
						files[i] = read(ctx, scripts[i], resolve)
					}
				}()
			}
		})
	}
	for i := range scripts {
		next <- i
	}
	close(next)
	wg.Wait()
	for _, p := range panics {
		if p != nil {
			panic(p)
		}
	}
	return files
}

// read parses one script: its scopes, their declarations and bindings,
// its imports and exports, and the writes that can change its objects.
// It returns nil if ctx is done first.
func read(ctx context.Context, s Script, resolve func(from, spec string) string) *file {
	done := func() bool { return ctx.Err() != nil }
	f := newFile(s.URL, lexUntil(s.Source, MaxTokens, done))
	f.late = done
	if done() {
		return nil // a partly read file is dropped entirely
	}
	scopesOf(f, modulesOf(f))
	if done() {
		return nil
	}
	f.cls = classesOf(f)
	if done() {
		return nil
	}
	for k, u := range f.scopes {
		if k&255 == 255 && done() {
			return nil
		}
		u.declare()
		u.bound, u.imports, u.exports = map[string]int{}, map[string]imported{}, map[string]exported{}
	}
	f.require, f.requireUnit = runtimeRequire(f)
	for k, u := range f.scopes {
		if k&255 == 255 && done() {
			return nil
		}
		u.links(resolve) // resolve the modules each scope imports
	}
	if done() {
		return nil
	}
	writes(f)
	for k, u := range f.scopes {
		if k&255 == 255 && done() {
			return nil
		}
		u.settleNames()
		u.settle()
	}
	if ctx.Err() != nil {
		return nil
	}
	f.settled = true
	picks(f)
	escapes(ctx, f)
	if ctx.Err() != nil {
		return nil
	}
	aliasWrites(f)
	return f
}

// register indexes a file's modules by key. A key defined by two files is
// ambiguous and marked as a duplicate.
func (r *resolver) register(f *file) {
	for _, u := range append([]*unit{f.top}, f.mods...) {
		if _, seen := r.units[u.key]; seen {
			r.dup[u.key] = true
		}
		r.units[u.key] = u
	}
}

// aliases names each script module also as an import may write it with
// no extension - ./client for ./client.js, ./api for ./api/index.js - as
// bundlers and Node resolve it: a file before a directory's index. A key a
// script has is never replaced.
func (r *resolver) aliases() {
	exts := []string{".js", ".mjs", "/index.js", "/index.mjs"} // in the order they are tried
	type claim struct {
		u    *unit
		rank int
	}
	taken := map[string]claim{}
	for key, u := range r.units {
		for rank, ext := range exts {
			alias, ok := strings.CutSuffix(key, ext)
			if !ok || alias == "" || strings.HasSuffix(alias, "/") {
				continue
			}
			if c, seen := taken[alias]; !seen || rank < c.rank || rank == c.rank && key < c.u.key {
				taken[alias] = claim{u, rank}
			}
		}
	}
	for alias, c := range taken {
		if _, own := r.units[alias]; !own {
			r.units[alias] = c.u
		}
	}
}

// settle keeps a name's single value, or its object, only if the name is
// bound exactly once, now that imports count as bindings.
func (u *unit) settle() {
	for name := range u.names {
		if u.bound[name] != 1 {
			delete(u.names, name)
		}
	}
	for name := range u.objects {
		if u.bound[name] != 1 {
			delete(u.objects, name)
		}
	}
	for name, imp := range u.imports {
		if imp.ns {
			delete(u.names, name) // var r = require(123): r is the module, not the call's value
		}
	}
}

// spread marks an export as mutable, in the module that defines it, when
// an importer writes it or lets it escape.
func (r *resolver) spread() {
	for _, u := range r.units {
		for _, o := range u.outward {
			if r.over() {
				return
			}
			r.change(o, 0)
		}
	}
}

// usedAlone returns the definitions of names used other than to start or
// join a concatenation: passed to a call, assigned to a name, or put in
// an object. A literal assigned to such a name is a value in its own
// right.
func (r *resolver) usedAlone(files []*file) map[memoKey]bool {
	out := map[memoKey]bool{}
	for _, f := range files {
		for i, t := range f.ts {
			if r.ctx.Err() != nil {
				return out
			}
			prev, next := f.at(i-1), f.at(i+1)
			if t.k != kID || prev.p(".") || prev.p("?.") || prev.p("+") || next.p("+") || next.p("=") || next.p("=>") ||
				prev.k == kID && (declarators[prev.v] || prev.v == "import" || prev.v == "as") || next.id("as") ||
				inImportList(f, i) || inExportList(f, i) || clientBaseAt(f, i) {
				continue
			}
			if u := f.unitAt(i).owner(t.v); u != nil {
				out[r.definition(memoKey{u: u, name: t.v})] = true
			}
		}
	}
	return out
}

// clientBaseAt reports whether the name at i is assigned alone as a
// client's base: {baseURL: b} or x.defaults.baseURL = b.
func clientBaseAt(f *file, i int) bool {
	k := f.at(i - 2)
	alone := f.at(i+1).p(",") || f.at(i+1).p("}") || f.at(i+1).p(";") || f.at(i+1).p(")")
	return alone && (f.at(i-1).p(":") || f.at(i-1).p("=")) && (k.k == kID || k.k == kStr) && baseKeys[k.v]
}

// definition returns where a name gets its value, following imports and
// re-exports to the name bound in the exporting module.
func (r *resolver) definition(k memoKey) memoKey {
	if k.u == nil {
		return k
	}
	imp, ok := k.u.imports[k.name]
	if !ok || imp.ns {
		return k
	}
	mod, name := imp.mod, imp.name
	for range maxDepth {
		m, ok := r.units[mod]
		if !ok {
			return k
		}
		e, ok := m.exports[name]
		if !ok {
			return k
		}
		if e.mod != "" {
			mod, name = e.mod, e.name
			continue
		}
		if e.isValue {
			return k // exported as an expression: no name holds it
		}
		if imp, ok := m.imports[e.local]; ok && !imp.ns {
			mod, name = imp.mod, imp.name
			continue
		}
		return memoKey{u: m, name: e.local}
	}
	return k
}

// change marks an export as mutable, following re-exports and names the
// module imports and exports again. An export changes when it is written,
// or when it escapes and the escaped value can reach one of its objects;
// a name bound to a primitive, such as a string, cannot change by
// escaping. An escaped namespace exposes every name it exports.
func (r *resolver) change(o outward, depth int) {
	if r.over() {
		return
	}
	for range maxDepth {
		m, ok := r.units[o.mod]
		if !ok || depth > maxDepth {
			return
		}
		if o.name == "" {
			for _, name := range sortedKeys(m.exports) {
				r.change(outward{mod: o.mod, name: name, known: o.known, given: o.given}, depth+1)
			}
			return
		}
		e, ok := m.exports[o.name]
		if !ok {
			return
		}
		if e.mod != "" {
			o.mod, o.name = e.mod, e.name
			continue
		}
		if e.isValue {
			return // an expression, not a binding: nothing can reassign it
		}
		if imp, ok := m.imports[e.local]; ok {
			// re-exported import: the change belongs to the source module
			o = outwardOf(imp, o.path, o.known, o.given)
			continue
		}
		if o.given {
			if _, value := m.names[e.local]; value {
				return
			}
			if obj, isObject := m.objects[e.local]; isObject && !reaches(obj, o.path, o.known) {
				return
			}
		}
		m.mutable[e.local] = true
		if m.importers == nil {
			m.importers = map[string]bool{}
		}
		m.importers[e.local] = true
		return
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := slices.Collect(maps.Keys(m))
	slices.Sort(keys)
	return keys
}

// routeKey identifies a route: one entry per path and method.
type routeKey struct{ path, method string }

// seen records a found route: the script it came from, whether a request
// is sent to it directly, and the names it is the value of.
type seen struct {
	from        string
	sent        bool
	defs        []memoKey
	bases       []string // clients whose base, written here, the route is
	query, body names
}

// scan holds the state of one pass over every concatenation in the files.
type scan struct {
	partials             int                        // entries of found behind a base read at run time
	baseExprs            map[*file]map[int][]string // where clients' bases are written as expressions
	r                    *resolver
	found                map[routeKey]*seen
	order                []routeKey
	bases                map[memoKey]bool
	filled               map[*file]map[int]bool
	routed               map[*file]map[int]bool // the requests a wrapper's calls built a route of
	routedFns            map[*unit]bool         // the functions with such a request, worked out once
	paramUses            map[useKey]paramUse    // what each name in them comes to
	fed                  map[*unit][]span       // and what their requests send
	consumed, standalone map[string]int
	literalDefs          map[memoKey][]string // names assigned a lone literal, and those literals
	files                []*file
	asked                map[string]bool // clients called with no path: their base is itself a route
}

// routes reads every concatenation in the files, and every name passed
// alone to a request, for the routes they build. A concatenation assigned
// to a name is a base, not a route, where that name starts another
// concatenation, unless a request is also sent to it directly. Likewise
// this.host + "/x" in a service makes this.host a base.
func (r *resolver) routes(files []*file) Result {
	sc := &scan{
		r: r, found: map[routeKey]*seen{}, bases: map[memoKey]bool{}, filled: map[*file]map[int]bool{},
		consumed: map[string]int{}, standalone: map[string]int{}, literalDefs: map[memoKey][]string{}, files: files,
		paramUses: map[useKey]paramUse{}, fed: map[*unit][]span{},
		asked: map[string]bool{},
	}
	for _, f := range files {
		sc.filled[f] = map[int]bool{}
	}
	r.written, r.used, r.ownBases = map[string][]baseForm{}, map[string]bool{}, map[objectPos]ownBase{}
	r.thisSet = map[string]bool{}
	r.clients = r.clientsOf(files)
	r.rewrite = r.rewriteOf(files)
	sc.baseExprs = map[*file]map[int][]string{}
	for key, ws := range r.written {
		for _, w := range ws {
			if w.expr != nil {
				if sc.baseExprs[w.expr] == nil {
					sc.baseExprs[w.expr] = map[int][]string{}
				}
				sc.baseExprs[w.expr][w.lo] = append(sc.baseExprs[w.expr][w.lo], key)
			}
		}
	}
	sc.routed = map[*file]map[int]bool{}
	r.wrappers(files, func(f *file, at int, path, method string, query []string) {
		if e := sc.add(f, path, method); e != nil {
			e.sent = true
			e.query = e.query.add(query)
			if sc.routed[f] == nil {
				sc.routed[f] = map[int]bool{}
			}
			sc.routed[f][at] = true
		}
	}, sc.filled)
	sc.apis(files)
	r.scanning = true
	for _, f := range files {
		for i := 0; i < len(f.ts) && r.ctx.Err() == nil; {
			i = sc.at(f, i)
		}
		sc.bare(f)
	}
	return sc.result()
}

// bare records requests made through a client with no path, such as
// users.get() or api(), which go to the client's base.
func (sc *scan) bare(f *file) {
	r := sc.r
	if len(r.clients) == 0 {
		return
	}
	for i := 1; i+2 < len(f.ts); i++ {
		if !f.ts[i].p("(") || !f.ts[i+1].p(")") || f.ts[i-1].k != kID {
			continue
		}
		var names []string
		var start int
		method := "GET"
		switch prev := f.at(i - 2); {
		case prev.p(".") && methods[f.ts[i-1].v] != "":
			names, start = pathBefore(f, i-3)
			method = methods[f.ts[i-1].v]
		case !prev.p(".") && !prev.p("?.") && !prev.id("new") && !prev.id("function") && !notNames[f.ts[i-1].v]:
			names, start = pathBefore(f, i-1)
		}
		if names == nil {
			continue
		}
		key := r.clientKeyOf(f.unitAt(i), names, start)
		for _, b := range r.clients[key] {
			if p := shape(b); p != "" {
				if e := sc.add(f, p, method); e != nil {
					e.sent = true
					sc.asked[key] = true
				}
			}
		}
	}
}

// add records a route once and returns its entry, or nil after MaxRoutes
// of its kind: routes, and those behind a base read at run time.
func (sc *scan) add(f *file, path, method string) *seen {
	k := routeKey{path, method}
	e, ok := sc.found[k]
	if !ok {
		// routes behind a base read at run time are counted apart, so that
		// a flood of them never crowds out a route whose base is known
		partial := strings.HasPrefix(path, runtimeBase)
		if partial && sc.partials >= MaxRoutes || !partial && len(sc.found)-sc.partials >= MaxRoutes {
			return nil
		}
		if partial {
			sc.partials++
		}
		e = &seen{from: f.key}
		sc.found[k] = e
		sc.order = append(sc.order, k)
	}
	return e
}

// at reads the concatenation starting at i and returns where to continue.
func (sc *scan) at(f *file, i int) int {
	r := sc.r
	if prev := f.at(i - 1); i > 0 && (prev.p(".") || prev.p("?.") || prev.p("+")) {
		countLiteral(f.ts[i], sc.standalone)
		return i + 1
	}
	if first, end, ok := operand(f, i, len(f.ts), 0); ok && !f.at(end).p("+") && !f.at(i-1).p("(") &&
		(first.k == 'l' || first.k == 'r' || first.k == 's') {
		// a single operand that is not sent builds nothing; most tokens are
		// like this, so skip building a chain for them
		if _, sink := r.sinkAt(f, i, end); !sink {
			sc.alone(f, f.unitAt(i), i, end)
			return i + 1
		}
	}
	nodes, end := chain(f, i, len(f.ts))
	u := f.unitAt(i)
	method, sink, client, base := r.request(f, u, i, end, nodes != nil)
	if next, ok := sc.fedPieces(f, u, i, end, nodes); ok {
		return next
	}

	switch r.handedTo(f, i, sink) {
	case handedPrefixer:
		// {url, method} passed to a function that puts something in front
		// of an object's url before it sends it: whatever this object
		// says, the address sent is not it
		countLiterals(nodes, sc.standalone)
		return i + 1
	case handedWrapper:
		// {url, method} passed to a function defined in the scripts: that
		// function's own request is read, with its base
		sink, method = false, ""
	}
	if !sink && nodes != nil && notAddress(f, i, end) {
		countLiterals(nodes, sc.standalone)
		return i + 1
	}
	base = r.runtimeBased(u, f, i, end, sink && nodes != nil, base)
	if sink && base == nil && nodes != nil && (r.unread(f, i) || r.ownBaseUnread(u, f, i, end)) {
		// sent through a client set up in a form this package does not read:
		// its base is unknown, and the route without it would be wrong
		countLiterals(nodes, sc.standalone)
		return i + 1
	}
	if !sc.worthReading(f, i, nodes, sink, base != nil) {
		if len(nodes) == 1 {
			sc.alone(f, u, i, end)
		} else {
			countLiteral(f.ts[i], sc.standalone)
		}
		return i + 1
	}
	if sc.filled[f][i] {
		// filled in from the calls of its enclosing function, which built
		// routes of it: its leading name is a base and its literals pieces
		sc.base(u, nodes, i)
		sc.nested(f, i, end)
		if sc.routed[f][i] {
			countLiterals(nodes, sc.consumed)
		}
		return max(end, i+1)
	}
	vals, used := r.sentValues(f, u, i, nodes, client, base, sink)
	if next, ok := sc.noRoute(f, u, i, end, nodes, vals, sink, base != nil); ok {
		return next
	}
	if vals == nil || used == 0 && !sc.sentAsWritten(f, i, nodes, vals, sink) {
		// nothing built, unless a request is sent to the value as written, in
		// full or with unknown parts
		countLiterals(nodes, sc.standalone)
		return i + 1 // its tokens are read in turn
	}
	if !sc.keep(f, u, i, end, vals, method, sink) {
		countLiterals(nodes, sc.standalone)
		return i + 1 // no route: its tokens are read in turn
	}
	sc.base(u, nodes, i)
	sc.countKept(nodes, used, vals)
	sc.nested(f, i, end)
	return max(end, i+1)
}

// countKept counts the literals of a value kept as a route: a value sent
// as written stands for itself, and the pieces of one built - of names,
// or of unknown parts it is sent with - are pieces of it. A route behind a
// base read at run time is no address its pieces are part of: a path
// written whole in it is still printed as one.
func (sc *scan) countKept(nodes []node, used int, vals []string) {
	if used == 0 && len(nodes) == 1 || slices.ContainsFunc(vals, func(v string) bool { return strings.HasPrefix(v, runtimeBase) }) {
		countLiterals(nodes, sc.standalone)
		return
	}
	countLiterals(nodes, sc.consumed)
}

// fedPieces reads a call's argument, built of pieces, that filled the
// routes a function of the scripts sends: read there, with that
// function's base, its leading name is a base and its literals pieces.
func (sc *scan) fedPieces(f *file, u *unit, i, end int, nodes []node) (int, bool) {
	if !sc.r.fed[f][i] || len(nodes) < 2 {
		return 0, false
	}
	sc.base(u, nodes, i)
	countLiterals(nodes, sc.consumed)
	sc.nested(f, i, end)
	return max(end, i+1), true
}

// noRoute reads what is no route of its own, returning where to go on:
// a value of a function's own parameters, in a function whose requests
// its calls filled with routes, is a piece of those, its leading name a
// base as it is there (an expression or a group is read as before: what
// it holds may be a request of its own); a value no statement uses, or a
// link to part of a document, is nothing a request sends - a fragment
// never reaches a server - and neither is a relative value handed to a
// call that sends nothing: an action's type, a storage key, a message.
func (sc *scan) noRoute(f *file, u *unit, i, end int, nodes []node, vals []string, sink, based bool) (int, bool) {
	if fn := sc.callsRouted(u); plain(nodes) && fn != nil && sc.feeds(f, fn, i, end) && sc.usesParam(nodes, u, fn) {
		sc.base(u, nodes, i)
		countLiterals(nodes, sc.consumed)
		return max(end, i+1), true
	}
	if !sink && writtenToMember(f, i) && linksFragment(vals) {
		// an error's link to its documentation: the leading name stays
		// the base it is elsewhere
		sc.base(u, nodes, i)
		countLiterals(nodes, sc.consumed)
		return i + 1, true
	}
	if !sink && (discarded(f, i, end) || !based && relative(vals) && argument(f, i, end)) {
		countLiterals(nodes, sc.standalone)
		return i + 1, true
	}
	return 0, false
}

// writtenToMember reports whether the expression at i is the value an
// assignment writes to a member: x.y = value.
func writtenToMember(f *file, i int) bool {
	return f.at(i-1).p("=") && f.at(i-2).k == kID && (f.at(i-3).p(".") || f.at(i-3).p("?."))
}

// feeds reports whether i..end lies in what one of fn's filled requests
// sends: its address, or the value of a name the address reads, bound once
// in fn, and so on. A value fn builds and returns, or opens, beside its
// request is not part of it.
func (sc *scan) feeds(f *file, fn *unit, i, end int) bool {
	spans, ok := sc.fed[fn]
	if !ok {
		spans = sc.fedBy(f, fn)
		sc.fed[fn] = spans
	}
	for _, s := range spans {
		if s.lo <= i && end <= s.hi {
			return true
		}
	}
	return false
}

// fedBy returns the spans fn's filled requests send: each address, and the
// value of each name they read through, transitively, each once.
func (sc *scan) fedBy(f *file, fn *unit) []span {
	var spans []span
	seen := map[useKey]bool{}
	var read func(at *unit, ts []tok)
	read = func(at *unit, ts []tok) {
		for _, t := range ts {
			switch t.k {
			case kTpl:
				for _, p := range t.parts() {
					if p.expr {
						read(at, lex(p.s, exprTokens))
					}
				}
			case kID:
				o := at.owner(t.v)
				k := useKey{fn, o, t.v}
				if o == nil || !fn.holds(o) || seen[k] || o.bound[t.v] != 1 || sc.r.over() {
					continue
				}
				seen[k] = true
				if v, ok := o.tally.value[t.v]; ok {
					spans = append(spans, v)
					read(o, f.ts[v.lo:v.hi])
				}
			case kStr, kNum, kRe, kP, kNone: // nothing that names a value
			}
		}
	}
	for _, pos := range slices.Sorted(maps.Keys(sc.routed[f])) {
		if pos < fn.lo || pos >= fn.hi {
			continue
		}
		hi := len(f.ts)
		if e := int(f.encl[pos]); e >= 0 {
			hi = f.closing(e)
		}
		a := span{pos, exprEnd2(f, pos, hi)}
		spans = append(spans, a)
		read(f.unitAt(pos), f.ts[a.lo:a.hi])
	}
	return spans
}

// discarded reports whether the expression at i..end is a statement of its
// own, whose value nothing uses.
func discarded(f *file, i, end int) bool {
	prev := f.at(i - 1)
	return (i == 0 || prev.p(";") || prev.p("{") || prev.p("}")) && (f.at(end).p(";") || f.at(end).p("}")) &&
		(!prev.p("{") || block(f, i-1))
}

// linksFragment reports whether a value names a fragment of a document:
// "#" and a name, which a page links to and no request sends.
func linksFragment(vals []string) bool {
	for _, v := range vals {
		if k := strings.IndexByte(v, '#'); k >= 0 && k+1 < len(v) && (v[k+1] >= 'a' && v[k+1] <= 'z' || v[k+1] >= 'A' && v[k+1] <= 'Z') {
			return true
		}
	}
	return false
}

// plain reports whether a value is only templates, strings and names
// joined.
func plain(nodes []node) bool {
	return !slices.ContainsFunc(nodes, func(n node) bool { return n.k == 'x' || n.k == 'g' })
}

// usesParam reports whether an expression read in scope at uses one of
// fn's parameters, itself or through names bound once, in fn or a block
// in it, to values that do. What a binding comes to is worked out once,
// so the work is linear in the size of the function whatever its names
// refer to.
func (sc *scan) usesParam(nodes []node, at, fn *unit) bool {
	for _, n := range nodes {
		switch n.k {
		case 'r':
			if sc.uses(fn, at, n.names[0]) {
				return true
			}
		case 'g':
			if sc.usesParam(n.group, at, fn) {
				return true
			}
		case 'x':
			if sc.toksUse(fn, at, n.f.ts[n.lo:n.hi]) {
				return true
			}
		case 't':
			for _, p := range n.parts {
				if p.expr && sc.toksUse(fn, at, lex(p.s, exprTokens)) {
					return true
				}
			}
		}
	}
	return false
}

// paramUse is what a name bound in a function comes to: being worked out,
// using none of its parameters, or using one.
type paramUse int8

const (
	useUnknown paramUse = iota
	useVisiting
	useNone
	useParam
)

type useKey struct {
	fn, owner *unit
	name      string
}

// uses reports whether name, read in scope at, is a parameter of fn or a
// name fn (or a block in it) binds once to an expression using one.
func (sc *scan) uses(fn, at *unit, name string) bool {
	o := at.owner(name)
	if o == nil || !fn.holds(o) {
		return false
	}
	if o == fn && slices.Contains(fn.params, name) {
		return true
	}
	k := useKey{fn, o, name}
	switch sc.paramUses[k] {
	case useParam:
		return true
	case useNone, useVisiting: // a name met again on its own way is no use
		return false
	case useUnknown:
	}
	s, ok := o.tally.value[name]
	if !ok || o.bound[name] != 1 || sc.r.over() {
		sc.paramUses[k] = useNone
		return false
	}
	sc.paramUses[k] = useVisiting
	got := sc.toksUse(fn, o, fn.f.ts[s.lo:s.hi])
	sc.paramUses[k] = useNone
	if got {
		sc.paramUses[k] = useParam
	}
	return got
}

func (sc *scan) toksUse(fn, at *unit, ts []tok) bool {
	for _, t := range ts {
		if t.k == kID && sc.uses(fn, at, t.v) {
			return true
		}
		if t.k == kTpl {
			for _, p := range t.parts() {
				if p.expr && sc.toksUse(fn, at, lex(p.s, exprTokens)) {
					return true
				}
			}
		}
	}
	return false
}

// callsRouted returns the function around u when a request in it was
// filled from its calls with a route, or nil.
func (sc *scan) callsRouted(u *unit) *unit {
	for u != nil && !u.fn {
		u = u.parent
	}
	if u == nil {
		return nil
	}
	if sc.routedFns == nil {
		sc.routedFns = map[*unit]bool{}
		for g, at := range sc.routed {
			for pos := range at {
				for w := g.unitAt(pos); w != nil; w = w.parent {
					if w.fn {
						sc.routedFns[w] = true
						break
					}
				}
			}
		}
	}
	if sc.routedFns[u] {
		return u
	}
	return nil
}

// nested counts the string literals inside calls and brackets within
// i..end as standalone, and the caller then skips the expression: the
// argument of encodeURIComponent("/users") is not part of the route
// around it.
func (sc *scan) nested(f *file, i, end int) {
	for j := i + 1; j < end; j++ {
		if f.ts[j].k == kStr && f.encl[j] != f.encl[i] {
			countLiteral(f.ts[j], sc.standalone)
		}
	}
}

// builtins are standard objects whose get, put, delete and similar
// methods store data rather than send requests.
var builtins = map[string]bool{
	"Map": true, "Set": true, "WeakMap": true, "WeakSet": true, "URLSearchParams": true,
	"FormData": true, "Headers": true, "Array": true, "Object": true,
}

// collection reports whether the method receiver ending at end is one of
// builtins: constructed in place with new, a name bound once to one, or a
// URL's searchParams.
func collection(f *file, end int) bool {
	if t := f.at(end); t.p(")") {
		open := int(f.pair[end])
		return open > 1 && f.at(open-2).id("new") && builtins[f.at(open-1).v]
	}
	names, start := pathBefore(f, end)
	switch {
	case len(names) == 0:
		return false
	case names[len(names)-1] == "searchParams":
		return true
	case len(names) > 1:
		return false
	}
	o := f.unitAt(start).owner(names[0])
	if o == nil || o.tally.given[names[0]]+o.tally.plain[names[0]] != 1 {
		return false
	}
	v, ok := o.tally.value[names[0]]
	return ok && f.at(v.lo).id("new") && builtins[f.at(v.lo+1).v]
}

// calledMethod returns the method of a client called directly with a path
// ending at end: what its options name, GET when they name none or there
// are none, or the verb of a chained call such as api(path).post().
func calledMethod(f *file, end int) string {
	if f.at(end).p(",") {
		m, _ := option(f, end, "method")
		return m // GET if the options omit it; "" if it is not a literal
	}
	if f.at(end).p(")") && f.at(end+1).p(".") && f.at(end+3).p("(") {
		if m, ok := methods[f.at(end+2).v]; ok && f.at(end+2).k == kID {
			return m
		}
	}
	return "GET"
}

// addressed reports whether every value is a complete address: a
// root-relative path or a full URL. A relative value is a route only when
// joined to a base.
func addressed(vals []string) bool {
	for _, v := range vals {
		if !strings.HasPrefix(v, "/") && !hostPart.MatchString(v) && !strings.Contains(v, pageHost) {
			return false
		}
	}
	return len(vals) > 0
}

// worthReading reports whether the expression at i is worth evaluating:
// it builds a value; a single operand is sent (a name, a call, a full URL,
// or a value through a client or URL rewriting); or a request is sent to
// a value of several operands.
func (sc *scan) worthReading(f *file, i int, nodes []node, sink, client bool) bool {
	if builds(nodes) || sink && len(nodes) > 1 {
		return true
	}
	r := sc.r
	if !sink || len(nodes) != 1 {
		return false
	}
	switch nodes[0].k {
	case 'r', 's', 'g', 'c', 'l':
		return true
	}
	return client || r.rewrite != nil && len(r.rewritten(f, i, []string{"/", "x"})) > 0
}

// values evaluates the expression at i, applying a client's base or the
// scripts' URL rewriting. It returns the values and how many names went
// into them.
func (r *resolver) values(f *file, u *unit, i int, nodes []node, client string, base []string) ([]string, int) {
	vals, used := r.evaluate(u, nodes, i, 0, false)
	if vals != nil && base != nil {
		var routed bool
		vals, routed = joinBase(base, vals)
		used++ // the client's base counts as a name used
		if routed {
			r.used[client] = true
		}
	} else if w := r.rewritten(f, i, vals); vals != nil && base == nil && w != nil && !r.dropsLead(u, nodes, i) {
		vals, used = w, used+1
	}
	return vals, used
}

// dropsLead reports whether evaluating nodes drops their first, unknown,
// operand: what the value starts with is then unknown, and may be a full
// URL that no rewriting touches.
func (r *resolver) dropsLead(u *unit, nodes []node, at int) bool {
	if len(nodes) < 2 || nodes[0].k == 'l' || nodes[0].k == 't' {
		return false
	}
	v, _ := r.value(u, nodes[0], at, 0)
	return v == nil
}

// sentAsWritten reports whether a request at i is sent to vals as written.
// vals must start with a literal or template, not after a dropped unknown
// base, and be complete addresses. The call must not be to a function the
// scripts define, whose own request is read with its base, and the
// scripts' URL rewriting, if any, must pass the values.
func (sc *scan) sentAsWritten(f *file, i int, nodes []node, vals []string, sink bool) bool {
	r := sc.r
	return sink && (nodes[0].k == 'l' || nodes[0].k == 't') && addressed(vals) && !r.callsKnown(r.fns, f, i) &&
		(!r.rewriting || r.passes(vals))
}

// alone records a single operand at i..end that builds nothing: the
// standalone literal and, where it is assigned, the name it gives a value.
func (sc *scan) alone(f *file, u *unit, i, end int) {
	if t := f.ts[i]; t.k == kStr {
		if strings.Contains(t.v, "<form") || strings.Contains(t.v, "<FORM") {
			sc.htmlForms(f, t.v)
		}
		if t.v == "action" {
			sc.formArray(f, i)
		}
	}
	if s, ok := literalKey(f.ts[i]); ok && end == exprEnd2(f, i, len(f.ts)) {
		if def, isDef := defined(f, u, i); isDef {
			sc.literalDefs[def] = append(sc.literalDefs[def], s)
		}
	}
	countLiteral(f.ts[i], sc.standalone)
}

// request describes what the expression at i..end is passed to: the
// method of the request it addresses, whether it is a request address at
// all, and the client it goes through (key and base) or the base set in
// the request's options.
func (r *resolver) request(f *file, u *unit, i, end int, value bool) (method string, sink bool, client string, base []string) {
	method, sink = r.sinkAt(f, i, end)
	if !value {
		return method, sink, "", nil
	}
	if !sink && f.at(i-1).p("(") && f.at(i-2).k == kID && !f.at(i-3).p(".") {
		if c, b := r.baseAt(r.clients, f, u, i); b != nil {
			return calledMethod(f, end), true, c, b
		}
		if fetchParam(f.unitAt(i-2), f.at(i-2).v) {
			return fetchMethod(f, end), true, "", nil
		}
	}
	if !sink {
		return method, sink, "", nil
	}
	if own, found := r.optionBase(u, f, i, end); found {
		// request(path, {baseURL}): the request's own base wins, and one
		// that cannot be read leaves the route unknown
		return method, sink, "", own
	}
	if client, base = r.baseAt(r.clients, f, u, i); base == nil {
		if made, found := r.madeAt(u, f, i); found {
			return method, sink, "", made // x.create({baseURL}).get(path)
		}
	}
	return method, sink, client, base
}

// keep records the routes built by the concatenation at i, whether sent
// or assigned to a name. It reports whether any value was a route.
func (sc *scan) keep(f *file, u *unit, i, end int, vals []string, method string, sink bool) bool {
	def, isDef := defined(f, u, i)
	var query, body []string
	if sink {
		query, body = params(f, i, end, method)
	}
	kept := false
	for _, v := range vals {
		p := shape(v)
		if p == "" {
			continue
		}
		kept = true
		e := sc.add(f, p, method)
		switch {
		case e == nil:
			continue
		case isDef && !sink:
			e.defs = append(e.defs, def)
		case !sink && len(sc.baseExprs[f][i]) > 0:
			e.bases = append(e.bases, sc.baseExprs[f][i]...)
		default:
			e.sent = true
		}
		e.query = e.query.add(queryNames(v)).add(query)
		e.body = e.body.add(body)
	}
	return kept
}

// base marks the name a concatenation starts with as a base when
// something follows it.
func (sc *scan) base(u *unit, nodes []node, i int) {
	if b, ok := leading(u, nodes, i); ok && more(nodes) {
		sc.bases[b] = true
	}
}

// result returns the routes and fragments found. It drops a route that is
// only a base's value, and a route without a method when the same path is
// known with one.
func (sc *scan) result() Result {
	var res Result
	standalone := sc.usedBases()
	kept := map[string]bool{} // paths kept with a method
	var routes, partial []Route
	for _, k := range sc.order {
		e := sc.found[k]
		if rest, ok := strings.CutPrefix(k.path, runtimeBase); ok {
			// behind a base read at run time: only what is sent, which has a
			// method - a value merely assigned is no request
			if k.method != "" {
				partial = append(partial, Route{Path: rest, Method: k.method, From: e.from, Query: e.query.sorted(), Body: e.body.sorted()})
			}
			continue
		}
		if !e.sent && len(e.defs)+len(e.bases) > 0 && allBases(e.defs, sc.bases) && sc.allUsed(e.bases) {
			continue
		}
		routes = append(routes, Route{Path: k.path, Method: k.method, From: e.from, Query: e.query.sorted(), Body: e.body.sorted()})
		if k.method != "" {
			kept[k.path] = true
		}
	}
	// a route without a method stands for any, so it adds nothing where a
	// method is known
	for _, rt := range routes {
		if rt.Method == "" && kept[rt.Path] {
			continue
		}
		res.Routes = append(res.Routes, rt)
	}
	res.Partial = known(partial, res.Routes)
	bases := map[memoKey]bool{}
	for k := range sc.bases {
		bases[sc.r.definition(k)] = true
	}
	alone := sc.r.usedAlone(sc.files)
	for def, lits := range sc.literalDefs {
		if bases[def] && !alone[def] {
			for _, s := range lits {
				standalone[s]--
				sc.consumed[s]++
			}
		}
	}
	items := collections(res.Routes)
	for s := range sc.consumed {
		if standalone[s] <= 0 && !marked(s) && !items[s] {
			res.Fragments = append(res.Fragments, s)
		}
	}
	sort.Strings(res.Fragments)
	return res
}

// sentValues is values, without those behind a base read at run time
// where the request is sent by a call not known to send requests -
// x.get(key) of a cache, a form, a store: such a value is no route of it.
func (r *resolver) sentValues(f *file, u *unit, i int, nodes []node, client string, base []string, sink bool) ([]string, int) {
	vals, used := r.values(f, u, i, nodes, client, base)
	if sink && !r.knownSender(f, i) {
		vals = settled(vals)
	}
	return vals, used
}

// runtimeBased returns base, or, for a request sent through a client whose
// base is read at run time and given none here, that base.
func (r *resolver) runtimeBased(u *unit, f *file, i, end int, sink bool, base []string) []string {
	if sink && base == nil && r.runtimeClient(u, f, i, end) {
		return runtimeBases
	}
	return base
}

// settled returns vals without those behind a base read at run time, or
// nil if none is left.
func settled(vals []string) []string {
	var out []string
	for _, v := range vals {
		if !strings.HasPrefix(v, runtimeBase) {
			out = append(out, v)
		}
	}
	return out
}

// known drops the partial routes a route of routes with the same method
// ends with: the same request, its base read where the code shows it.
// The partial paths are indexed and each route's ends looked up in place,
// at every slash, so the check is linear in the length of the routes and
// copies none of them.
func known(partial, routes []Route) []Route {
	if len(partial) == 0 {
		return nil
	}
	paths := map[string]map[string]bool{} // by method
	for _, p := range partial {
		if paths[p.Method] == nil {
			paths[p.Method] = map[string]bool{}
		}
		paths[p.Method][p.Path] = false
	}
	for _, rt := range routes {
		m := paths[rt.Method]
		if m == nil {
			continue
		}
		for i := range len(rt.Path) {
			if rt.Path[i] == '/' {
				if _, ok := m[rt.Path[i:]]; ok {
					m[rt.Path[i:]] = true
				}
			}
		}
	}
	var out []Route
	for _, p := range partial {
		if !paths[p.Method][p.Path] {
			out = append(out, p)
		}
	}
	return out
}

// collections returns the paths that routes address an item of: a path
// a route continues with a part the call fills and then a part of its own
// - /books of /books/{x}/file. An API serves the collection at that path
// too, so a path written whole that went only into such routes is still a
// path of its own, not a fragment: /books, unlike the /api of a helper's
// `${base}/${path}`, whose filled part is the rest of any path.
func collections(routes []Route) map[string]bool {
	out := map[string]bool{}
	for _, rt := range routes {
		p := rt.Path
		if m := hostPart.FindStringSubmatch(p); m != nil {
			p = m[2]
		}
		for k := 0; ; {
			i := strings.Index(p[k:], "/{x}/")
			if i < 0 {
				break
			}
			i += k
			if rest := p[i+len("/{x}/"):]; i > 0 && rest != "" && !strings.HasPrefix(rest, "{x}") {
				out[p[:i]] = true
			}
			k = i + 1
		}
	}
	return out
}

// marked reports whether s holds a control byte: the marks evaluation
// uses for what it cannot write (the page's host, an unknown value) are
// no text a script wrote, and neither is a fragment built around one.
func marked(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func countLiterals(nodes []node, into map[string]int) {
	for _, n := range nodes {
		if s, ok := literalOf(n); ok {
			into[s]++
		} else if n.k == 't' {
			into[templateKey(n.parts)]++
		}
	}
}

// more reports whether anything follows a concatenation's first operand:
// another operand or more of its template.
func more(nodes []node) bool {
	return len(nodes) > 1 || nodes[0].k == 't' && len(nodes[0].parts) > 2
}

// usedBases marks how each used client's base is written: a name as a
// base, a literal as part of the routes the base starts rather than one of
// its own. It returns the standalone counts that leaves.
func (sc *scan) usedBases() map[string]int {
	standalone := maps.Clone(sc.standalone)
	for key := range sc.r.used {
		if sc.asked[key] {
			continue // the base is requested itself: a route, not part of one
		}
		for _, w := range sc.r.written[key] {
			switch {
			case w.isName:
				sc.bases[w.name] = true
			case w.expr == nil || w.literal != "":
				standalone[w.literal]--
				sc.consumed[w.literal]++
			}
		}
	}
	return standalone
}

// allUsed reports whether every client is one a request went through,
// and none is requested itself.
func (sc *scan) allUsed(keys []string) bool {
	for _, k := range keys {
		if !sc.r.used[k] || sc.asked[k] {
			return false
		}
	}
	return true
}

func allBases(defs []memoKey, bases map[memoKey]bool) bool {
	for _, d := range defs {
		if !bases[d] {
			return false
		}
	}
	return true
}

// defined returns the name the concatenation at i is assigned to: name =,
// a class field =, or this.name =.
func defined(f *file, u *unit, i int) (memoKey, bool) {
	if !f.at(i-1).p("=") || f.at(i-2).k != kID {
		return memoKey{}, false
	}
	name := f.at(i - 2).v
	if f.at(i-3).p(".") && f.at(i-4).id("this") || classField(f, i-2) {
		if c := u.classAt(i); c != nil {
			return memoKey{name: name, at: c.lo, f: f}, true
		}
		return memoKey{}, false
	}
	if f.at(i-3).p(".") || f.at(i-3).p("?.") {
		return memoKey{}, false
	}
	if o := f.unitAt(i - 2).owner(name); o != nil {
		return memoKey{u: o, name: name}, true
	}
	return memoKey{}, false
}

// leading returns the name a concatenation starts with: a name or
// this.name, alone or as a template's first expression.
func leading(u *unit, nodes []node, at int) (memoKey, bool) {
	n := nodes[0]
	for n.k == 'g' && len(n.group) > 0 {
		n = n.group[0]
	}
	if n.k == 't' && len(n.parts) > 1 && n.parts[0].s == "" && n.parts[1].expr {
		sub := newFile("", lex(n.parts[1].s, exprTokens))
		inner, end := chain(sub, 0, len(sub.ts))
		if len(inner) != 1 || end != len(sub.ts) {
			return memoKey{}, false
		}
		n = inner[0]
	}
	switch {
	case n.k == 'r' && len(n.names) == 1:
		if o := u.owner(n.names[0]); o != nil {
			return memoKey{u: o, name: n.names[0]}, true
		}
	case n.k == 's' && len(n.names) == 1:
		if c := u.classAt(at); c != nil {
			return memoKey{name: n.names[0], at: c.lo, f: u.f}, true
		}
	}
	return memoKey{}, false
}

// builds reports whether a concatenation can build a route: at least two
// operands, or a template, with a name among them.
func builds(nodes []node) bool {
	if len(nodes) == 1 && nodes[0].k == 'g' {
		return builds(nodes[0].group) // (a + b) builds; (b) is b
	}
	if nodes == nil || len(nodes) < 2 && nodes[0].k != 't' && nodes[0].k != 'x' {
		return false // a template or a concat() builds on its own
	}
	for _, n := range nodes {
		if n.k == 'r' || n.k == 's' || n.k == 't' || n.k == 'g' || n.k == 'x' {
			return true
		}
	}
	return false
}

func literalOf(n node) (string, bool) {
	switch {
	case n.k == 'l':
		return n.s, true
	case n.k == 't' && len(n.parts) == 1:
		return n.parts[0].s, true
	}
	return "", false
}

func countLiteral(t tok, standalone map[string]int) {
	if s, ok := literalKey(t); ok {
		standalone[s]++
	}
}

// literalKey returns a string or template token as a scan of literals
// writes it, with {x} for each template expression.
func literalKey(t tok) (string, bool) {
	if t.k == kStr {
		return t.v, true
	}
	if t.k == kTpl {
		return templateKey(t.parts()), true
	}
	return "", false
}

func templateKey(parts []part) string {
	var b strings.Builder
	for _, p := range parts {
		if p.expr {
			b.WriteString("{x}")
		} else {
			b.WriteString(p.s)
		}
	}
	return b.String()
}

var (
	segment      = regexp.MustCompile(`^[A-Za-z0-9_\-.~%:@!$&*+,;={}<>\x00]*$`) // no quotes or parentheses: rare in paths, always in a stylesheet's url(
	placeholder  = regexp.MustCompile(`^(:[A-Za-z_]\w*|<[\w-]+>|\{[\w-]*\})$`)
	doubleBraces = regexp.MustCompile(`\{\{[\w.-]*\}\}`)
	letters      = regexp.MustCompile(`[A-Za-z]{2}`)
	pageScheme   = regexp.MustCompile(`^(?:https?|wss?):(?://)?$`)
	hostPart     = regexp.MustCompile(`^((?:(?:https?|wss?):)?//[^/\x00?#]+)(.*)$`)
	schemeOrHost = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*:|//)`)
)

// maxRoute is the longest value read as a route.
const maxRoute = 4096

// shape normalizes a value to a route, or returns "" if it is not one.
// Unknown parts and placeholders written in the code become {x}; unknown
// text attached to a segment can reject the value (see segments). A route
// needs a known segment that contains letters, and a page-relative route
// needs a slash: a single word is a class name or a key. A base followed
// by an unknown last segment is kept, because in measured scripts it was
// always a record's address (/snippets/${id}).
// scopedPackage is a scoped package's name, with or without a path in it.
var scopedPackage = regexp.MustCompile(`^@[a-z0-9~-][a-z0-9._~-]*/[a-z0-9._~-]+(/|$)`)

func shape(value string) string {
	if rest, ok := strings.CutPrefix(value, runtimeBase); ok {
		return partialShape(rest)
	}
	// a base read at run time after something else is an unknown part:
	// cb in "/login?next=" + cb
	value = strings.ReplaceAll(value, runtimeBase, unknown)
	if len(value) > maxRoute {
		return "" // no address is this long: a blob or a bundle's text
	}
	v, ok := plainValue(value)
	if !ok {
		return ""
	}
	if at := strings.Index(v, pageHost); at >= 0 {
		// the page's own host, with or without a scheme: a path on the page's
		// origin, like a WebSocket to location.host
		if before := v[:at]; before != "" && before != "//" && !pageScheme.MatchString(before) {
			return ""
		}
		v = v[at+len(pageHost):]
		if strings.Contains(v, pageHost) || v != "" && !strings.HasPrefix(v, "/") {
			return ""
		}
	}
	trailing := strings.HasSuffix(v, "/")
	host := ""
	if m := hostPart.FindStringSubmatch(v); m != nil {
		host, v = m[1], m[2]
		if strings.Contains(host, unknown) || strings.HasPrefix(v, unknown) || !validHost(host) {
			return "" // https://v${n}.example.com: the host goes on into an unknown
		}
	} else if schemeOrHost.MatchString(v) {
		return "" // an address with an unknown host
	}
	switch {
	case strings.HasPrefix(v, "./"):
		v = v[1:]
	case v == ".":
		v = "/"
	}
	rooted := strings.HasPrefix(v, "/") || host != ""
	if !rooted && strings.Contains(strings.SplitN(v, "/", 2)[0], unknown) {
		return "" // relative to something unknown
	}
	if !rooted && scopedPackage.MatchString(v) {
		return "" // @scope/name is how a package is named, not where a page sends
	}
	out, ok := segments(v)
	if !ok || !routeOf(out, v, rooted) {
		return ""
	}
	p := strings.Join(out, "/")
	if rooted {
		p = "/" + p
	}
	if trailing && !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return host + p
}

// partialShape normalizes what follows a base read at run time to a path,
// root-relative. It must be a route of its own on the base's origin: shape
// refuses one that holds the page's host, and makes another base read at
// run time in it an unknown part.
func partialShape(rest string) string {
	if schemeOrHost.MatchString(rest) {
		return "" // a host after the base
	}
	if !strings.HasPrefix(rest, "/") {
		rest = "/" + rest // base + "api/users": a base that ends in a slash
	}
	p := shape(rest)
	if p == "" {
		return ""
	}
	return runtimeBase + p
}

// plainValue drops the query and fragment, which are not part of the path
// whatever they hold. A parameter that no call made known becomes the
// plain unknown where it fills a whole segment, or where it names a file
// of a kind - users/{x}.json - a segment no more of the path runs into.
// It returns false when undefined is written into the value, since a real
// call takes another branch, or when such a parameter shares a segment
// with other text: base + path, a host, a name built of parts.
func plainValue(value string) (string, bool) {
	value, _, _ = strings.Cut(value, "#")
	value, _, _ = strings.Cut(value, "?")
	if strings.Contains(value, absent) {
		return "", false
	}
	if strings.Contains(value, unknownParam) {
		for seg := range strings.SplitSeq(value, "/") {
			if strings.Contains(seg, unknownParam) && seg != unknownParam && !paramFile.MatchString(seg) {
				return "", false
			}
		}
		value = strings.ReplaceAll(value, unknownParam, unknown)
	}
	return value, true
}

// keptText is a segment of an unknown and the text kept with it: an
// extension after it ({x}.json) or a letter or two before it (v{x}).
var keptText = regexp.MustCompile("^(?:" + unknown + `\.[A-Za-z0-9]{1,8}|[A-Za-z]{1,2}` + unknown + ")$")

// paramFile is a segment that is a parameter and an extension: {id}.json.
var paramFile = regexp.MustCompile("^" + regexp.QuoteMeta(unknownParam) + `\.[A-Za-z0-9]{1,8}$`)

// segments splits a path into segments, with {x} for unknown parts. It
// returns false for "..", for markup, and for a last segment of known
// text followed by unknown text.
func segments(v string) ([]string, bool) {
	var out []string
	for s := range strings.SplitSeq(v, "/") {
		switch {
		case s == "" || s == ".":
			continue
		case s == "..":
			return nil, false
		case s == unknown:
			out = append(out, "{x}")
			continue
		case strings.Contains(s, unknown) && !wordIn(strings.ReplaceAll(s, unknown, "")):
			// unknown values and nothing of a name between them - ${a}${b},
			// ${a}:${b} - are one value, as one unknown is
			out = append(out, "{x}")
			continue
		case strings.Contains(s, unknown):
			if strings.HasSuffix(s, unknown) && last(v, s) {
				// known text, then an unknown part that could continue
				// with a slash, a query or more of the name: the route
				// cannot be determined
				return nil, false
			}
			// known text with an unknown part inside is one value. A file
			// extension after it, or a letter or two before it, says what
			// the server answers to and is kept - users/{x}.json, v{x}/users;
			// a name built of parts is one unknown value
			if !segment.MatchString(s) {
				return nil, false
			}
			if !keptText.MatchString(s) || asset.MatchString(s) {
				// an image or a document a request fetches - /invoices/{x}.pdf
				// - is still a request: the record it names is kept, as {x}
				s = unknown
			}
			out = append(out, strings.ReplaceAll(s, unknown, "{x}"))
			continue
		}
		s = doubleBraces.ReplaceAllString(s, "{x}") // {{lng}}.json
		if !segment.MatchString(s) || strings.ContainsAny(s, "<>") && !placeholder.MatchString(s) {
			return nil, false // markup is not a path: </button>, <!--x-->
		}
		if placeholder.MatchString(s) {
			s = "{x}"
		}
		out = append(out, s)
	}
	return out, true
}

// wordIn reports whether s holds a letter or a digit: text that names
// something, not only punctuation between values.
func wordIn(s string) bool {
	return strings.IndexFunc(s, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }) >= 0
}

// asset matches a file a page loads to render itself, such as an image,
// stylesheet, font or script. Such a file is never a route; a page is.
var asset = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|svg|ico|webp|avif|bmp|css|map|woff2?|ttf|otf|eot|mp4|webm|mp3|wav|pdf|js|mjs)$`)

// routeOf reports whether segments form a route. A page-relative route
// needs two segments at least, since a single word is a class name or a
// key. An unknown last segment needs a known segment before it, or a
// placeholder written in the code. A route needs a segment with letters,
// and its last segment must not be an asset.
func routeOf(out []string, v string, rooted bool) bool {
	if len(out) == 0 || !rooted && len(out) < 2 || asset.MatchString(out[len(out)-1]) {
		return false
	}
	if out[len(out)-1] == "{x}" {
		known := 0
		for _, s := range out[:len(out)-1] {
			if s != "{x}" {
				known++
			}
		}
		if known < 1 && !writtenPlaceholder(v) {
			return false
		}
	}
	for _, s := range out {
		if s != "{x}" && letters.MatchString(s) {
			return true
		}
	}
	return false
}

// last reports whether s is the last segment of v.
func last(v, s string) bool {
	segs := strings.Split(strings.TrimSuffix(v, "/"), "/")
	return segs[len(segs)-1] == s
}

func writtenPlaceholder(v string) bool {
	segs := strings.Split(v, "/")
	return len(segs) > 0 && placeholder.MatchString(segs[len(segs)-1])
}

func validHost(h string) bool {
	for _, scheme := range []string{"https:", "http:", "wss:", "ws:"} {
		h = strings.TrimPrefix(h, scheme)
	}
	h = strings.TrimPrefix(h, "//")
	return h != "" && utf8.ValidString(h) && !strings.ContainsFunc(h, func(r rune) bool {
		// reject what a terminal acts on or a reader splits a line at:
		// control, space and non-printing characters
		return !unicode.IsPrint(r) || unicode.IsSpace(r) || strings.ContainsRune("\\{}<>\"'`", r)
	})
}

// methods maps client method names to HTTP methods: the common lowercase
// names, the uppercase names of typed clients generated from an API
// description (client.GET(path)), and getJSON.
var methods = map[string]string{
	"get": "GET", "post": "POST", "put": "PUT", "patch": "PATCH", "delete": "DELETE", "del": "DELETE", "head": "HEAD",
	"GET": "GET", "POST": "POST", "PUT": "PUT", "PATCH": "PATCH", "DELETE": "DELETE", "HEAD": "HEAD", "OPTIONS": "OPTIONS",
	"getJSON": "GET",
}

// notAddress reports whether the value at i, ending at end, is used as
// something other than an address, whatever it reads like: a header's
// value, an action's type, a value compared or matched, or a computed key.
func notAddress(f *file, i, end int) bool {
	prev, next := f.at(i-1), f.at(end)
	switch {
	case prev.p(",") && f.at(i-2).k == kStr && headerName(f.at(i-2).v) && f.at(i-3).p("(") &&
		headerSetters[f.at(i-4).v] && f.at(i-4).k == kID && f.at(i-5).p("."):
		return true // h.set("User-Agent", "axios/" + v)
	case prev.p(":") && (f.at(i-2).id("type") || f.at(i-2).is(kStr, "type")) && int(f.encl[i]) >= 0 && f.ts[f.encl[i]].p("{"):
		e := int(f.encl[i])
		return keyedMethod(f, e) == "" && !keyIn(f, e, "url") // {type: "x/loaded"}, not $.ajax's {url, type}
	case prev.p(":") && f.at(i-2).id("url") && cloneURL(f, i, end):
		return true // req.clone({url: base + req.url}): every request's URL, rewritten
	case prev.p(":") && int(f.encl[i]) >= 0 && f.ts[f.encl[i]].p("{"):
		e := int(f.encl[i])
		return f.at(e-1).p(":") && (f.at(e-2).id("headers") || f.at(e-2).is(kStr, "headers"))
	case comparisons[prev.v] && prev.k == kP, comparisons[next.v] && next.k == kP, prev.id("case"):
		return true
	case prev.p("[") && next.p("]") && f.at(end+1).p(":"):
		return true // {[key]: value}
	}
	return false
}

// cloneURL reports whether i..end is the url of req.clone({url: ...})
// and uses req.url.
func cloneURL(f *file, i, end int) bool {
	e := int(f.encl[i])
	if e < 4 || !f.ts[e].p("{") || !f.at(e-1).p("(") || !f.at(e-2).id("clone") || !f.at(e-3).p(".") || f.at(e-4).k != kID {
		return false
	}
	req := f.at(e - 4).v
	for j := i; j < end; j++ {
		if f.ts[j].id(req) && f.at(j+1).p(".") && f.at(j+2).id("url") {
			return true
		}
		if t := f.ts[j]; t.k == kTpl && slices.ContainsFunc(t.parts(), func(p part) bool { return p.expr && isURLOf(p.s, req) }) {
			return true
		}
	}
	return false
}

var (
	headerSetters = map[string]bool{"set": true, "setHeader": true, "setRequestHeader": true, "append": true}
	comparisons   = map[string]bool{"===": true, "!==": true, "==": true, "!=": true}
)

// headerName reports whether s reads as an HTTP header's name: a token
// with a dash, as most are written, or one of the common single words.
func headerName(s string) bool {
	if s == "" || strings.ContainsAny(s, " /:") {
		return false
	}
	switch strings.ToLower(s) {
	case "accept", "authorization", "cookie", "origin", "referer", "host", "range", "via", "warning":
		return true
	}
	return strings.Contains(s, "-")
}

// keyIn reports whether the object at open has key at its top level.
func keyIn(f *file, open int, key string) bool {
	lo, _ := keyValue(f, open, key)
	return lo >= 0
}

// fetchParam reports whether name is the fetch a function's parameter
// carries: destructured from its member fetch, as a framework hands a
// load function its own fetch ({fetch}, {fetch: e}).
func fetchParam(u *unit, name string) bool {
	o := u.owner(name)
	if o == nil || !o.fn || o.bound[name] != 1 {
		return false
	}
	for _, members := range o.def.patterns {
		if members["fetch"] == name {
			return true
		}
	}
	return false
}

// sinkMethod reports whether the expression at i..end is a request
// address and, if so, its method: a client's .get(...),
// fetch(..., {method}), an XMLHttpRequest's open(method, ...), or
// {url: ..., method}. When the address is first assigned to a name, it
// reports neither.
// verbParam reports whether the name at i is a parameter of the function
// it is used in, which a call may give an HTTP verb.
func verbParam(f *file, i int) bool {
	t := f.at(i)
	if t.k != kID {
		return false
	}
	o := f.unitAt(i).owner(t.v)
	return o != nil && o.fn && slices.Contains(o.params, t.v)
}

func sinkMethod(f *file, i, end int) (string, bool) {
	prev := f.at(i - 1)
	switch {
	case prev.p("("):
		return argMethod(f, i, end)
	case prev.p(",") && f.at(i-2).k == kStr && f.at(i-3).p("(") && f.at(i-4).id("open"):
		return httpMethod(f.at(i - 2).v), true
	case prev.p(",") && f.at(i-2).k == kStr && f.at(i-3).p("(") && f.at(i-4).id("request") && f.at(i-5).p(".") &&
		httpMethod(f.at(i-2).v) != "":
		// http.request("PATCH", url): the verb first, then the address
		return httpMethod(f.at(i - 2).v), true
	case prev.p(",") && verbParam(f, i-2) && f.at(i-3).p("(") && (f.at(i-4).id("request") && f.at(i-5).p(".") || f.at(i-4).id("open")):
		// http.request(m, url) or xhr.open(m, url) in a function given the
		// verb as its parameter m: the method each call passes
		return "", true
	case prev.p(":") && f.at(i-2).id("url"):
		// {url, method} is a request where it is handed to a call; returned
		// or stored, it goes to code that may add a base of its own
		if e := int(f.encl[i]); e >= 0 && f.ts[e].p("{") && describesRequest(f, e) && !cloneURL(f, i, end) {
			m := keyedMethod(f, e)
			if m != "" {
				return m, true
			}
			if !sendsByName(f, int(f.encl[e])) {
				return "", false // x.navigateTo({url}): a call that is not a request
			}
			if f.at(e-2).id("ajax") && f.at(e-3).p(".") && !methodIn(f, e, "method", "type").decided {
				return "GET", true // $.ajax({url}): a GET unless told otherwise
			}
			// client.get({url: ...}): the method is the verb called
			return methods[verbCalled(f, e-1)], true
		}
	case prev.p(":") && (f.at(i-2).id("path") || f.at(i-2).id("action")):
		// {path, method} describes a request and {action, method} a form. The
		// method is required: a router's {path} and a store's {action} are not
		// requests
		// a form's props follow what it renders: h("form", {action, method})
		if e := int(f.encl[i]); e >= 0 && f.ts[e].p("{") && (describesRequest(f, e) || f.at(i-2).id("action") && callArgument(f, e)) {
			if m := keyedMethod(f, e); m != "" {
				return m, true
			}
		}
	}
	return "", false
}

// sinkAt is sinkMethod, and a request object the scripts make: new
// X("post", url), where X is a class the scripts define whose code sends
// a request. A constructor that sends nothing, or one the scripts do not
// define - new URL("delete", base), new Option("Delete", url) - makes no
// request.
func (r *resolver) sinkAt(f *file, i, end int) (string, bool) {
	if m, ok := sinkMethod(f, i, end); ok {
		return m, true
	}
	if !f.at(i-1).p(",") || f.at(i-2).k != kStr || !f.at(i-3).p("(") || f.at(i-4).k != kID || !f.at(i-5).id("new") {
		return "", false
	}
	v := f.at(i - 2).v
	if m := httpMethod(v); m != "" && (v == strings.ToLower(v) || v == strings.ToUpper(v)) && r.sendsClass(f, i-4) {
		return m, true // "Delete" is a label: a method is written in one case
	}
	return "", false
}

// sendsClass reports whether the name at k is a class the scripts define
// whose code sends a request itself: it uses the global fetch - called, or
// taken as a value to call - XMLHttpRequest or sendBeacon.
func (r *resolver) sendsClass(f *file, k int) bool {
	cf, c := r.classNamed(f, k)
	if c == nil {
		return false
	}
	key := classKey{cf, c.lo}
	if s, ok := r.sends[key]; ok {
		return s
	}
	s := false
	for j := c.lo; j < c.hi && j < len(cf.ts) && !s; j++ {
		t := cf.ts[j]
		s = t.id("fetch") && globalName(cf, j) || t.id("XMLHttpRequest") || t.id("sendBeacon") && cf.at(j+1).p("(")
	}
	r.sends[key] = s
	return s
}

// globalName reports whether the name at j is the global it names - fetch,
// window.fetch, globalThis.fetch - and not a member of something else or
// a method the code defines: this.fetch(), fetch() { ... }.
func globalName(f *file, j int) bool {
	if prev := f.at(j - 1); prev.p(".") || prev.p("?.") {
		o := f.at(j - 2)
		return (o.id("window") || o.id("globalThis") || o.id("self")) && !f.at(j-3).p(".")
	}
	if f.at(j+1).p("(") && f.at(f.closing(j+1)+1).p("{") {
		return false // a method of the class's own
	}
	return true
}

// classKey names a class by its file and start.
type classKey struct {
	f  *file
	lo int
}

// describesRequest reports whether the object at open may describe a
// request: a call's first argument, and not inside a later argument of
// another call, as a request's body is. A request's data can hold {url}
// or {path, method} of its own.
func describesRequest(f *file, open int) bool {
	if !f.at(open-1).p("(") || !callArgument(f, open) {
		return false
	}
	inner := int(f.encl[open])
	for e := int(f.encl[inner]); e >= 0; inner, e = e, int(f.encl[e]) {
		if arrowBefore(f, e, inner) {
			return true // the body of an arrow function: x => client({url})
		}
		t := f.ts[e]
		switch {
		case t.p("{") && !objectOpen(f, e):
			return true // a block or a function's body: what it holds is its own
		case t.p("(") && f.at(e-1).k != kID && !f.at(e-1).p(")") && !f.at(e-1).p("]"):
			continue // a grouping
		case t.p("(") && !f.at(e+1).p("(") && firstArgEnd(f, e) < int(f.encl[open]) && sendsData(f, e):
			return false // inside the data of another request: its body
		}
	}
	return true
}

// sendsData reports whether the call opened at open is a request, whose
// later arguments are its data: fetch(url, init), x.post(url, body). A
// request made as another kind of call's argument - abrupt("return",
// request({...})), $.when(a, b) - is a request of its own.
func sendsData(f *file, open int) bool {
	callee := f.at(open - 1)
	if callee.k != kID {
		return false
	}
	switch callee.v {
	case "fetch", "$fetch", "ajax", "request", "send":
		return true
	}
	return methods[callee.v] != "" && (f.at(open-2).p(".") || f.at(open-2).p("?."))
}

// arrowBefore reports whether an arrow comes before hi in the element of
// the bracket at lo that holds hi: {a: e => f(...)}. Each bracket's
// separators and arrows are indexed once, so asking for every element of a
// long list stays linear.
func arrowBefore(f *file, lo, hi int) bool {
	lv := f.levelOf(lo)
	before := func(at []int) int {
		k, _ := slices.BinarySearch(at, hi)
		if k == 0 {
			return -1
		}
		return at[k-1]
	}
	arrow := before(lv.arrows)
	return arrow >= 0 && arrow > before(lv.seps)
}

// level holds where, at the top level of a bracket, its elements are
// separated and where arrows are, in order.
type level struct{ seps, arrows []int }

func (f *file) levelOf(open int) *level {
	if lv, ok := f.levels[open]; ok {
		return lv
	}
	lv := &level{}
	end := f.closing(open)
	for k := open + 1; k < end && k < len(f.ts); k++ {
		t := f.ts[k]
		switch {
		case t.p("(") || t.p("[") || t.p("{"):
			if c := f.closing(k); c > k {
				k = c
			}
		case t.p(",") || t.p(";") || t.p(":") && !f.at(k-1).p("?"):
			lv.seps = append(lv.seps, k)
		case t.p("=>"):
			lv.arrows = append(lv.arrows, k)
		}
	}
	if f.levels == nil {
		f.levels = map[int]*level{}
	}
	f.levels[open] = lv
	return lv
}

// objectOpen reports whether the brace at open starts an object literal
// rather than a block, by what comes before it.
func objectOpen(f *file, open int) bool {
	prev := f.at(open - 1)
	if prev.k == kP {
		switch prev.v {
		case "(", ",", ":", "=", "[", "?", "??", "||", "&&", "...":
			return true
		}
		return false
	}
	return prev.id("return") || prev.id("yield")
}

// firstArgEnd returns where the first argument of the call opened at open
// ends.
func firstArgEnd(f *file, open int) int {
	return exprEnd2(f, open+1, f.closing(open))
}

// sendsByName reports whether the call opened at open is one that sends
// what it is given, by how it is called: a name called directly
// (client(config)), a call's result, or a member named for a request
// (x.get, x.request, x.ajax). A member named otherwise (x.navigateTo,
// x.share) is a call of another kind.
func sendsByName(f *file, open int) bool {
	callee := f.at(open - 1)
	if callee.p(")") {
		// (0, m.name)(...), as bundles call an import: by its name
		if k := int(f.pair[open-1]); f.at(k+1).k == kNum && f.at(k+2).p(",") {
			if n := f.at(open - 2); n.k == kID {
				return opaqueName(n.v) || requestName(n.v)
			}
		}
		return true
	}
	if callee.k != kID {
		return callee.p("]")
	}
	if !f.at(open-2).p(".") && !f.at(open-2).p("?.") {
		return true
	}
	return opaqueName(callee.v) || requestName(callee.v)
}

// opaqueName reports whether a member's name says nothing of what it does:
// a bundler's export name (A, Ay, xP) or an interop's default. Such a name
// does not count against a call.
func opaqueName(name string) bool {
	switch {
	case name == "default" || len(name) == 1:
		return true
	case len(name) == 2:
		return !twoLetterWords[strings.ToLower(name)]
	}
	return false
}

// twoLetterWords are the two-letter names that are words, and so say what
// a method does.
var twoLetterWords = map[string]bool{
	"go": true, "to": true, "on": true, "do": true, "up": true, "is": true, "of": true, "in": true, "at": true,
	"by": true, "as": true, "if": true, "or": true, "no": true, "ok": true, "id": true, "my": true, "be": true,
}

// requestName reports whether a method's name says it sends a request:
// it names a verb, a request, a transfer or a socket - and not the setup
// of the requests to come (ajaxSetup, setConfig).
func requestName(name string) bool {
	if methods[name] != "" {
		return true
	}
	l := strings.ToLower(name)
	if strings.Contains(l, "setup") || strings.Contains(l, "config") || strings.Contains(l, "default") {
		return false
	}
	for _, w := range []string{"request", "ajax", "fetch", "send", "call", "http", "api", "upload", "download", "socket"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// callArgument reports whether the object at open is an argument of a
// call: f(obj), f(a, obj), not a grouping or a returned value.
func callArgument(f *file, open int) bool {
	if !f.at(open-1).p("(") && !f.at(open-1).p(",") {
		return false
	}
	paren := int(f.encl[open])
	if paren < 0 || !f.ts[paren].p("(") {
		return false
	}
	callee := f.at(paren - 1)
	member := f.at(paren-2).p(".") || f.at(paren-2).p("?.") // x.default(...): a name, not a keyword
	return callee.k == kID && (!notNames[callee.v] || member) || callee.p(")") || callee.p("]")
}

var (
	formTag    = regexp.MustCompile(`(?is)<form\b([^>]{0,1000})>`)
	actionAttr = regexp.MustCompile(`(?is)\baction\s*=\s*["']([^"']{1,1000})["']`)
	methodAttr = regexp.MustCompile(`(?is)\bmethod\s*=\s*["']?([A-Za-z]{3,7})`)
)

// htmlForms records the forms an HTML string submits: each action with
// its method, or GET when none is named, as a browser sends it.
func (sc *scan) htmlForms(f *file, html string) {
	for _, m := range formTag.FindAllStringSubmatch(html, MaxRoutes) {
		a := actionAttr.FindStringSubmatch(m[1])
		if a == nil {
			continue
		}
		method := "GET"
		if v := methodAttr.FindStringSubmatch(m[1]); v != nil {
			method = httpMethod(v[1])
		}
		if p := shape(a[1]); p != "" && method != "" {
			if e := sc.add(f, p, method); e != nil {
				e.sent = true
			}
		}
	}
}

// formArray records a form written as a flat list of attribute names and
// values ("method", "post", "action", "/x"), as template compilers emit
// elements. Like an object, it needs a method.
func (sc *scan) formArray(f *file, i int) {
	open := int(f.encl[i])
	if open < 0 || !f.ts[open].p("[") || !f.at(i+1).p(",") || f.at(i+2).k != kStr {
		return
	}
	shut := f.closing(open)
	for j := open + 1; j+2 < shut; j++ {
		if f.ts[j].is(kStr, "method") && int(f.encl[j]) == open && f.at(j+1).p(",") && f.at(j+2).k == kStr {
			if m, p := httpMethod(f.at(j+2).v), shape(f.at(i+2).v); m != "" && p != "" {
				if e := sc.add(f, p, m); e != nil {
					e.sent = true
				}
			}
			return
		}
	}
}

// toFunction reports whether the object literal at open is an argument to
// a function defined in the scripts that builds its own address from it.
func (r *resolver) toFunction(fns map[fnKey]*fn, f *file, open int) bool {
	if open < 0 || !f.ts[open].p("{") {
		return false
	}
	call := int(f.encl[open])
	if call < 0 || !f.ts[call].p("(") {
		return false
	}
	g := r.calledAt(fns, f, call+1)
	return g != nil && g.readsURL()
}

// What a request object is handed to, as handedTo reads it.
const (
	toNothing      = iota
	handedPrefixer // a function that puts a base in front of its url
	handedWrapper  // a function that builds its own address from it
)

// handedTo reads what the value at i, a request object's member, is
// handed to.
func (r *resolver) handedTo(f *file, i int, sink bool) int {
	switch {
	case !sink || !f.at(i-1).p(":"):
		return toNothing
	case r.toPrefixer(r.fns, f, i):
		return handedPrefixer
	case r.toFunction(r.fns, f, int(f.encl[i])):
		return handedWrapper
	}
	return toNothing
}

// toPrefixer reports whether the value at i, under the key url or path
// of an object literal, is handed to a function defined in the scripts
// that puts something in front of that member of the object it is given
// - on the parameter that receives it, on a copy of it, or in a function
// it hands either to as it is called: p.url = base + p.url, or base +
// c.url read. The
// function's own reading does not follow every such write, and the
// object read as a request would lose the base. A write on any other
// object says nothing of this one.
func (r *resolver) toPrefixer(fns map[fnKey]*fn, f *file, i int) bool {
	key := f.at(i - 2)
	if !key.id("url") && !key.id("path") {
		return false
	}
	open := int(f.encl[i])
	if open < 0 || !f.ts[open].p("{") {
		return false
	}
	call := int(f.encl[open])
	if call < 0 || !f.ts[call].p("(") {
		return false
	}
	g := r.calledAt(fns, f, call+1)
	if g == nil {
		return false
	}
	k := argIndex(f, call, open)
	if k >= len(g.params) || g.params[k] == "" {
		return false
	}
	return r.prefixIndexOf(g.u.f).prefixed(boundName{g.u, g.params[k]}, key.v)
}

// prefixIndex is where a file puts something in front of an object's url
// or path, read in one pass and kept by binding, so that a function is
// asked about in time that does not grow with its body.
type prefixIndex struct {
	partial bool                          // not read to the end: every binding is taken to be written so
	written map[string]map[boundName]bool // by key: o.key = base + o.key
	read    map[string]map[boundName]bool // by key: base + c.key, c a copy
	derived map[boundName][]boundName     // what takes an object's member as it is: its copies, and the parameters of functions called with it at once
}

// maxDerived bounds how far a copy of a copy, or a function called with
// a copy, is followed.
const maxDerived = 4

// prefixed reports whether something is put in front of the member key of
// b, or of a copy of b or a parameter given b as it is called.
func (idx *prefixIndex) prefixed(b boundName, key string) bool {
	if idx.partial {
		return true
	}
	seen := []boundName{b}
	for n := 0; n < len(seen) && n < maxDerived*maxDerived; n++ {
		c := seen[n]
		if idx.written[key][c] || idx.read[key][c] {
			return true
		}
		for _, d := range idx.derived[c] {
			if len(seen) >= maxDerived*maxDerived {
				break // a name copied many times: each is looked at, never all
			}
			if !slices.Contains(seen, d) {
				seen = append(seen, d)
			}
		}
	}
	return false
}

// prefixes returns the parameters of g that g puts something in front
// of the member key of: p.url = base + p.url, on the parameter itself.
// Appending (p.url += q, p.url = p.url + q) keeps the base.
func (r *resolver) prefixes(g *fn, key string) []string {
	idx := r.prefixIndexOf(g.u.f)
	var out []string
	for _, p := range g.params {
		if p != "" && (idx.partial || idx.written[key][boundName{g.u, p}]) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func (r *resolver) prefixIndexOf(f *file) *prefixIndex {
	if idx, ok := r.prefixIdx[f]; ok {
		return idx
	}
	idx := &prefixIndex{
		written: map[string]map[boundName]bool{"url": {}, "path": {}},
		read:    map[string]map[boundName]bool{"url": {}, "path": {}},
		derived: map[boundName][]boundName{},
	}
	if r.prefixIdx == nil {
		r.prefixIdx = map[*file]*prefixIndex{}
	}
	r.prefixIdx[f] = idx
	for j := 1; j+5 < len(f.ts); j++ {
		if r.over() {
			idx.partial = true // what is left may put a base in front of any url
			break
		}
		if t := f.ts[j]; t.k == kID && !f.ts[j-1].p(".") {
			idx.read1(f, j)
		}
	}
	return idx
}

// read1 reads the name at j: a copy made (c = {...o}), a function called
// at once with names (function(x){...}(o)), an object's url or path
// written with something in front (o.url = base + o.url), or read after
// something (base + o.url). Which object it is says whether it counts:
// a read of the parameter itself is the function's own reading.
func (idx *prefixIndex) read1(f *file, j int) {
	name, key := f.ts[j].v, f.ts[j+2].v
	switch {
	case name == "function":
		idx.calledAtOnce(f, j)
	case f.ts[j+1].p("=") && f.ts[j+2].p("{") && f.ts[j+3].p("...") && f.ts[j+4].k == kID && f.ts[j+5].p("}"):
		u := f.unitAt(j)
		c := boundName{u.owner(name), name}
		src := boundName{u.owner(f.ts[j+4].v), f.ts[j+4].v}
		idx.derived[src] = append(idx.derived[src], c)
	case !f.ts[j+1].p(".") || !f.ts[j+2].id("url") && !f.ts[j+2].id("path"):
	case f.ts[j+3].p("="):
		if prefixedRead(f, j+4, exprEnd2(f, j+4, len(f.ts)), name, key) {
			idx.written[key][boundName{f.unitAt(j).owner(name), name}] = true
		}
	case f.ts[j-1].p("+"):
		idx.read[key][boundName{f.unitAt(j).owner(name), name}] = true
	}
}

// calledAtOnce reads function(x, y){...}(a, b), and the same wrapped in
// parentheses: each parameter takes the name given in its place, which
// is the same object.
func (idx *prefixIndex) calledAtOnce(f *file, j int) {
	p := j + 1
	if f.at(p).k == kID {
		p++ // a name of its own
	}
	if !f.at(p).p("(") {
		return
	}
	shut := int(f.pair[p])
	body := shut + 1
	if shut <= p || !f.at(body).p("{") {
		return
	}
	end := int(f.pair[body])
	call := end + 1
	if f.at(call).p(")") && f.at(j-1).p("(") && int(f.pair[j-1]) == call {
		call++ // (function(x){...})(a)
	}
	if end <= body || !f.at(call).p("(") {
		return
	}
	params := simpleList(f, p, shut)
	args := simpleList(f, call, int(f.pair[call]))
	for n := range min(len(params), len(args)) {
		if params[n] < 0 || args[n] < 0 {
			continue
		}
		x, a := f.ts[params[n]].v, f.ts[args[n]].v
		src := boundName{f.unitAt(args[n]).owner(a), a}
		idx.derived[src] = append(idx.derived[src], boundName{f.unitAt(body + 1).owner(x), x})
	}
}

// simpleList returns, for each item between the brackets at open and
// shut, the position of the name it is, or -1 where it is anything else.
func simpleList(f *file, open, shut int) []int {
	var out []int
	if shut <= open+1 {
		return out
	}
	for k := open + 1; k < shut; {
		e := exprEnd2(f, k, shut)
		if e == k+1 && f.ts[k].k == kID {
			out = append(out, k)
		} else {
			out = append(out, -1)
		}
		if e <= k {
			break
		}
		k = e + 1
	}
	return out
}

// prefixedRead reports whether the expression at lo..hi reads obj.key
// after something put in front of it: base + obj.key, or a template with
// text or another value before ${obj.key}.
func prefixedRead(f *file, lo, hi int, obj, key string) bool {
	read := obj + "." + key
	for k := lo; k < hi; k++ {
		t := f.ts[k]
		if t.k == kTpl {
			before := false
			for _, p := range t.parts() {
				if p.expr && strings.TrimSpace(p.s) == read && before {
					return true
				}
				before = before || p.expr || p.s != ""
			}
			continue
		}
		if k > lo && t.id(obj) && !f.at(k-1).p(".") && f.at(k+1).p(".") && f.at(k+2).id(key) {
			return true
		}
	}
	return false
}

// readsURL reports whether the function reads the url or path of an
// object it is given, o.url or {url}, rather than handing the object on
// whole: a function that does builds its own address.
func (g *fn) readsURL() bool {
	for _, members := range g.patterns {
		if members["url"] != "" || members["path"] != "" {
			return true
		}
	}
	f := g.u.f
	for j := g.u.lo; j+2 < g.u.hi; j++ {
		if t := f.ts[j]; t.k == kID && slices.Contains(g.params, t.v) && f.ts[j+1].p(".") &&
			(f.ts[j+2].id("url") || f.ts[j+2].id("path")) && !f.at(j-1).p(".") {
			return true
		}
		if t := f.ts[j]; t.p("=") && f.at(j-1).p("}") && f.ts[j+1].k == kID && slices.Contains(g.params, f.ts[j+1].v) && destructuresURL(f, int(f.pair[j-1]), j-1) {
			return true // const {url: u} = opts
		}
	}
	return false
}

// destructuresURL reports whether the pattern open..shut takes url or path
// out of the object, as a key of its own.
func destructuresURL(f *file, open, shut int) bool {
	if open < 0 || open >= shut || !f.ts[open].p("{") {
		return false
	}
	for k := open + 1; k < shut; k = exprEnd2(f, k, shut) + 1 {
		if t := f.at(k); (t.id("url") || t.id("path")) && (f.at(k+1).p(":") || f.at(k+1).p(",") || k+1 == shut) {
			return true
		}
	}
	return false
}

// verbCalled returns the method name of the call whose parenthesis is at
// open, as in x.get(...), or "".
func verbCalled(f *file, open int) string {
	if f.at(open-1).k == kID && f.at(open-2).p(".") && methods[f.at(open-1).v] != "" {
		return f.at(open - 1).v
	}
	return ""
}

// argMethod is sinkMethod for a call's first argument.
func argMethod(f *file, i, end int) (string, bool) {
	fn := f.at(i - 2)
	switch {
	case fn.k == kID && methods[fn.v] != "" && (f.at(i-3).p(".") || f.at(i-3).p("?.")) && (f.at(end).p(")") || f.at(end).p(",")):
		if collection(f, i-4) {
			return "", true // map.delete(url): recorded, but not an HTTP method
		}
		return methods[fn.v], true
	case fn.id("fetch") || fn.id("$fetch") && !f.at(i-3).p("."):
		return fetchMethod(f, end), true
	case fn.id("url"):
		if m, ok := chained(f, i-3, end); ok {
			return m, true // client.url(path).delete()
		}
	case (fn.id("EventSource") || fn.id("WebSocket")) && f.at(i-3).id("new"):
		return "GET", true // a WebSocket opens with a GET that upgrades
	case fn.id("sendBeacon") && f.at(i-3).p("."):
		return "POST", true
	}
	if m, ok := optionMethod(f, end); ok && (fn.k == kID || fn.p(")")) {
		return m, true // any call given a method: request(path, {method: "PUT"})
	}
	return "", false
}

// option returns the value of key in an options object after end: the
// string's method, "" if the value is not a string literal, or GET if the
// object omits key. It returns false when no options object follows.
func option(f *file, end int, key string) (string, bool) {
	if !f.at(end).p(",") || !f.at(end+1).p("{") {
		return "", false
	}
	if said := methodIn(f, end+1, key); said.decided {
		return said.method, true
	}
	return "GET", true
}

// said is what an object literal sets for a request's method.
type said struct {
	method  string // "" when unknown
	decided bool   // a key or a spread sets it, so the default does not apply
	at      span   // the key's value, read later
}

// methodIn returns the method the object literal at open sets under any
// of keys. Properties are read in order: a later key wins, and a spread
// after the last key makes the method unknown.
func methodIn(f *file, open int, keys ...string) said {
	k := objKey{open, strings.Join(keys, ",")}
	if v, ok := f.read[k]; ok {
		return v.(said)
	}
	out := readMethod(f, open, keys)
	f.remember(k, out)
	return out
}

func readMethod(f *file, open int, keys []string) said {
	var out said
	obj := f.closing(open)
	for j := open + 1; j < obj; j = exprEnd2(f, j, obj) + 1 {
		t := f.at(j)
		switch {
		case t.p("..."):
			out = said{decided: true} // the spread may set it
		case (t.k == kID || t.k == kStr) && slices.Contains(keys, t.v) && f.at(j+1).p(":"):
			stop := exprEnd2(f, j+2, obj)
			out = said{decided: true, at: span{j + 2, stop}}
			if v := f.at(j + 2); v.k == kStr && stop == j+3 {
				out.method = httpMethod(v.v)
			}
		case t.k == kID && slices.Contains(keys, t.v) && (f.at(j+1).p(",") || f.at(j+1).p("}")):
			out = said{decided: true, at: span{j, j + 1}} // {method}: the value the name holds
		case t.p("[") && f.at(j+1).k == kStr && slices.Contains(keys, f.at(j+1).v) && f.at(j+2).p("]") && f.at(j+3).p(":"):
			// ["method"]: v, a computed key written as a string: the same member
			stop := exprEnd2(f, j+4, obj)
			out = said{decided: true, at: span{j + 4, stop}}
			if v := f.at(j + 4); v.k == kStr && stop == j+5 {
				out.method = httpMethod(v.v)
			}
		case (t.id("get") || t.id("set")) && (f.at(j+1).k == kID || f.at(j+1).k == kStr) && slices.Contains(keys, f.at(j+1).v) && f.at(j+2).p("("):
			out = said{decided: true} // an accessor: what the member holds is not read
		case t.p("[") && (f.at(j+1).k != kStr || !f.at(j+2).p("]")):
			out = said{decided: true} // a key worked out at run time may be this one
		}
	}
	return out
}

// keyedMethod returns the method the object at open sets under method or
// type.
func keyedMethod(f *file, open int) string {
	return methodIn(f, open, "method", "type").method
}

func httpMethod(s string) string {
	m := strings.ToUpper(s)
	switch m {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return m
	}
	return ""
}

// relative reports whether every value is a relative path: no slash or
// scheme starts it.
func relative(vals []string) bool {
	for _, v := range vals {
		if v == "" || v[0] == '/' || strings.HasPrefix(v, unknown) || strings.Contains(v, "://") {
			return false
		}
	}
	return len(vals) > 0
}

// argument reports whether i..end is a whole argument of a call, not of
// new: f(x), f(a, x).
func argument(f *file, i, end int) bool {
	prev, next := f.at(i-1), f.at(end)
	if !prev.p("(") && !prev.p(",") || !next.p(")") && !next.p(",") {
		return false
	}
	paren := int(f.encl[i])
	if paren < 1 || !f.ts[paren].p("(") {
		return false
	}
	callee := f.at(paren - 1)
	if callee.k == kID && (notNames[callee.v] || f.at(paren-2).id("new") || f.at(paren-2).id("function")) {
		return false
	}
	return callee.k == kID || callee.p(")") || callee.p("]")
}
