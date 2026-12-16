package jsroutes

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// Wrapper functions. A wrapper sends a request to an address built from
// its parameters, as in get(url) { return client.get(BASE + url) }, and
// its calls supply those parameters, as in api.get("/users"). Each route
// is the wrapper's address with a call's arguments substituted, following
// wrappers that call other wrappers up to maxCalls deep. The address
// inside the wrapper alone (its base plus an unknown path) is not a route
// when a call fills it in.
//
// An argument may be an object that a parameter destructures, as in
// request({path, method}), which generated clients write. A method called
// on this may be the class's own or inherited. A function that only
// forwards its arguments to fetch is treated as fetch.

// maxCalls limits how many wrappers deep a call is followed.
const maxCalls = 5

// maxFills limits how many wrappers one top-level call is followed into,
// counting all nested calls. Without it, functions that each call the
// next many times would be read once per path through them. The largest
// real bundle measured needed about 1,400.
const maxFills = 10000

// fn is a function the scripts define: its scope, its parameters, and the
// requests and calls in its body that use them.
type fn struct {
	u        *unit // its own scope; the parent is the enclosing unit
	params   []string
	patterns map[int]map[string]string // destructured parameters: member -> name
	defaults map[string]span           // each parameter's default value
	fetch    bool                      // it only forwards its arguments to fetch
	sinks    []sink
	calls    []call
	seen     *fnSeen // what its body says of each parameter, read once
}

// fnSeen is what a function's body says of its parameters, worked out
// once whatever the number of calls read: a call is read for each, and
// reading the body again for each would cost calls times its size.
type fnSeen struct {
	defaulted map[string]bool
	writes    map[string][]methodWrite
}

// methodWrite is how a function's body sets an options parameter's
// method: to a value written ('='), to one where the call set none ('|'),
// or in a way that cannot be read ('?').
type methodWrite struct {
	kind  byte
	value string
}

func (g *fn) seenOf() *fnSeen {
	if g.seen == nil {
		g.seen = &fnSeen{defaulted: map[string]bool{}, writes: map[string][]methodWrite{}}
	}
	return g.seen
}

// isDefaulted is defaulted, read once per parameter.
func (g *fn) isDefaulted(p string) bool {
	s := g.seenOf()
	d, ok := s.defaulted[p]
	if !ok {
		d = defaulted(g.u, p)
		s.defaulted[p] = d
	}
	return d
}

// methodWrites is what the body writes to a parameter's method, in order,
// read once per parameter.
func (g *fn) methodWrites(p string) []methodWrite {
	s := g.seenOf()
	w, ok := s.writes[p]
	if !ok {
		w = methodWritesOf(g.u, p)
		s.writes[p] = w
	}
	return w
}

// methodWritesOf reads what u writes to name's method: name.method = "POST",
// name.method = name.method || "DELETE" (and ??, ||=, ??=),
// Object.assign(name, {method: "PUT"}). A write it cannot read - another
// value, another object merged in - leaves the method unknown.
func methodWritesOf(u *unit, name string) []methodWrite {
	f := u.f
	var out []methodWrite
	for _, i32 := range u.toks {
		i := int(i32)
		if !f.ts[i].id(name) || f.at(i-1).p(".") || f.at(i-1).p("?.") {
			continue
		}
		switch {
		case f.at(i+1).p(".") && f.at(i+2).id("method"):
			out = appendWrite(out, f, name, i+3)
		case f.at(i+1).p("[") && f.at(i+2).is(kStr, "method") && f.at(i+3).p("]"):
			out = appendWrite(out, f, name, i+4)
		case f.at(i-1).p("(") && f.at(i-2).id("assign") && f.at(i-3).p(".") && f.at(i-4).id("Object") && f.at(i+1).p(","):
			out = appendAssigned(out, f, i+2)
		}
	}
	return out
}

// appendWrite reads the assignment at j to name.method, if there is one.
func appendWrite(out []methodWrite, f *file, name string, j int) []methodWrite {
	ends := func(k int) bool {
		t := f.at(k)
		return t.p(";") || t.p("}") || t.p(",") || t.p(")") || t.k == kID || k >= len(f.ts)
	}
	switch op := f.at(j); {
	case op.p("=") && f.at(j+1).k == kStr && ends(j+2):
		return append(out, methodWrite{'=', f.at(j + 1).v})
	case op.p("=") && f.at(j+1).id(name) && f.at(j+2).p(".") && f.at(j+3).id("method") &&
		(f.at(j+4).p("||") || f.at(j+4).p("??")) && f.at(j+5).k == kStr && ends(j+6):
		return append(out, methodWrite{'|', f.at(j + 5).v})
	case (op.p("||=") || op.p("??=")) && f.at(j+1).k == kStr && ends(j+2):
		return append(out, methodWrite{'|', f.at(j + 1).v})
	case op.p("=") || op.p("||=") || op.p("??=") || op.p("&&=") || op.p("+="):
		return append(out, methodWrite{kind: '?'})
	}
	return out // read, not written
}

// appendAssigned reads what Object.assign(name, X) does to the method: an
// object literal sets the method it writes, or none; anything else may set
// any.
func appendAssigned(out []methodWrite, f *file, j int) []methodWrite {
	if !f.at(j).p("{") {
		return append(out, methodWrite{kind: '?'})
	}
	end := f.closing(j)
	for k := j + 1; k < end; k++ {
		if int(f.encl[k]) != j {
			continue
		}
		t := f.ts[k]
		switch {
		case t.p("..."):
			return append(out, methodWrite{kind: '?'})
		case (t.id("method") || t.is(kStr, "method")) && f.at(k+1).p(":"):
			if f.at(k+2).k == kStr && (f.at(k+3).p(",") || k+3 == end) {
				return append(out, methodWrite{'=', f.at(k + 2).v})
			}
			return append(out, methodWrite{kind: '?'})
		case t.id("method") && (f.at(k+1).p(",") || k+1 == end):
			return append(out, methodWrite{kind: '?'}) // {method}: a name's value
		}
	}
	return out
}

// sink is a request a function sends: its address, position and method.
type sink struct {
	nodes  []node
	at     int
	method string
	says   span   // where an options object bound to a name sets the method, read per call
	opts   string // or the parameter fetch's options are: its method is the call's
	parts  []optPart
}

// optPart is what one member of a request's options object contributes to
// its method, in order: a method written ('m', at its value), a spread of
// the options parameter ('p', named), a spread of anything else ('o', at
// its expression). The last that sets the method is the one sent.
type optPart struct {
	kind byte
	name string
	at   span
}

// call is a function call: the callee, its position, and each argument
// as operands and as a token span.
type call struct {
	key   fnKey
	at    int
	args  [][]node
	spans [][2]int
}

// fnKey identifies a function as a call reaches it: a name in a unit, a
// member of an object bound to a name (name.member), or a class method
// called on this.
type fnKey struct {
	u    *unit // the scope that binds the name; nil for a class method
	f    *file // the file of a class method
	name string
	cls  int // a class's start, for this.method
}

// given is what a call passes a function: each argument's values and, for
// an object literal argument, its members.
type given struct {
	vals [][]string
	objs []*objectArg
}

// defaultOrder returns the parameters with defaults in source order, since
// a default may read an earlier parameter.
func (g *fn) defaultOrder() []string {
	names := slices.Collect(maps.Keys(g.defaults))
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(g.defaults[a].lo, g.defaults[b].lo) })
	return names
}

// fillsPerToken and fillsAtLeast bound the total calls followed, scaled by
// script size: real bundles follow fewer than one per forty tokens.
const fillsPerToken, fillsAtLeast = 4, 100_000

// fillKey identifies a function and the arguments a call passes it.
type fillKey struct {
	g  *fn
	in string
}

// String encodes the arguments as a key: equal values give equal keys,
// whatever order object members were read in.
func (in given) String() string {
	var b strings.Builder
	for k, v := range in.vals {
		b.WriteString("\x00")
		if v == nil {
			b.WriteString("\x01")
		}
		b.WriteString(strings.Join(v, "\x02"))
		if k < len(in.objs) && in.objs[k] != nil {
			o := in.objs[k]
			b.WriteString("\x03" + o.method)
			if o.spread {
				b.WriteString("\x04")
			}
			for _, m := range slices.Sorted(maps.Keys(o.members)) {
				b.WriteString("\x05" + m + "\x06" + strings.Join(o.members[m], "\x02"))
			}
		}
	}
	return b.String()
}

// nested reports whether the function is inside another function, whose
// parameters it can read.
func (g *fn) nested() bool {
	for p := g.u.parent; p != nil; p = p.parent {
		if p.fn {
			return true
		}
	}
	return false
}

// objectArg is an object literal passed as an argument: its members'
// values, whether it spreads another object, and the method it sets.
type objectArg struct {
	members map[string][]string
	spread  bool
	method  string
}

// functionsOf finds a file's functions that take parameters, keyed as
// calls reach them.
func functionsOf(f *file) map[fnKey]*fn {
	out := map[fnKey]*fn{}
	for _, s := range f.scopes {
		if !s.fn || len(s.def.params) == 0 {
			continue
		}
		key, ok := defKey(f, s.def.at)
		if !ok {
			continue
		}
		out[key] = &fn{u: s, params: s.def.params, patterns: s.def.patterns, defaults: s.def.defaults, fetch: forwardsToFetch(f, s.def)}
	}
	return out
}

// defKey returns the key calls use for the function whose parameters
// start at at: function name(...), name = function or arrow,
// this.name = ..., a class field or method, or member: ... or
// member(...) of an object bound to a name.
func defKey(f *file, at int) (fnKey, bool) {
	j := at - 1
	if f.at(at).p("(") && f.at(j).k == kID && !f.at(j).id("function") && !f.at(j).id("async") &&
		(f.at(j-1).p("{") || f.at(j-1).p(",") || f.at(j-1).p("}") || f.at(j-1).p(";") ||
			f.at(j-1).id("async") || f.at(j-1).id("static") || f.at(j-1).id("get") || f.at(j-1).id("set")) &&
		!f.at(j-1).p(".") && f.at(f.closing(at)+1).p("{") {
		// a method of a class, or of an object bound to a name
		name := f.at(j).v
		if e := f.encl[j]; e >= 0 && classBody(f, int(e)) {
			if c := f.top.classAt(j); c != nil {
				return fnKey{f: f, name: name, cls: c.lo}, true
			}
			return fnKey{}, false
		}
		return memberKey(f, j, name)
	}
	if f.at(j).id("async") {
		j--
	}
	if f.at(j).k == kID && f.at(j-1).id("function") {
		// function name(...): bound where it is declared
		return nameKey(f, j, f.at(j).v)
	}
	if f.at(j).id("function") {
		j--
		if f.at(j).id("async") {
			j--
		}
	}
	switch {
	case f.at(j).p("=") && f.at(j-1).k == kID:
		name := f.at(j - 1).v
		switch {
		case f.at(j-2).p(".") && f.at(j-3).id("this"), classField(f, j-1):
			if c := f.top.classAt(j - 1); c != nil {
				return fnKey{f: f, name: name, cls: c.lo}, true
			}
			return fnKey{}, false
		case f.at(j - 2).p("."):
			return fnKey{}, false
		}
		return nameKey(f, j-1, name)
	case f.at(j).p(":") && (f.at(j-1).k == kID || f.at(j-1).k == kStr) && (f.at(j-2).p("{") || f.at(j-2).p(",")):
		return memberKey(f, j-1, f.at(j-1).v)
	}
	return fnKey{}, false
}

// nameKey returns the key of a name used at i: the scope that binds it.
func nameKey(f *file, i int, name string) (fnKey, bool) {
	o := f.unitAt(i).owner(name)
	if o == nil || o.bound[name] != 1 && o.imports[name].mod == "" {
		return fnKey{}, false
	}
	return fnKey{u: o, name: name}, true
}

// memberKey returns the key of a member of the object literal enclosing
// i, by the name the object is bound to.
func memberKey(f *file, i int, member string) (fnKey, bool) {
	obj := objectName(f, i)
	if obj == "" {
		return fnKey{}, false
	}
	if obj == defaultObject {
		return fnKey{u: f.unitAt(int(f.encl[i])), name: obj + "." + member}, true
	}
	k, ok := nameKey(f, int(f.encl[i])-2, obj)
	k.name = obj + "." + member
	return k, ok
}

// definition is a function definition, read at its start.
type definition struct {
	at       int // where its parameters start
	params   []string
	defaults map[string]span // each parameter's default value
	patterns map[int]map[string]string
	rest     string
	names    []string // every name the parameters bind, in patterns of any shape
	lo, hi   int
	expr     bool // an arrow whose body is an expression
}

// bound returns every name the parameters bind, each once.
func (d definition) bound() []string {
	out := append([]string{}, d.params...)
	for _, p := range d.patterns {
		for _, name := range p {
			out = append(out, name)
		}
	}
	if d.rest != "" {
		out = append(out, d.rest)
	}
	out = append(out, d.names...)
	seen := map[string]bool{"": true}
	kept := out[:0]
	for _, name := range out {
		if !seen[name] {
			seen[name] = true
			kept = append(kept, name)
		}
	}
	return kept
}

// objectName returns the name the object literal enclosing the member at
// i is bound to (name = { ... }), or "" if it is not bound.
func objectName(f *file, i int) string {
	e := int(f.encl[i])
	if e <= 0 || !f.ts[e].p("{") {
		return ""
	}
	if f.at(e-1).p("=") && f.at(e-2).k == kID && !f.at(e-3).p(".") {
		return f.at(e - 2).v
	}
	if f.at(e-1).id("default") && f.at(e-2).id("export") {
		return defaultObject
	}
	return ""
}

// defaultObject names the object a module exports as export default {...},
// which no code can name.
const defaultObject = "*default"

// readParams reads the parameters between lo and hi: each a name with an
// optional default, a destructuring pattern with its members, or a rest
// parameter.
func (d *definition) readParams(f *file, lo, hi int) {
	addDefault := func(name string, sp span) {
		if d.defaults == nil {
			d.defaults = map[string]span{}
		}
		d.defaults[name] = sp
	}
	for k := lo; k < hi; {
		stop := exprEnd2(f, k, hi)
		switch {
		case f.at(k).k == kID && (stop == k+1 || f.at(k+1).p("=")):
			d.params = append(d.params, f.at(k).v)
			if f.at(k + 1).p("=") {
				addDefault(f.at(k).v, span{k + 2, stop})
			}
		case f.at(k).p("{"):
			if d.patterns == nil {
				d.patterns = map[int]map[string]string{}
			}
			members, defaults := pattern(f, k)
			d.patterns[len(d.params)] = members
			for _, name := range slices.Sorted(maps.Keys(defaults)) {
				addDefault(name, defaults[name])
			}
			d.params = append(d.params, "")
		case f.at(k).p("...") && f.at(k+1).k == kID:
			d.rest = f.at(k + 1).v
			d.params = append(d.params, "")
		default:
			d.params = append(d.params, "")
		}
		k = stop + 1
	}
}

// paramsAndBody reads (a, {b, c: d}, ...e) => ..., a => ... or
// (...) { ... } at at. It returns each parameter's name ("" for a pattern
// or a rest), what each pattern binds, the rest name, and the body: a
// block's contents or an arrow's expression.
func paramsAndBody(f *file, at int) (definition, bool) {
	d := definition{at: at}
	var next int
	if f.at(at).k == kID && f.at(at+1).p("=>") {
		d.params, next = []string{f.at(at).v}, at+1
	} else {
		if !f.at(at).p("(") {
			return definition{}, false
		}
		end := f.closing(at)
		d.names = bindings(f, at+1, end)
		d.readParams(f, at+1, end)
		next = end + 1
	}
	if f.at(next).p("=>") {
		next++
		if !f.at(next).p("{") {
			d.lo, d.hi, d.expr = next, exprEnd2(f, next, len(f.ts)), true
			return d, true
		}
	}
	if !f.at(next).p("{") {
		return definition{}, false
	}
	d.lo, d.hi = next+1, f.closing(next)
	return d, true
}

// pattern reads {a, b: c, d = x, ...e} at open: each member, the name it
// binds, and any defaults.
func pattern(f *file, open int) (map[string]string, map[string]span) {
	end := f.closing(open)
	out, defaults := map[string]string{}, map[string]span{}
	for k := open + 1; k < end; {
		stop := exprEnd2(f, k, end)
		key := f.at(k)
		switch {
		case (key.k == kID || key.k == kStr) && f.at(k+1).p(":") && f.at(k+2).k == kID:
			out[key.v] = f.at(k + 2).v
			if f.at(k + 3).p("=") {
				defaults[f.at(k+2).v] = span{k + 4, stop} // {method: m = "GET"}
			}
		case key.k == kID && (stop == k+1 || f.at(k+1).p("=")):
			out[key.v] = key.v
			if f.at(k + 1).p("=") {
				defaults[key.v] = span{k + 2, stop} // {method = "GET"}
			}
		}
		k = stop + 1
	}
	return out, defaults
}

// bindings returns the names a parameter list from lo to hi binds, in
// patterns of any shape: [a, {b: {c}}, ...d] binds a, c and d. A key
// before a colon binds nothing, and a default value reads names rather
// than binding them.
func bindings(f *file, lo, hi int) []string {
	var out []string
	for k := lo; k < hi && len(out) < 256; k++ {
		t := f.at(k)
		switch {
		case t.p("="):
			k = exprEnd2(f, k+1, hi) - 1
		case t.k == kID && !f.at(k+1).p(":") && !f.at(k-1).p(".") && !f.at(k-1).p("?."):
			out = append(out, t.v)
		}
	}
	return out
}

// forwardsToFetch reports whether a function only forwards its arguments
// to fetch: (...a) => fetch(...a).
func forwardsToFetch(f *file, d definition) bool {
	if d.rest == "" {
		return false
	}
	lo := d.lo
	if !d.expr && f.at(lo).id("return") {
		lo++
	}
	return f.at(lo).id("fetch") && f.at(lo+1).p("(") && f.at(lo+2).p("...") && f.at(lo+3).id(d.rest) && f.at(lo+4).p(")")
}

// wrappers reads every function's requests and calls, fills each in with
// the arguments its calls pass, and marks the requests filled that way.
func (r *resolver) wrappers(files []*file, emit func(f *file, at int, path, method string, query []string), filled map[*file]map[int]bool) {
	fns := map[fnKey]*fn{}
	for _, f := range files {
		maps.Copy(fns, functionsOf(f))
	}
	r.fns = fns
	if len(fns) == 0 {
		return
	}
	order := ordered(fns, files)
	r.fillsLeft = fillsAtLeast
	for _, f := range files {
		r.fillsLeft += len(f.ts) / fillsPerToken
	}
	// reading a function also reads the functions nested in it, so
	// nesting multiplies the work. Real bundles read under one token per
	// token; this many per token bounds what nesting can cost
	budget := 1 << 20
	for _, f := range files {
		budget += bodyBudget * len(f.ts)
	}
	for _, g := range order {
		if budget -= g.u.hi - g.u.lo; budget < 0 {
			break // the remaining functions are not read as wrappers
		}
		if !r.body(fns, g) {
			return
		}
	}
	// a request whose address a parameter fills is read through its calls
	called := map[*fn]bool{}
	byScope := map[*unit]*fn{}
	for _, g := range order {
		byScope[g.u] = g
		for _, s := range g.sinks {
			filled[g.u.f][s.at] = true
		}
		for _, c := range g.calls {
			if inner := fns[r.inherited(fns, r.callee(c.key))]; inner != nil && inner != g {
				called[inner] = true
			}
		}
	}
	defer func() {
		// finally read each function that is never called, once, with
		// unknown parameters
		for _, g := range order {
			if !called[g] {
				r.fill(fns, g, given{}, emit, filled, 0)
			}
		}
	}()
	for _, f := range files {
		if !r.callsIn(f, fns, byScope, called, emit, filled) {
			return
		}
	}
}

// bodyBudget is the wrapper body tokens read per script token: real
// bundles read under one.
const bodyBudget = 32

// ordered returns the functions in file order and then source order, so
// the reads, and the routes found, are the same on every run.
func ordered(fns map[fnKey]*fn, files []*file) []*fn {
	at := map[*file]int{}
	for i, f := range files {
		at[f] = i
	}
	out := slices.Collect(maps.Values(fns))
	slices.SortFunc(out, func(a, b *fn) int {
		if c := cmp.Compare(at[a.u.f], at[b.u.f]); c != 0 {
			return c
		}
		return cmp.Compare(a.u.lo, b.u.lo)
	})
	return out
}

// callsIn fills in every function called in a file with each call's
// arguments. A call inside a function whose arguments come from that
// function's own parameters is reached through that function's calls
// instead. It returns false if ctx is done first.
func (r *resolver) callsIn(f *file, fns map[fnKey]*fn, byScope map[*unit]*fn, called map[*fn]bool, emit func(*file, int, string, string, []string), filled map[*file]map[int]bool) bool {
	for i := range f.ts {
		if r.ctx.Err() != nil {
			return false
		}
		c, ok := callAt(f, i)
		if !ok {
			continue
		}
		g := fns[r.inherited(fns, r.callee(c.key))]
		if g == nil {
			continue
		}
		called[g] = true
		if u := f.unitAt(i); !within(byScope, u, c) {
			var paths []string
			counted := func(f *file, at int, path, method string, query []string) {
				paths = append(paths, path)
				emit(f, at, path, method, query)
			}
			in := r.givenBy(f, u, c)
			r.fill(fns, g, in, counted, filled, 0)
			r.feeds(f, c, in, paths)
		}
	}
	return true
}

// feeds records the arguments of a call whose value is in the routes it
// filled. One built of pieces - '/comments/' + id + '/reply' - is part of
// the route the function sends, and its pieces no routes of their own; an
// argument the function does not send keeps its literals.
func (r *resolver) feeds(f *file, c call, in given, paths []string) {
	if len(paths) == 0 {
		return
	}
	for k := range c.args {
		if k >= len(in.vals) || !inRoutes(in.vals[k], paths) {
			continue
		}
		if r.fed[f] == nil {
			r.fed[f] = map[int]bool{}
		}
		r.fed[f][c.spans[k][0]] = true
	}
}

// inRoutes reports whether one of an argument's values, its unknown parts
// as {x}, is in one of the routes.
func inRoutes(vals, paths []string) bool {
	for _, v := range vals {
		v, _, _ = strings.Cut(v, "?")
		v, _, _ = strings.Cut(v, "#")
		v = strings.NewReplacer(unknown, "{x}", unknownParam, "{x}", absent, "").Replace(v)
		if len(strings.Trim(v, "/{}x")) < 2 {
			continue // no text of its own to find
		}
		for _, p := range paths {
			if strings.Contains(p, v) {
				return true
			}
		}
	}
	return false
}

// body records the requests and calls in a function's body. It returns
// false if ctx is done first.
func (r *resolver) body(fns map[fnKey]*fn, g *fn) bool {
	f := g.u.f
	for i := g.u.lo; i < g.u.hi; i++ {
		if r.ctx.Err() != nil {
			return false
		}
		if f.at(i-1).p("(") || f.at(i-1).p(",") || f.at(i-1).p(":") {
			if sk, ok := r.sinkIn(fns, g, i); ok {
				g.sinks = append(g.sinks, sk)
			}
		}
		if c, ok := callAt(f, i); ok {
			g.calls = append(g.calls, c)
		}
	}
	return true
}

// sinkIn reads a request at i whose address depends on how the function
// was called. The request goes through a client, fetch, or a function
// that forwards to fetch (with the method an options object bound to a
// name sets), and not through a function the scripts define, whose own
// requests are followed instead.
func (r *resolver) sinkIn(fns map[fnKey]*fn, g *fn, i int) (sink, bool) {
	f := g.u.f
	nodes, end := chain(f, i, g.u.hi)
	method, ok := r.sinkAt(f, i, end)
	fetches := ok && (f.at(i-2).id("fetch") || f.at(i-2).id("$fetch"))
	if !ok && r.callsFetch(fns, f, i) {
		method, ok, fetches = fetchMethod(f, end), true, true
	}
	if !ok || nodes == nil || !g.depends(nodes, f.unitAt(i)) || r.callsKnown(fns, f, i) {
		return sink{}, false
	}
	if f.at(i-1).p(":") && r.toFunction(fns, f, int(f.encl[i])) {
		return sink{}, false // {url} handed to a function the scripts define: read there
	}
	sk := sink{nodes: nodes, at: i, method: method}
	if p := f.at(end + 1).v; fetches && f.at(end).p(",") && f.at(end+1).k == kID && f.at(end+2).p(")") && slices.Contains(g.params, p) {
		sk.method, sk.opts = "", p // fetch(url, opts): opts as each call passes it
	} else if parts, p, ok := spreadOptions(f, end, g.params); fetches && ok {
		// fetch(url, {...opts, headers}): the same, but read in order with
		// what is written and spread around it
		sk.method, sk.opts, sk.parts = "", p, parts
	} else if says, named := optionsNamed(f, end); fetches && named {
		sk.method, sk.says = "", says
	} else if e := int(f.encl[i]); method == "" && f.at(i-1).p(":") && e >= 0 && f.ts[e].p("{") {
		sk.says = methodIn(f, e, "method", "type").at // {url, method: m}: m is read per call
	} else if method == "" {
		sk.says = optionSaid(f, end, "method") // {method: m}: m is read per call
	}
	return sk, true
}

// spreadOptions reads an options object after the comma at end that
// spreads a parameter of the function - {...opts, onRequest() {}} sends
// what opts says, as opts itself would - as the parts that set its method,
// in order, and names the parameter.
func spreadOptions(f *file, end int, params []string) ([]optPart, string, bool) {
	if !f.at(end).p(",") || !f.at(end+1).p("{") {
		return nil, "", false
	}
	open := end + 1
	shut := f.closing(open)
	var parts []optPart
	param := ""
	for k := open + 1; k < shut; k = exprEnd2(f, k, shut) + 1 {
		stop := exprEnd2(f, k, shut)
		switch t := f.at(k); {
		case t.p("...") && f.at(k+1).k == kID && slices.Contains(params, f.at(k+1).v) && stop == k+2:
			parts = append(parts, optPart{kind: 'p', name: f.at(k + 1).v})
			if param == "" {
				param = f.at(k + 1).v
			}
		case t.p("..."):
			parts = append(parts, optPart{kind: 'o', at: span{k + 1, stop}})
		case (t.id("method") || t.is(kStr, "method")) && f.at(k+1).p(":"):
			parts = append(parts, optPart{kind: 'm', at: span{k + 2, stop}})
		case t.id("method") && stop == k+1:
			parts = append(parts, optPart{kind: 'm', at: span{k, k + 1}}) // {method}: the name's value
		}
	}
	return parts, param, param != ""
}

// partsMethods reads the method a spread options object sends for the call
// being read: each part in order, the last that sets it winning. A part
// whose value is unknown leaves the method unknown until a later one sets
// it; options that end with none set send GET.
func (r *resolver) partsMethods(f *file, s sink, at *unit) []string {
	vals, known := []string{absent}, true
	for _, p := range s.parts {
		switch p.kind {
		case 'm':
			vals = r.methodChoice(at, f, p.at.lo, p.at.hi, s.at)
			known = vals != nil
		case 'p':
			vals, known = r.spreadParam(p.name, vals, known)
		case 'o':
			vals, known = r.spreadOther(at, f, p.at, s.at, vals, known)
		}
	}
	if !known {
		return []string{""}
	}
	return httpMethods(vals)
}

// spreadParam is what spreading the parameter name does to the method:
// nothing where the call passed none or options that set none, the
// options' method where they set one, and unknown where they are unknown.
func (r *resolver) spreadParam(name string, vals []string, known bool) ([]string, bool) {
	said := r.env.vals[name+".method"]
	switch {
	case slices.Equal(r.env.vals[name], []string{absent}), all(said, absent):
		return vals, known
	case said == nil || slices.Contains(said, unknownParam):
		return nil, false
	}
	return said, true
}

// spreadOther is what spreading the expression at sp does to the method: a
// parameter's options as for the options parameter; an object bound once
// sets its method or leaves it; a choice of two object literals gives what
// each would; anything else leaves it unknown.
func (r *resolver) spreadOther(at *unit, f *file, sp span, pos int, vals []string, known bool) ([]string, bool) {
	ts := f.ts
	if sp.hi == sp.lo+1 && ts[sp.lo].k == kID {
		name := ts[sp.lo].v
		if _, given := r.env.vals[name]; given {
			return r.spreadParam(name, vals, known)
		}
		o := at.owner(name)
		if o == nil || o.bound[name] != 1 {
			return nil, false
		}
		obj, ok := o.objects[name]
		if !ok {
			return nil, false
		}
		m, has := obj["method"]
		if !has {
			return vals, known
		}
		if v, ok := m.(string); ok {
			return []string{v}, true
		}
		return nil, false
	}
	if ts[sp.lo].p("(") && f.closing(sp.lo) == sp.hi-1 {
		return r.spreadChoice(at, f, span{sp.lo + 1, sp.hi - 1}, pos, vals, known)
	}
	return nil, false
}

// spreadChoice is what spreading (c ? {...} : {...}) does to the method:
// what each object literal would, together.
func (r *resolver) spreadChoice(at *unit, f *file, in span, pos int, vals []string, known bool) ([]string, bool) {
	ts := f.ts
	q := topLevel(ts, in.lo, in.hi, "?")
	if q < 0 {
		return nil, false
	}
	c := topLevel(ts, q+1, in.hi, ":")
	if c < 0 {
		return nil, false
	}
	var out []string
	for _, b := range []span{{q + 1, c}, {c + 1, in.hi}} {
		if !ts[b.lo].p("{") || f.closing(b.lo) != b.hi-1 {
			return nil, false
		}
		m := methodIn(f, b.lo, "method")
		switch {
		case m.at.hi > m.at.lo:
			v := r.methodChoice(at, f, m.at.lo, m.at.hi, pos)
			if v == nil {
				return nil, false
			}
			out = append(out, v...)
		case m.decided, !known:
			return nil, false // a spread of its own, or a method unknown before
		default:
			out = append(out, vals...)
		}
	}
	return out, true
}

// methodChoice evaluates a method's value: each branch of a choice, and
// undefined, void 0 or null as no method, which sends GET.
func (r *resolver) methodChoice(u *unit, f *file, s, e, at int) []string {
	if s >= e {
		return nil
	}
	ts := f.ts
	if q := topLevel(ts, s, e, "?"); q >= 0 {
		c := topLevel(ts, q+1, e, ":")
		if c < 0 {
			return nil
		}
		a, b := r.methodChoice(u, f, q+1, c, at), r.methodChoice(u, f, c+1, e, at)
		if a == nil || b == nil {
			return nil
		}
		return capped(append(a, b...))
	}
	if unset(ts[s:e]) || e == s+1 && ts[s].id("null") {
		return []string{absent}
	}
	return r.expression(u, f, s, e, at, 0)
}

// optionSaid returns where the object literal after the comma at end sets
// key, when the value is an expression to evaluate rather than a string.
func optionSaid(f *file, end int, key string) span {
	if !f.at(end).p(",") || !f.at(end+1).p("{") {
		return span{}
	}
	return methodIn(f, end+1, key).at
}

// givenBy evaluates a call's arguments where the call is made.
func (r *resolver) givenBy(f *file, u *unit, c call) given {
	in := given{vals: make([][]string, len(c.args)), objs: make([]*objectArg, len(c.args))}
	for k, a := range c.args {
		in.vals[k], _ = r.evaluate(u, a, c.at, 0, true)
		s := c.spans[k]
		if in.vals[k] == nil && s[0] < s[1] {
			// c ? a : b, x || y: an expression, not a concatenation
			in.vals[k] = r.expression(u, f, s[0], s[1], c.at, 0)
		}
		if f.at(s[0]).p("{") && f.closing(s[0]) == s[1]-1 {
			in.objs[k] = r.objectArgAt(f, u, s[0], c.at)
		}
	}
	return in
}

// objectArgAt reads an object literal passed as an argument at open.
func (r *resolver) objectArgAt(f *file, u *unit, open, at int) *objectArg {
	end := f.closing(open)
	o := &objectArg{members: map[string][]string{}}
	for k := open + 1; k < end; {
		stop := exprEnd2(f, k, end)
		key := f.at(k)
		switch {
		case key.p("..."):
			o.spread = true
		case (key.k == kID || key.k == kStr) && f.at(k+1).p(":"):
			v := r.expression(u, f, k+2, stop, at, 0)
			if key.v == "method" {
				v = r.methodChoice(u, f, k+2, stop, at)
			}
			if v == nil {
				v = []string{unknownParam}
			}
			o.members[key.v] = v
			if key.v == "method" && f.at(k+2).k == kStr && stop == k+3 {
				o.method = httpMethod(f.at(k + 2).v)
			}
			if key.v == "method" && f.at(k+2).k == kTpl && len(f.at(k+2).parts()) == 1 && stop == k+3 {
				o.method = httpMethod(f.at(k + 2).parts()[0].s)
			}
		case key.k == kID && stop == k+1:
			// {path}: the member is the name
			v, _ := r.evaluate(u, []node{{k: 'r', names: []string{key.v}}}, at, 0, true)
			if v == nil {
				v = []string{unknownParam}
			}
			o.members[key.v] = v
		}
		k = stop + 1
	}
	return o
}

// within reports whether a call in scope u forwards what an enclosing
// function was given: an argument uses a name that function binds.
func within(byScope map[*unit]*fn, u *unit, c call) bool {
	for s := u; s != nil; s = s.parent {
		g := byScope[s]
		if g == nil {
			continue
		}
		for _, a := range c.args {
			if g.depends(a, u) {
				return true
			}
		}
		for _, sp := range c.spans {
			for _, t := range s.f.ts[sp[0]:sp[1]] {
				if t.k == kID && g.u.tally.given[t.v] > 0 && s.f.unitAt(sp[0]).owner(t.v) == g.u {
					return true
				}
			}
		}
	}
	return false
}

// callee returns the key a call's function is defined under: the key
// itself; for an imported name, the exported name in the exporting unit;
// for a method called on this that the class does not define, the class
// it extends.
func (r *resolver) callee(k fnKey) fnKey {
	head, member := cutDot(k.name)
	if k.u == nil {
		return k
	}
	if imp, ok := k.u.imports[head]; ok && k.cls == 0 {
		name := imp.name
		if imp.ns {
			if member == "" {
				return k
			}
			name, member = cutDot(member)
		}
		for range maxDepth {
			m, ok := r.units[imp.mod]
			if !ok {
				return k
			}
			e, ok := m.exports[name]
			if !ok {
				return k
			}
			if e.mod != "" {
				imp.mod, name = e.mod, e.name
				continue
			}
			if member != "" {
				return fnKey{u: m, name: e.local + "." + member}
			}
			return fnKey{u: m, name: e.local}
		}
	}
	return k
}

// inherited returns the key of a method a class inherits, following the
// class chain up to maxCalls deep.
func (r *resolver) inherited(fns map[fnKey]*fn, k fnKey) fnKey {
	for depth := 0; depth < maxCalls && k.cls != 0; depth++ {
		if _, ok := fns[k]; ok {
			return k
		}
		c := k.f.classOf(k.cls)
		if c == nil || c.super == "" {
			return k
		}
		s := k.f.className(c.super)
		if s == nil {
			return k
		}
		k.cls = s.lo
	}
	return k
}

func cutDot(s string) (string, string) {
	head, rest, _ := strings.Cut(s, ".")
	return head, rest
}

// fill substitutes a call's arguments into the function's requests and
// into the calls it makes in turn.
func (r *resolver) fill(fns map[fnKey]*fn, g *fn, in given, emit func(*file, int, string, string, []string), filled map[*file]map[int]bool, depth int) {
	if depth >= maxCalls || r.over() {
		return
	}
	// a function sends the same requests for the same arguments, so read
	// it again only to go deeper than before. A nested function also reads
	// its enclosing function's parameters, so it is read for every call.
	key, pure := fillKey{g: g, in: in.String()}, !g.nested()
	if left := maxCalls - depth; pure {
		if done, ok := r.filled[key]; ok && done >= left {
			return
		}
		r.filled[key] = left
	}
	if depth == 0 {
		r.fills = 0
	}
	if r.fills++; r.fills > maxFills {
		return
	}
	if r.fillsLeft--; r.fillsLeft < 0 {
		return // total calls followed are capped by script size
	}
	env, method := g.env(in)
	// a parameter not passed takes its default, if any, evaluated in the
	// function's enclosing scope before the body is read
	for _, p := range g.defaultOrder() {
		d := g.defaults[p]
		if all(env[p], absent) {
			if v := r.expression(g.u.parent, g.u.f, d.lo, d.hi, d.lo, 0); v != nil {
				env[p] = v
			}
		}
	}
	saved := r.env
	r.env = &scope{u: g.u, vals: env, up: saved}
	defer func() { r.env = saved }()
	for _, s := range g.sinks {
		r.send(g, s, method, emit, filled)
	}
	for _, c := range g.calls {
		inner := fns[r.inherited(fns, r.callee(c.key))]
		if inner == nil || inner == g {
			continue
		}
		var paths []string
		counted := func(f *file, at int, path, method string, query []string) {
			paths = append(paths, path)
			emit(f, at, path, method, query)
		}
		in := r.givenBy(g.u.f, g.u.f.unitAt(c.at), c)
		r.fill(fns, inner, in, counted, filled, depth+1)
		r.feeds(g.u.f, c, in, paths)
	}
}

// send evaluates a function's request for the call being read: its
// addresses, through a client's base or the scripts' URL rewriting if
// any, and its method: its own, the one a named options object sets, or
// the one the call's object argument sets.
func (r *resolver) send(g *fn, s sink, method string, emit func(*file, int, string, string, []string), filled map[*file]map[int]bool) {
	at := g.u.f.unitAt(s.at)
	v, n := r.evaluate(at, s.nodes, s.at, 0, false)
	key, base := r.baseAt(r.clients, g.u.f, at, s.at)
	if made, found := r.madeAt(at, g.u.f, s.at); base == nil && found {
		if made == nil {
			return // x.create({baseURL: unknown}).get(path)
		}
		key, base = "", made
	}
	if v != nil && base != nil {
		var routed bool
		v, routed = joinBase(base, v)
		n++
		if routed && key != "" {
			r.used[key] = true
		}
	} else if w := r.rewritten(g.u.f, s.at, v); v != nil && w != nil && !r.dropsLead(at, s.nodes, s.at) {
		v, n = w, n+1
	} else if r.unread(g.u.f, s.at) {
		return // a client whose base is set where it cannot be read
	} else if r.dropsLead(at, s.nodes, s.at) {
		return // window.BASE + path: a base that cannot be read
	}
	if v == nil || n == 0 {
		return
	}
	ms := r.sinkMethods(g, s, at, method)
	for _, x := range v {
		if p := shape(x); p != "" {
			for _, m := range ms {
				emit(g.u.f, s.at, p, m, queryNames(x))
			}
			filled[g.u.f][s.at] = true
		}
	}
}

// sinkMethods returns the methods a function's request is sent with for
// the call being read: its own, what the options the call passes say (a
// choice of methods sends each), the method an options object sets, or
// the one the call's object argument sets.
func (r *resolver) sinkMethods(g *fn, s sink, at *unit, method string) []string {
	ms := []string{s.method}
	if len(s.parts) > 0 && r.env != nil {
		ms = r.partsMethods(g.u.f, s, at)
	} else if s.method == "" && s.opts != "" && r.env != nil {
		switch said := r.env.vals[s.opts+".method"]; {
		case slices.Equal(said, []string{absent}) && s.says.hi <= s.says.lo:
			ms = []string{"GET"} // options that set no method
		case slices.Equal(said, []string{absent}):
			// the method written before the spread, read below
		case len(said) > 0:
			ms = httpMethods(said)
		case slices.Equal(r.env.vals[s.opts], []string{absent}):
			ms = []string{"GET"} // fetch(url) with no options
		}
	}
	if ms[0] == "" && s.says.hi > s.says.lo {
		if said := r.expression(at, g.u.f, s.says.lo, s.says.hi, s.at, 0); len(said) == 1 {
			ms = []string{httpMethod(said[0])}
		}
	}
	if len(ms) == 1 && ms[0] == "" {
		ms = []string{method}
	}
	return ms
}

// httpMethods reads each value as a method; one that is no method leaves
// the request's method unknown.
func httpMethods(vals []string) []string {
	var out []string
	for _, v := range vals {
		m := httpMethod(v)
		if v == absent {
			m = "GET" // no method: fetch's own
		}
		if m == "" {
			return []string{""}
		}
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// param puts in env what the call gives the parameter p at k: its value,
// the members of an object passed, and what the body writes to its method.
func (g *fn) param(env map[string][]string, in given, k int, p string) {
	have := in.vals != nil && k < len(in.vals)
	fixed := g.u.bound[p] == 1 || g.isDefaulted(p)
	switch {
	case p == "":
		return
	case !fixed:
		env[p] = []string{unknownParam}
		return
	case in.vals != nil && k >= len(in.vals):
		env[p] = []string{absent}
	case have && in.vals[k] != nil:
		env[p] = in.vals[k]
	default:
		env[p] = []string{unknownParam}
	}
	if have && in.objs[k] != nil {
		members(env, p, in.objs[k])
	}
	written(env, p, g.methodWrites(p))
}

// written applies what the body writes to an options parameter's method,
// in order, to what the call gave: a value written stands; a fallback
// stands where the call set none; a write that cannot be read leaves the
// method unknown, so that none is printed rather than a wrong one.
func written(env map[string][]string, p string, writes []methodWrite) {
	if len(writes) == 0 {
		return
	}
	cur := env[p+".method"]
	if cur == nil && slices.Equal(env[p], []string{absent}) {
		cur = []string{absent} // no options passed: no method set
	}
	for _, w := range writes {
		switch w.kind {
		case '=':
			cur = []string{w.value}
		case '|':
			if slices.Equal(cur, []string{absent}) {
				cur = []string{w.value}
			}
		default:
			cur = nil
		}
	}
	if cur == nil {
		cur = []string{unknownParam}
	}
	env[p+".method"] = cur
}

// members puts o.url and the like in env, read where an object literal
// was passed as o. A literal that sets no method leaves o.method undefined.
func members(env map[string][]string, p string, o *objectArg) {
	for m, v := range o.members {
		env[p+"."+m] = v
	}
	if _, set := o.members["method"]; !set && !o.spread {
		env[p+".method"] = []string{absent}
	}
}

// env returns the values a call gives the function's parameters, and the
// method an object argument sets. A parameter the body assigns again is
// not fixed by the call, so it is unknown; one not passed is undefined;
// one whose value is unknown is an unknown parameter.
func (g *fn) env(in given) (map[string][]string, string) {
	env := map[string][]string{}
	method := ""
	have := func(k int) bool { return in.vals != nil && k < len(in.vals) }
	for k, p := range g.params {
		g.param(env, in, k, p)
	}
	said := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(g.patterns)) {
		members := g.patterns[k]
		var o *objectArg
		if have(k) {
			o = in.objs[k]
		}
		if o != nil && o.method != "" {
			said[o.method] = true
		}
		for member, name := range members {
			switch {
			case g.u.bound[name] != 1:
				env[name] = []string{unknownParam}
			case o != nil && o.members[member] != nil:
				env[name] = o.members[member]
			case o != nil && !o.spread || in.vals != nil && k >= len(in.vals):
				env[name] = []string{absent}
			default:
				env[name] = []string{unknownParam}
			}
		}
	}
	if len(said) == 1 {
		// one method among the objects passed sets it; two set none
		for m := range said {
			method = m
		}
	}
	return env, method
}

// defaulted reports whether every assignment to the parameter name in u
// only gives it a default where the call gave none - name = name || {},
// name = name ?? {}, name ||= {}, name ??= {}, if (!name) name = {} - an
// object that sets no method: where the call gives one, its value stands.
func defaulted(u *unit, name string) bool {
	f := u.f
	n := 0
	for _, i32 := range u.toks {
		i := int(i32)
		if !f.ts[i].id(name) || f.at(i-1).p(".") || f.at(i-1).p("?.") {
			continue
		}
		switch next := f.at(i + 1); {
		case next.p("||=") || next.p("??="):
			if !emptyOptions(f, i+2) {
				return false
			}
		case next.p("="):
			or := f.at(i+2).id(name) && (f.at(i+3).p("||") || f.at(i+3).p("??")) && emptyOptions(f, i+4)
			guarded := f.at(i-1).p(")") && f.at(i-2).id(name) && f.at(i-3).p("!") && f.at(i-4).p("(") && f.at(i-5).id("if") && emptyOptions(f, i+2)
			if !or && !guarded {
				return false
			}
		default:
			continue
		}
		n++
	}
	return n > 0 && u.bound[name] <= n+1
}

// emptyOptions reports whether the expression at i is an object literal,
// ending its statement, that sets no method.
func emptyOptions(f *file, i int) bool {
	if !f.at(i).p("{") {
		return false
	}
	end := f.closing(i)
	if after := f.at(end + 1); !after.p(";") && !after.p("}") && !after.p(",") && !after.p(")") && after.k != kID {
		return false
	}
	for j := i + 1; j < end; j++ {
		if int(f.encl[j]) != i {
			continue
		}
		if t := f.ts[j]; (t.id("method") || t.is(kStr, "method")) && (f.at(j+1).p(":") || f.at(j+1).p(",") || f.at(j+1).p("}")) {
			return false
		}
		if f.ts[j].p("...") {
			return false
		}
	}
	return true
}

// scope holds the values a call gave a function's parameters while its
// body is read.
type scope struct {
	u    *unit
	vals map[string][]string
	up   *scope
}

// depends reports whether an address, read in scope at, depends on how
// the function was called: it uses a name bound in the function or a
// scope nested in it.
func (g *fn) depends(nodes []node, at *unit) bool {
	for _, n := range nodes {
		switch n.k {
		case 'r':
			if g.binds(at, n.names[0]) {
				return true
			}
		case 'g':
			if g.depends(n.group, at) {
				return true
			}
		case 'x':
			if g.bindsAny(at, n.f.ts[n.lo:n.hi]) {
				return true
			}
		case 't':
			for _, p := range n.parts {
				if p.expr && g.bindsAny(at, lex(p.s, exprTokens)) {
					return true
				}
			}
		}
	}
	return false
}

// binds reports whether a name used in scope at is bound in the function
// or a scope nested in it.
func (g *fn) binds(at *unit, name string) bool {
	return g.u.holds(at.owner(name))
}

// bindsAny reports whether any name in ts is bound by the function.
func (g *fn) bindsAny(at *unit, ts []tok) bool {
	for _, t := range ts {
		if t.k == kID && t.v != "this" && g.binds(at, t.v) {
			return true
		}
	}
	return false
}

// callsKnown reports whether the request at i calls a function the
// scripts define (x.get(...) where x.get is one) rather than a client.
// Its address is then followed into that function instead.
func (r *resolver) callsKnown(fns map[fnKey]*fn, f *file, i int) bool {
	g := r.calledAt(fns, f, i)
	return g != nil && !g.fetch
}

// callsFetch reports whether the call whose first argument is at i calls
// a function that forwards its arguments to fetch.
func (r *resolver) callsFetch(fns map[fnKey]*fn, f *file, i int) bool {
	g := r.calledAt(fns, f, i)
	return g != nil && g.fetch
}

// calledAt returns the function called by the call whose first argument
// is at i.
func (r *resolver) calledAt(fns map[fnKey]*fn, f *file, i int) *fn {
	if !f.at(i - 1).p("(") {
		return nil
	}
	if f.at(i-3).p(".") && f.at(i-4).p(")") && f.at(int(f.pair[i-4])-2).id("new") {
		// new C(...).method(: a method of a class the scripts define
		if cf, c := r.classNamed(f, int(f.pair[i-4])-1); c != nil {
			if g, known := fns[r.inherited(fns, fnKey{f: cf, name: f.at(i - 2).v, cls: c.lo})]; known {
				return g
			}
		}
	}
	for _, back := range []int{2, 4, 6} {
		if c, ok := callAt(f, i-back); ok && c.at == i-back {
			if g, known := fns[r.inherited(fns, r.callee(c.key))]; known {
				return g
			}
		}
	}
	return nil
}

// optionsNamed reads fetch(address, name) where name is bound in an
// enclosing scope to an object literal, and returns where its method
// member is, for evaluation per call. A name that is no such object sets
// no method.
func optionsNamed(f *file, end int) (span, bool) {
	if !f.at(end).p(",") || f.at(end+1).k != kID || !f.at(end+2).p(")") && !f.at(end+2).p(",") {
		return span{}, false
	}
	name := f.at(end + 1).v
	o := f.unitAt(end + 1).owner(name)
	if o == nil {
		return span{}, true
	}
	v, ok := o.tally.value[name]
	if !ok || o.bound[name] != 1 || !f.at(v.lo).p("{") {
		return span{}, true
	}
	obj := f.closing(v.lo)
	for j := v.lo + 1; j < obj; j++ {
		if (f.at(j).id("method") || f.at(j).is(kStr, "method")) && f.at(j+1).p(":") && int(f.encl[j]) == v.lo {
			return span{j + 2, exprEnd2(f, j+2, obj)}, true
		}
	}
	return span{}, true // no method set: GET, unless something adds one
}

// chained returns the method of a request written as
// client.url(path).delete(): the call at dot, ending at end, followed by
// a method call.
func chained(f *file, dot, end int) (string, bool) {
	if !f.at(dot).p(".") || !f.at(end).p(")") || !f.at(end+1).p(".") || !f.at(end+3).p("(") {
		return "", false
	}
	m, ok := methods[f.at(end+2).v]
	return m, ok && f.at(end+2).k == kID
}

// optionMethod returns the method the options after a call's first
// argument (ending at end) set as a literal: {method: "PUT"}, as fetch
// and every client that takes options write it.
func optionMethod(f *file, end int) (string, bool) {
	if !f.at(end).p(",") || !f.at(end+1).p("{") {
		return "", false
	}
	m := methodIn(f, end+1, "method").method
	return m, m != ""
}

// fetchMethod returns the method fetch(address, options) uses, where the
// address ends at end: GET without options, the method the options set,
// or "" if they do not set one as a string.
func fetchMethod(f *file, end int) string {
	if m, ok := option(f, end, "method"); ok {
		return m
	}
	if !f.at(end).p(",") {
		return "GET" // fetch defaults to GET
	}
	if at, named := optionsNamed(f, end); named {
		// options bound to a name: use the method if written as a literal
		if v := f.at(at.lo); at.hi == at.lo+1 && v.k == kStr {
			return httpMethod(v.v)
		}
	}
	return "" // options built another way: method unknown
}

// callAt reads a call at i: name(...), name.member(...) or
// this.member(...), with its arguments. The key comes from where the
// called name is bound.
func callAt(f *file, i int) (call, bool) {
	t := f.at(i)
	if t.k != kID || f.at(i-1).p(".") || f.at(i-1).p("?.") || f.at(i-1).id("function") {
		return call{}, false
	}
	var key fnKey
	var open int
	switch {
	case t.id("new") && f.at(i+1).k == kID && f.at(i+2).p("("):
		// new C(...).method(...): a method of a class the scripts define
		end := f.closing(i + 2)
		if !f.at(end+1).p(".") || f.at(end+2).k != kID || !f.at(end+3).p("(") {
			return call{}, false
		}
		c := f.className(f.at(i + 1).v)
		if c == nil {
			return call{}, false
		}
		key, open = fnKey{f: f, name: f.at(end + 2).v, cls: c.lo}, end+3
	case t.id("this") && f.at(i+1).p(".") && f.at(i+2).k == kID && f.at(i+3).p("("):
		c := f.top.classAt(i)
		if c == nil {
			return call{}, false
		}
		key, open = fnKey{f: f, name: f.at(i + 2).v, cls: c.lo}, i+3
	case !notNames[t.v] && f.at(i+1).p(".") && f.at(i+2).k == kID && f.at(i+3).p("("):
		o := f.unitAt(i).owner(t.v)
		if o == nil {
			return call{}, false
		}
		key, open = fnKey{u: o, name: t.v + "." + f.at(i+2).v}, i+3
	case !notNames[t.v] && f.at(i+1).p(".") && f.at(i+2).k == kID && f.at(i+3).p(".") && f.at(i+4).k == kID && f.at(i+5).p("("):
		// ns.A.get(...): a method of an object a module exports
		o := f.unitAt(i).owner(t.v)
		if o == nil || !o.imports[t.v].ns {
			return call{}, false
		}
		key, open = fnKey{u: o, name: t.v + "." + f.at(i+2).v + "." + f.at(i+4).v}, i+5
	case !notNames[t.v] && f.at(i+1).p("("):
		o := f.unitAt(i).owner(t.v)
		if o == nil {
			return call{}, false
		}
		key, open = fnKey{u: o, name: t.v}, i+1
	default:
		return call{}, false
	}
	end := f.closing(open)
	if f.at(end + 1).p("{") {
		return call{}, false // a definition, not a call
	}
	c := call{key: key, at: i}
	for k := open + 1; k < end; {
		stop := exprEnd2(f, k, end)
		nodes, at := chain(f, k, stop)
		if nodes == nil || at != stop {
			nodes = []node{{k: 'u'}}
		}
		c.args = append(c.args, nodes)
		c.spans = append(c.spans, [2]int{k, stop})
		k = stop + 1
	}
	return c, true
}

// classNamed returns the class the name at i is bound to: one its file
// defines, or one a module in the scripts exports under the name it is
// imported by.
func (r *resolver) classNamed(f *file, i int) (*file, *class) {
	name := f.at(i).v
	if c := f.className(name); c != nil {
		return f, c
	}
	o := f.unitAt(i).owner(name)
	if o == nil {
		return nil, nil
	}
	imp, ok := o.imports[name]
	if !ok {
		return nil, nil
	}
	m, ok := r.units[imp.mod]
	if !ok {
		return nil, nil
	}
	local := imp.name
	if e, ok := m.exports[imp.name]; ok && e.local != "" && e.mod == "" {
		local = e.local
	}
	if c := m.f.className(local); c != nil {
		return m.f, c
	}
	return nil, nil
}
