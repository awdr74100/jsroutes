package jsroutes

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// HTTP clients with a base URL. A library's global client gets one through
// client.defaults.baseURL = base; an instance gets one through
// name = client.create({baseURL: base}), or prefixUrl and baseUrl in other
// libraries. A request through such a client (name.get(path),
// name({url: path}), name.request({url: path})) goes to the base joined
// with the path, unless the path is a full URL. A client is identified by
// its definition, followed through imports, not by the local name a
// module gives it.

var baseKeys = map[string]bool{"baseURL": true, "baseUrl": true, "prefixUrl": true, "prefix": true}

// clientsOf returns the base URLs of the clients the scripts create, by
// client key.
func (r *resolver) clientsOf(files []*file) map[string][]string {
	out := map[string][]string{}
	r.poisoned = map[string]bool{}
	r.runtime, r.tainted, r.forwarded = map[string]bool{}, map[string]bool{}, map[string]bool{}
	parents := map[string]string{}
	for _, f := range files {
		for i := range len(f.ts) {
			if r.ctx.Err() != nil {
				return out
			}
			r.collectClient(f, i, out, parents)
		}
	}
	// an instance made with no base of its own takes its maker's:
	// axios.create() copies axios.defaults
	for range maxDepth {
		for child, parent := range parents {
			switch {
			case r.poisoned[parent]:
				r.poisoned[child] = true
				// made from a client whose base is read at run time, with
				// no base of its own: its base is that one
				r.runtime[child] = r.runtime[child] || r.runtime[parent]
				r.tainted[child] = r.tainted[child] || r.tainted[parent]
			case out[child] == nil && out[parent] != nil:
				out[child] = out[parent]
				r.written[child] = r.written[parent]
			}
		}
	}
	// a base set to an unknown value could be anything, so no route goes
	// through that client
	for key := range r.poisoned {
		delete(out, key)
	}
	return out
}

// runtimeClient reports whether the request at i goes through a client
// whose base is set, under a base key, to a value read at run time - its
// own options' baseURL, x.create({baseURL}) where it is made and used, or
// a client set up that way - and through nothing that could change more
// than the base: no interceptor that sets the base, the url or the
// method, none on a field, and no rewriting of the scripts' requests not
// read. Such a request goes to that base and its path.
func (r *resolver) runtimeClient(u *unit, f *file, i, end int) bool {
	if r.rewriteUnknown && serviceRequest(f, i) {
		return false
	}
	if own, found := r.optionBase(u, f, i, end); found {
		return own == nil
	}
	if base, found := r.madeAt(f.unitAt(i), f, i); found {
		if base != nil {
			return false
		}
		key, derived := r.madeFrom(f, i)
		return !derived || r.runtimeOnly(key)
	}
	names, at := clientAt(f, i)
	if len(names) == 0 {
		return false
	}
	if names[0] == "this" && len(names) == 2 {
		if c := f.top.classAt(at); c != nil && c.hooked[names[1]] {
			return false // a field's interceptor: what it does is not read
		}
	}
	return r.runtimeOnly(r.clientKeyOf(f.unitAt(at), names, at))
}

// knownSender reports whether the request at i is sent by something known
// to send requests: fetch, XMLHttpRequest, EventSource and the like, a call
// given the request's method, or a verb method - get, post - of a client
// the scripts make with a factory (x.create, new C({baseURL})) or of a
// library's own global (axios.get). A verb method of anything else - a
// cache's get, a form's, a store's, a translation service's, a client
// handed in from outside - stores data as often as it sends it.
func (r *resolver) knownSender(f *file, i int) bool {
	switch prev := f.at(i - 1); {
	case prev.p("(") && f.at(i-2).k == kID && methods[f.at(i-2).v] != "" && (f.at(i-3).p(".") || f.at(i-3).p("?.")):
	case prev.p(":") && f.at(i-2).id("url"):
		e := int(f.encl[i])
		if e < 0 || !f.ts[e].p("{") || keyedMethod(f, e) != "" || verbCalled(f, e-1) == "" {
			return true // {url, method}, or one handed to a call that is not a verb
		}
	default:
		return true
	}
	if _, made := r.madeAt(f.unitAt(i), f, i); made {
		return true // x.create({...}).get(path)
	}
	names, at := clientAt(f, i)
	if len(names) == 0 {
		return false
	}
	if key := r.clientKeyOf(f.unitAt(at), names, at); r.clients[key] != nil || r.poisoned[key] {
		// a verb of a forwarding client takes the request's options, not
		// its address: get({url}), never get(url)
		return !r.forwarded[key] || f.at(i-1).p(":")
	}
	return len(names) == 1 && libraryClients[names[0]] && f.unitAt(at).owner(names[0]) == nil
}

// libraryClients are the globals HTTP client libraries put on the page,
// whose verb methods send requests.
var libraryClients = map[string]bool{"axios": true, "ky": true, "superagent": true, "$": true, "jQuery": true}

// runtimeOnly reports whether the client of key has a base read at run
// time and nothing else unknown.
func (r *resolver) runtimeOnly(key string) bool {
	return r.runtime[key] && !r.tainted[key]
}

// madeFrom returns the key of the client x of x.create(options).get(path)
// at i, and true, when the options name no base: the instance has x's.
func (r *resolver) madeFrom(f *file, i int) (string, bool) {
	k := int(f.pair[i-4])
	if f.at(k+1).p("{") && f.closing(k+1) == i-5 {
		if _, _, found := r.objectBase(f.unitAt(i), f, k+1); found {
			return "", false
		}
	}
	names, start := pathBefore(f, k-3)
	if names == nil {
		return "", false
	}
	return r.receiver(f.unitAt(i), names, start), true
}

// clientSetAt reads a client given a base at i, returning its key, its
// base and how the base is written. It recognizes
// client.defaults.baseURL = base, and name = client.create({baseURL:
// base}), including a class field set that way.
//
// A client set up with a base key whose value is unknown comes back with a
// key and no base. One made by x.create() with no base of its own comes
// back with no base and the key of x, its maker.
func (r *resolver) clientSetAt(f *file, i int) (key string, base []string, w *baseForm, maker string) {
	u := f.unitAt(i)
	names, j := memberPath(f, i)
	if n := len(names); n >= 3 && names[n-2] == "defaults" && baseKeys[names[n-1]] && inPattern(f, i) {
		// [c.defaults.baseURL] = v: a base the pattern gives is not read
		return r.receiver(u, names[:n-2], i), nil, nil, ""
	}
	if n := len(names); n >= 3 && names[n-2] == "defaults" && baseKeys[names[n-1]] && f.at(j).p("=") {
		end := exprEnd2(f, j+1, len(f.ts))
		return r.receiver(u, names[:n-2], i), r.expression(u, f, j+1, end, i, 0), baseFormAt(u, f, j+1, end), ""
	}
	if len(names) != 1 || !f.at(j).p("=") {
		return "", nil, nil, ""
	}
	// created by a call, the last one in the assigned expression, whatever
	// is called (including a function a bundle inlined), given a base:
	// x.create({baseURL}), createClient({baseUrl}), new C({prefix}), or
	// just an address: wretch("/api")
	rhsEnd := exprEnd2(f, j+1, len(f.ts))
	k := int(f.pair[max(rhsEnd-1, 0)])
	if !f.at(rhsEnd-1).p(")") || k <= j+1 || topLevel(f, j+1, rhsEnd, "?") >= 0 || arrowAt(f, j+1) {
		return "", nil, nil, "" // a function is not a client, and neither is a choice of two
	}
	if callee := f.at(k - 1); callee.k == kID && (methods[callee.v] != "" || callee.v == "fetch" || callee.v == "$fetch") {
		return "", nil, nil, "" // a request, not a client: x = api.get("/users")
	}
	if f.at(k-1).k == kID && f.at(k-2).id("new") && k-2 == j+1 {
		if _, c := r.classNamed(f, k-1); c != nil {
			return "", nil, nil, "" // an instance of a class the scripts define: its methods are read
		}
	}
	whole := f.at(k+1).p("{") && f.closing(k+1) == rhsEnd-2
	named, own := r.boundOptions(f, u, k, rhsEnd)
	if whole || named >= 0 || k+2 == rhsEnd {
		var found bool
		switch {
		case whole:
			base, w, found = r.objectBase(u, f, k+1)
		case named >= 0:
			// options bound to a name first - o = {baseUrl}, api = make(o) -
			// read as if written in the call, one level deep, as
			// unreadBinding looks
			base, w, found = r.objectBase(own, f, named)
		}
		key := r.clientKey(f, u, i)
		if !found {
			if f.at(k-1).id("create") && f.at(k-2).p(".") {
				// x.create({timeout}) or x.create(): x's base, if it has one
				names, start := pathBefore(f, k-3)
				return key, nil, nil, r.receiver(u, names, start)
			}
			return "", nil, nil, ""
		}
		return key, base, w, ""
	}
	end := rhsEnd - 1
	if exprEnd2(f, k+1, end) != end || holdsFunction(f, k+1, end) {
		return "", nil, nil, ""
	}
	base = r.expression(u, f, k+1, end, i, 0)
	if len(base) == 0 || !addresses(base) {
		return "", nil, nil, ""
	}
	return r.clientKey(f, u, i), base, baseFormAt(u, f, k+1, end), ""
}

// boundOptions returns where the object literal starts that the call whose
// parenthesis is at k is given by name alone - make(o), with o bound once
// to {...} that keep their base (baseKept) - and the unit that binds it;
// -1 for any other argument.
func (r *resolver) boundOptions(f *file, u *unit, k, rhsEnd int) (int, *unit) {
	arg := f.at(k + 1)
	if k+3 != rhsEnd || arg.k != kID {
		return -1, nil
	}
	o := u.owner(arg.v)
	if o == nil || o.f != f || o.bound[arg.v] != 1 || !r.baseKept(o, arg.v, k+1) {
		return -1, nil
	}
	sp, ok := o.names[arg.v]
	if !ok {
		sp, ok = o.tally.value[arg.v] // as holdsBase reads it
	}
	if !ok || !f.at(sp.lo).p("{") || f.closing(sp.lo) != sp.hi-1 {
		return -1, nil
	}
	return sp.lo, o
}

// baseForm records how a client's base is written when it is one literal
// or one name. Once the client sends a route, that literal or name is
// part of a route, not a route of its own.
type baseForm struct {
	literal string
	name    memoKey
	isName  bool
	expr    *file // or an expression - a concatenation, a template - at lo
	lo      int
}

func baseFormAt(u *unit, f *file, lo, hi int) *baseForm {
	if hi <= lo {
		return nil
	}
	t := f.at(lo)
	if hi == lo+1 {
		if s, ok := literalKey(t); ok {
			if t.k == kTpl {
				return &baseForm{literal: s, expr: f, lo: lo} // a template is both
			}
			return &baseForm{literal: s}
		}
		if t.k == kID {
			if o := u.owner(t.v); o != nil {
				return &baseForm{name: memoKey{u: o, name: t.v}, isName: true}
			}
			return nil
		}
	}
	return &baseForm{expr: f, lo: lo}
}

// optionBase returns the base set in a request's own options: {baseURL:
// API}. A verb that sends data takes its body second and its options
// third - x.post(url, body, options) - and a body that holds a base key
// holds data, unless it is all options: ky.post(url, {prefixUrl, json}).
func (r *resolver) optionBase(u *unit, f *file, i, end int) (base []string, found bool) {
	if f.at(end).p(",") && dataVerb(f, i) {
		second := exprEnd2(f, end+1, f.closing(int(f.encl[i])))
		switch {
		case f.at(second).p(",") && f.at(second+1).p("{"):
			base, _, found = r.objectBase(u, f, second+1)
		case f.at(end+1).p("{") && allOptions(f, end+1) && optionsBeyondBase(f, end+1):
			base, _, found = r.objectBase(u, f, end+1)
		}
		return base, found
	}
	switch {
	case f.at(end).p(",") && f.at(end+1).p("{"):
		base, _, found = r.objectBase(u, f, end+1)
	case f.at(i-1).p(":") && f.at(i-2).id("url"):
		// a request described whole: {url, baseURL}
		if e := int(f.encl[i]); e >= 0 && f.ts[e].p("{") {
			// read once per object: one object can hold many addresses
			k := objectPos{f, e}
			c, ok := r.ownBases[k]
			if !ok {
				c.base, _, c.found = r.objectBase(u, f, e)
				r.ownBases[k] = c
			}
			base, found = c.base, c.found
		}
	}
	return base, found
}

// dataVerb reports whether the address at i is the first argument of a
// verb that sends data: x.post, x.put, x.patch.
func dataVerb(f *file, i int) bool {
	if !f.at(i-1).p("(") || !f.at(i-3).p(".") && !f.at(i-3).p("?.") {
		return false
	}
	switch methods[f.at(i-2).v] {
	case "POST", "PUT", "PATCH":
		return true
	}
	return false
}

// optionsBeyondBase reports whether the object at open sets an option that
// is not a base: a body of {prefix} alone is data, {prefixUrl, json} is
// options.
func optionsBeyondBase(f *file, open int) bool {
	return slices.ContainsFunc(objectKeys(f, open), func(k string) bool { return !baseKeys[k] })
}

type objectPos struct {
	f    *file
	open int
}

type ownBase struct {
	base  []string
	found bool
}

// unread reports whether the receiver of the request at i is a client
// whose base is unknown: given a base set to a value that cannot be read
// (on a name, this.http or a prototype), or bound to a value built with
// options or a choice (x.create({...}), new C({...}), a ? b : c), or
// bound more than once. A path sent through it goes to an unknown base.
// A library's own object, imported or global, given no base is not such
// a client.
func (r *resolver) unread(f *file, i int) bool {
	if r.rewriteUnknown && serviceRequest(f, i) {
		return true // the scripts rewrite such requests in a way not read
	}
	if base, found := r.madeAt(f.unitAt(i), f, i); found {
		return base == nil
	}
	names, at := clientAt(f, i)
	if len(names) == 0 {
		return false
	}
	if r.poisoned[r.clientKeyOf(f.unitAt(at), names, at)] {
		return true
	}
	if names[0] == "this" {
		return r.unreadThis(f, at, names)
	}
	o := f.unitAt(at).owner(names[0])
	if o == nil {
		return false
	}
	if len(names) == 2 && r.memberInstance(o, names) {
		return true // m.x.get(path), m = {x: new C(...)}: C's method, not a client
	}
	if imp, ok := o.imports[names[0]]; ok && imp.mod != "" {
		return r.unreadExport(imp, names[1:])
	}
	return unreadBinding(o, names[0])
}

// memberInstance reports whether names[0].names[1] is a member of an
// object literal bound once in o whose value is new C(...) of a class the
// scripts define.
func (r *resolver) memberInstance(o *unit, names []string) bool {
	sp, ok := o.names[names[0]]
	if !ok {
		sp, ok = o.tally.value[names[0]]
	}
	f := o.f
	if !ok || o.bound[names[0]] != 1 || !f.at(sp.lo).p("{") || f.closing(sp.lo) != sp.hi-1 {
		return false
	}
	end := sp.hi - 1
	for m := sp.lo + 1; m < end; m = exprEnd2(f, m, end) + 1 {
		if key := f.at(m); (key.k == kID || key.k == kStr) && key.v == names[1] && f.at(m+1).p(":") {
			v := m + 2
			if f.at(v).id("new") && f.at(v+1).k == kID {
				_, c := r.classNamed(f, v+1)
				return c != nil
			}
			return false
		}
	}
	return false
}

// unreadThis is unread for a receiver on this, read with no instance: a
// field of the class, or of one it extends, made with x.create(options)
// whose base the reader cannot know without the instance - a constructor's
// parameter, a value it cannot read - and this itself in a class whose
// chain of classes runs past what is followed, where this.get(path) is a
// method further up, not a client. A field given a parameter whole - an
// injected client, as frameworks hand one in - is no such field.
func (r *resolver) unreadThis(f *file, at int, names []string) bool {
	cf, c := f, f.top.classAt(at)
	if c == nil {
		return false
	}
	if len(names) == 1 {
		for depth := 0; c != nil && c.super != ""; depth++ {
			if depth >= maxSupers {
				return true
			}
			cf, c = r.classByName(cf, cf.unitAt(c.lo-1), c.super)
		}
		return false
	}
	if len(names) != 2 {
		return false
	}
	if c.hooked[names[1]] {
		return true // an interceptor can send the request anywhere
	}
	for depth := 0; c != nil && depth <= maxSupers; depth++ {
		if sp, ok := c.fields[names[1]]; ok {
			if depth == 0 && sp.hi == sp.lo+1 && cf.at(sp.lo).k == kID {
				return r.givenBased(cf, c, names[1], sp.lo)
			}
			if !cf.at(sp.hi - 1).p(")") {
				return false
			}
			open := int(cf.pair[sp.hi-1])
			if open <= sp.lo || !makesClient(cf, open) {
				return false
			}
			_, known := r.madeClient(cf, open, nil, nil)
			return !known
		}
		if c.written[names[1]] || c.super == "" {
			return false
		}
		cf, c = r.classByName(cf, cf.unitAt(c.lo-1), c.super)
	}
	return false
}

// givenBased reports, for a field given the constructor's parameter at i
// - an injected client - whether the request, read with no instance, could
// go through clients of different bases, or one the reader cannot follow.
func (r *resolver) givenBased(cf *file, c *class, field string, i int) bool {
	_, ok := r.agreedClient(cf, c, field, i)
	return !ok
}

// agreedClient is the base of the client the field given the
// constructor's parameter at i holds, read with no instance. Only one
// answer is trusted, the one the inputs measured need: none, where the
// scripts make no instance of the class, as a framework makes services,
// or every instance they make is given the framework's own client - a
// parameter of a function only the framework calls - and is used only as
// instanceUses allows. A base passed by the scripts is never trusted: no
// input measured needs one, and each round of review found another way
// to change it. ok is false otherwise. It is read once for each field.
func (r *resolver) agreedClient(cf *file, c *class, field string, i int) ([]string, bool) {
	key := fieldKey{classKey{cf, c.lo}, field}
	if a, ok := r.agreed[key]; ok {
		return nil, a
	}
	if r.agreed == nil {
		r.agreed = map[fieldKey]bool{}
	}
	r.agreed[key] = false // asked again while it is read: unknown
	ok := r.agreeOn(cf, c, field, i)
	r.agreed[key] = ok
	return nil, ok
}

func (r *resolver) agreeOn(cf *file, c *class, field string, i int) bool {
	ctor := ctorUnit(cf, i, c)
	if ctor == nil {
		return true
	}
	param := cf.at(i).v
	k := ctor.paramIndex(param)
	if k < 0 || cf.unitAt(i).owner(param) != ctor {
		return true
	}
	info := r.classInfoOf(cf, c)
	if !info.safeFor(field) || !r.paramGiven(ctor, param, field) {
		return false
	}
	for _, at := range r.newCalls(cf)[c.lo] {
		if r.over() || !r.instanceSafe(cf, at, info, fieldKey{classKey{cf, c.lo}, field}) {
			return false
		}
		if a, passed := r.ctorArg(r.madeInstance(cf, at, c), k); passed && !r.frameworkClient(cf, a) {
			return false
		}
	}
	return true
}

// frameworkClient reports whether the client given at a is the
// framework's own: a parameter the reader reads as a client with no base
// (handedIn), whose base no script sets. The function may only hand it,
// whole, to constructors that keep it as it was given: any other use -
// a write to its defaults, an interceptor, a helper it is passed to - may
// set the base the instance sends through.
func (r *resolver) frameworkClient(f *file, a span) bool {
	if a.hi != a.lo+1 || f.at(a.lo).k != kID {
		return false
	}
	name := f.at(a.lo).v
	o := f.unitAt(a.lo).owner(name)
	if o == nil || !o.fn || !o.bindsParam(name) {
		return false
	}
	key := boundParam{o, name}
	if v, ok := r.framework[key]; ok {
		return v
	}
	if r.framework == nil {
		r.framework = map[boundParam]bool{}
	}
	r.framework[key] = false // asked again while it is read: unknown
	v := r.onlyConstructed(o, name)
	if v {
		base, known := r.clientOf(f, a, nil, nil, 0)
		v = known && base == nil
	}
	r.framework[key] = v
	return v
}

// boundParam names a parameter of a function.
type boundParam struct {
	u    *unit
	name string
}

// onlyConstructed reports whether every use of the parameter name of u,
// past its own declaration, is a whole argument of new C(...) for a class
// C whose constructor gives that argument whole to a field it keeps safe.
func (r *resolver) onlyConstructed(u *unit, name string) bool {
	f := u.f
	return r.everyUse(u, name, func(j int) bool {
		if j < u.def.lo {
			return true
		}
		open, ok := r.argOpen(f, j)
		if !ok || !f.at(open-2).id("new") || f.at(open-1).k != kID || f.at(open-3).p(".") {
			return false
		}
		cf, c := r.classNamed(f, open-1)
		if c == nil {
			return false
		}
		info := r.classInfoOf(cf, c)
		if !info.ok {
			return false
		}
		if info.ctor == nil {
			return true // no constructor of its own: the argument is not read
		}
		k := argIndex(f, open, j)
		if k >= len(info.ctor.def.params) || info.ctor.def.params[k] == "" {
			return false
		}
		param := info.ctor.def.params[k]
		field := ""
		kept := r.everyUse(info.ctor, param, func(i int) bool {
			if i < info.ctor.def.lo {
				return true
			}
			if fl := givenWhole(cf, i); fl != "" && (field == "" || field == fl) {
				field = fl
				return true
			}
			return false
		})
		return kept && (field == "" || info.safeFor(field))
	})
}

// argOpen returns the parenthesis of the call the name at j is a whole
// argument of: ( or , before it, ) or , after it.
func (r *resolver) argOpen(f *file, j int) (int, bool) {
	if next := f.at(j + 1); !next.p(")") && !next.p(",") {
		return 0, false
	}
	for k := j - 1; k >= 0; {
		if r.over() {
			return 0, false
		}
		t := f.at(k)
		switch {
		case t.p("("):
			return k, true
		case t.p(")") || t.p("]") || t.p("}"):
			p := int(f.pair[k])
			if p >= k {
				return 0, false
			}
			k = p - 1
		case t.p(";") || t.p("{") || t.p("["):
			return 0, false
		case k == j-1 && !t.p(","):
			return 0, false
		default:
			k--
		}
	}
	return 0, false
}

// givenWhole returns the field the name at i is given to as a statement
// of its own - this.field = name - or "".
func givenWhole(f *file, i int) string {
	if f.at(i-1).p("=") && f.at(i-2).k == kID && f.at(i-3).p(".") && f.at(i-4).id("this") && stmtEnd(f.at(i+1)) {
		return f.at(i - 2).v
	}
	return ""
}

// madeInstance is the instance new C(...) at at makes, one for every field read
// of it, so that its arguments are read apart once.
func (r *resolver) madeInstance(cf *file, at int, c *class) *instance {
	key := place{cf, at}
	if in, ok := r.newInsts[key]; ok {
		return in
	}
	in := &instance{f: cf, u: cf.unitAt(at), at: at, cf: cf, cls: c.lo}
	if r.newInsts == nil {
		r.newInsts = map[place]*instance{}
	}
	r.newInsts[key] = in
	return in
}

// fieldKey names a field of a class.
type fieldKey struct {
	cls  classKey
	name string
}

// The base of an injected client is trusted only where every way the
// client, the instance holding it and the class could reach other code
// is one the reader recognises as safe: an allowlist, not a list of
// escapes - each round of escapes found another shape. Every walk below
// counts a step of the work budget, and what each finds is kept, for a
// class, an instance, a name or a member name, so that none is walked
// twice.

// classInfo is what the allowlist reads of a class, once.
type classInfo struct {
	ok      bool            // the class itself: extends none, its name used safely, no dynamic code
	methods map[string]bool // its own instance methods, not accessors
	statics map[string]bool // its static methods
	members map[string]bool // every name it defines, or writes on this
	unsafe  map[string]bool // fields some use of this.name could change, as an injected client; "" for every field
	ctor    *unit           // its constructor
}

// safeFor reports whether the class keeps the client its constructor
// gives this.field as it was given.
func (c *classInfo) safeFor(field string) bool {
	return c.ok && !c.unsafe[""] && !c.unsafe[field]
}

// classInfoOf reads the class: it extends none; no with, eval or new
// Function in its file; where the scripts make one, its name is bound
// once, not exported nor a global another script names, and used only to
// make one (new C(...)) or call a static method it defines; its members
// are named, not computed; and every this in it is one of a few forms
// (thisUse). A class made nowhere is a framework's, which it is handed to
// however the framework asks.
func (r *resolver) classInfoOf(f *file, c *class) *classInfo {
	key := classKey{f, c.lo}
	if info, ok := r.classes[key]; ok {
		return info
	}
	info := &classInfo{methods: map[string]bool{}, statics: map[string]bool{}, members: map[string]bool{}, unsafe: map[string]bool{}}
	if r.classes == nil {
		r.classes = map[classKey]*classInfo{}
	}
	r.classes[key] = info // asked again while it is read: not safe
	computed := r.membersOf(f, c, info)
	ok := c.super == "" && c.name != "" && !computed && !r.dynamic(f)
	if ok && len(r.newCalls(f)[c.lo]) > 0 {
		// a classic script's global is not: any script, or code made from
		// a string, can reach it
		o := f.unitAt(c.lo - 1).owner(c.name)
		ok = o != nil && !classicTop(o) && o.bound[c.name] == 1 && !exports(o, c.name) &&
			r.everyUse(o, c.name, func(j int) bool {
				return newAt(f, j) || classNameAt(f, j) || staticCall(f, j, info.statics)
			})
	}
	if ok {
		r.thisUses(f, c, info)
	}
	info.ok = ok
	return info
}

// membersOf reads the members the class body defines: methods, static
// methods, accessors, fields, and the constructor. A member whose name is
// computed, or a field named like a method or an accessor, is reported:
// the field could be anything. It reports whether a name is computed.
func (r *resolver) membersOf(f *file, c *class, info *classInfo) bool {
	computed := false
	// the body's own tokens only: each bracket is stepped over whole, so
	// a class nested in a member is read when it is asked about, not here
	for j := c.lo; j < c.hi; j = stepOver(f, j) {
		if r.over() {
			return true
		}
		t, prev := f.ts[j], f.at(j-1)
		named := t.k == kID || t.k == kStr || t.k == kNum // get "h"(), 0() are named too
		switch {
		case t.p("[") && (prev.p("{") || prev.p(";") || prev.p("}") || prev.k == kID):
			computed = true // [k](){} or [k] = v
		case named && f.at(j+1).p("(") && f.at(f.closing(j+1)+1).p("{"):
			name := t.v
			if name == "constructor" {
				info.ctor = f.functions().at[j+1]
				continue // this.constructor is the class: no member of an instance's own
			}
			info.members[name] = true
			switch {
			case prev.id("get") || prev.id("set"):
				info.unsafe[name] = true // an accessor: this.name is what it returns
			case prev.id("static"):
				info.statics[name] = true
			default:
				info.methods[name] = true
				info.unsafe[name] = true // a field of a method's name is not the field
			}
		case named && (f.at(j+1).p("=") || f.at(j+1).p(";")) && (prev.p("{") || prev.p(";") || prev.p("}") || prev.id("static")):
			info.members[t.v] = true // a field declared
		}
	}
	return computed
}

// stepOver returns where the token after j starts, a bracket opened at j
// stepped over whole.
func stepOver(f *file, j int) int {
	if t := f.ts[j]; (t.p("(") || t.p("[") || t.p("{")) && f.closing(j) > j {
		return f.closing(j) + 1
	}
	return j + 1
}

// thisUses marks in info what each this in the class reaches. this.name
// - also this["name"], or a name written with escapes - is a name the
// class defines or writes on this; read as an injected client it must be
// used as fieldUseSafe says, or that field is unsafe. this alone may only
// declare a field, f(this, "name", void 0), as compilers write it;
// anything else - this handed on, this[k], this.constructor,
// this.prototype, this.__proto__ - makes every field unsafe. Every this
// in the body counts, a function's inside it too: none of the inputs
// measured needs one told apart.
func (r *resolver) thisUses(f *file, c *class, info *classInfo) {
	type use struct {
		j, at, end int
		name       string
		path       []string
	}
	var uses []use
	for j := c.lo; j < c.hi; j++ {
		if r.over() {
			info.unsafe[""] = true
			return
		}
		if f.ts[j].id("class") && j > c.lo {
			// a class inside: none of the inputs measured has one, and
			// reading it whole as well would make nested classes cost the
			// square of their depth
			info.unsafe[""] = true
			return
		}
		if !f.ts[j].id("this") {
			continue
		}
		name, at, after := thisMember(f, j)
		if name == "" {
			if !fieldDeclared(f, j) {
				info.unsafe[""] = true
			}
			continue
		}
		path, known, end := memberPathAt(f, after-1)
		if !known {
			info.unsafe[name] = true
		}
		if next := f.at(end); len(path) == 0 && next.k == kP && assigns[next.v] {
			info.members[name] = true // written on this
		}
		uses = append(uses, use{j, at, end, name, path})
	}
	for _, u := range uses {
		if !info.members[u.name] {
			info.unsafe[""] = true // a name the class does not define: inherited, the prototype's, anything
			return
		}
		if !fieldUseSafe(f, u.j, u.path, u.end) {
			info.unsafe[u.name] = true
		}
	}
}

// fieldDeclared reports whether this at j is handed to a helper that
// declares a field, f(this, "name", void 0), as compilers write it.
func fieldDeclared(f *file, j int) bool {
	return f.at(j-1).p("(") && f.at(j+1).p(",") && f.at(j+2).k == kStr && f.at(j+3).p(",") && f.at(j+4).id("void")
}

// thisMember reads the member this at j names: this.name, with a name
// written with escapes as well, or this["name"]. It returns the name,
// where it is written and where what follows it starts; "" where this is
// not followed by a member named so.
func thisMember(f *file, j int) (string, int, int) {
	switch {
	case f.at(j+1).p(".") || f.at(j+1).p("?."):
		if name, end := identAt(f, j+2); name != "" {
			return name, j + 2, end
		}
	case f.at(j+1).p("[") && f.at(j+2).k == kStr && f.at(j+3).p("]"):
		return f.at(j + 2).v, j + 2, j + 4
	}
	return "", 0, 0
}

// identAt reads an identifier at i as the language reads it: a name, with
// any of its characters written as an escape - \u0275fac, a\u0062c,
// \u{1d400}x - which the lexer reads as backslashes and names. It returns
// the name and where it ends, or "" where none is written there.
func identAt(f *file, i int) (string, int) {
	var b strings.Builder
	j := i
	if f.at(j).k == kID {
		b.WriteString(f.at(j).v)
		j++
	}
	for f.at(j).p("\\") {
		v := f.at(j + 1).v
		switch {
		case f.at(j+1).k == kID && len(v) >= 5 && v[0] == 'u':
			c, err := strconv.Unquote(`"\` + v[:5] + `"`)
			if err != nil {
				return "", i
			}
			b.WriteString(c + v[5:])
			j += 2
		case v == "u" && f.at(j+2).p("{") && f.closing(j+2) > j+2 && f.closing(j+2) < j+8:
			// \u{...}: its hex digits may read as a number and a name
			shut := f.closing(j + 2)
			var hex strings.Builder
			for m := j + 3; m < shut; m++ {
				hex.WriteString(f.at(m).v)
			}
			h := hex.String()
			if len(h) == 0 || len(h) > 8 {
				return "", i
			}
			c, err := strconv.Unquote(`"\U` + strings.Repeat("0", 8-len(h)) + h + `"`)
			if err != nil {
				return "", i
			}
			b.WriteString(c)
			j = shut + 1
			if t := f.at(j); t.k == kID {
				b.WriteString(t.v) // the rest of the name, after the braces
				j++
			}
		default:
			return "", i
		}
	}
	if b.Len() == 0 {
		return "", i
	}
	return b.String(), j
}

// paramGiven reports whether the constructor uses its parameter only to
// give it whole to this.field, as a statement of its own.
func (r *resolver) paramGiven(ctor *unit, param, field string) bool {
	f := ctor.f
	return r.everyUse(ctor, param, func(j int) bool {
		return j < ctor.def.lo || definedHere(f, j, false) || givenTo(f, j, field)
	})
}

// everyUse reports whether fn holds of every use of the name bound in u,
// each a step of the work budget.
func (r *resolver) everyUse(u *unit, name string, fn func(j int) bool) bool {
	for _, j := range r.usesOf(u, name) {
		if r.over() || !fn(int(j)) {
			return false
		}
	}
	return true
}

// dynamic reports whether a file holds with or a direct eval, either of
// which can reach any name and member in scope: nothing in it is known to
// be safe. new Function reaches only globals (sharedGlobal).
func (r *resolver) dynamic(f *file) bool {
	if v, ok := r.dyn[f]; ok {
		return v
	}
	v := false
	for j, t := range f.ts {
		if r.over() {
			v = true
			break
		}
		if t.k == kID && !f.at(j-1).p(".") && (t.v == "with" || t.v == "eval") && f.at(j+1).p("(") {
			v = true
			break
		}
	}
	if r.dyn == nil {
		r.dyn = map[*file]bool{}
	}
	r.dyn[f] = v
	return v
}

// classicTop reports whether u is the top of a classic script, not a
// module: what it binds is a global every script on the page, the global
// object and anything reaching it - top, frames, Reflect.get(window, k),
// this in a sloppy function - can reach. An instance or a client bound
// there is never trusted.
func classicTop(u *unit) bool {
	return u.parent == nil && len(u.imports) == 0 && len(u.exports) == 0 && !u.f.esModule()
}

// esModule reports whether the file is written as a module: an import or
// export statement at its top, even one that names nothing (export {}).
func (f *file) esModule() bool {
	if f.module == 0 {
		f.module = -1
		for j, t := range f.ts {
			if (t.id("import") || t.id("export")) && f.encl[j] < 0 && !f.at(j+1).p("(") && !f.at(j+1).p(".") && !f.at(j-1).p(".") {
				f.module = 1
				break
			}
		}
	}
	return f.module > 0
}

// newAt reports whether the name at i is made an instance of: new C(.
func newAt(f *file, i int) bool {
	return f.at(i-1).id("new") && f.at(i+1).p("(")
}

// staticCall reports whether a static method the class defines is called
// on the class name at i, C.m(...): its this is the class, not an
// instance.
func staticCall(f *file, i int, statics map[string]bool) bool {
	return f.at(i+1).p(".") && f.at(i+2).k == kID && f.at(i+3).p("(") && statics[f.at(i+2).v]
}

// givenTo reports whether the name at i is given whole to this.field, as
// a statement of its own: this.field = name.
func givenTo(f *file, i int, field string) bool {
	return f.at(i-1).p("=") && f.at(i-2).id(field) && f.at(i-3).p(".") && f.at(i-4).id("this") && stmtEnd(f.at(i+1))
}

// methodAt returns the method called on the name at i - x.m(...) - or "".
func methodAt(f *file, i int) string {
	if f.at(i+1).p(".") && f.at(i+2).k == kID && f.at(i+3).p("(") {
		return f.at(i + 2).v
	}
	return ""
}

// classNameAt reports whether the name at i is where a class is named:
// class C, or C = class.
func classNameAt(f *file, i int) bool {
	return f.at(i-1).id("class") || f.at(i+1).p("=") && f.at(i+2).id("class")
}

// stmtEnd reports whether t ends an expression statement or a sequence.
func stmtEnd(t tok) bool {
	return t.p(";") || t.p(",") || t.p("}") || t.p(")")
}

// fieldUseSafe reports whether a use of a client - starting at start,
// reaching path of it, ending at end - is one that keeps
// its base: given once (this.field = param), or a request method called
// (get, post, ...). Anything else - an interceptor, its defaults, the
// client handed on, a member written, another method called - is not:
// none of the inputs measured needs more, and each was a way round.
func fieldUseSafe(f *file, start int, path []string, end int) bool {
	next := f.at(end)
	switch len(path) {
	case 0:
		return next.p("=") && f.at(end+1).k == kID && stmtEnd(f.at(end+2))
	case 1:
		_, verb := methods[path[0]]
		return verb && next.p("(") && !f.at(start-1).id("delete") && !inPattern(f, start)
	}
	return false
}

// inPattern reports whether the value at i is a target of a destructuring
// assignment: [x] = v, ({k: x} = v).
func inPattern(f *file, i int) bool {
	for e, n := int(f.encl[i]), 0; e > 0 && n < maxNest; e, n = int(f.encl[e]), n+1 {
		if !f.ts[e].p("[") && !f.ts[e].p("{") {
			return false
		}
		if after := f.at(f.closing(e) + 1); after.p("=") {
			return true
		}
	}
	return false
}

// place is a position in a file.
type place struct {
	f  *file
	at int
}

// reached is what can be done to an instance, as the allowlist reads it:
// whether every use is one it recognises, and the methods called on it.
type reached struct {
	safe  bool
	calls *callSet
}

// callSet is the methods called on an instance, shared by every instance
// a name or a member name holds, and what was found of them for each class
// and field, so that a thousand instances of one name are checked once.
type callSet struct {
	m       map[string]bool
	checked map[fieldKey]bool
}

// calls makes a callSet of these methods.
func calls(ms ...string) *callSet {
	c := &callSet{m: map[string]bool{}}
	for _, m := range ms {
		c.m[m] = true
	}
	return c
}

// instanceSafe reports whether the instance new C(...) at at makes is
// used only safely for the class's field: every method called on it is
// one the class defines, other than the field (instanceUses).
func (r *resolver) instanceSafe(f *file, at int, info *classInfo, key fieldKey) bool {
	u := r.instanceUses(f, at)
	if !u.safe {
		return false
	}
	if u.calls == nil {
		return true // let go
	}
	if v, ok := u.calls.checked[key]; ok {
		return v
	}
	v := !u.calls.m[key.name]
	for m := range u.calls.m {
		if r.over() || !info.methods[m] {
			v = false // x.constructor(...), x.__defineGetter__(...), a method it does not define
			break
		}
	}
	if u.calls.checked == nil {
		u.calls.checked = map[fieldKey]bool{}
	}
	u.calls.checked[key] = v
	return v
}

// instanceUses reads what can be done to the instance new C(...) at at,
// once. Only two forms are trusted, the ones the inputs measured need: the
// one target of an assignment that is a name (nameReached), or a member
// a framework installs on the prototype of what it hands a plugin
// (installed). Anything else - a method called at once, let go, stored
// anywhere else, a chained assignment - is not safe.
func (r *resolver) instanceUses(f *file, at int) reached {
	key := place{f, at}
	if u, ok := r.made[key]; ok {
		return u
	}
	u := r.readInstance(f, at)
	if r.made == nil {
		r.made = map[place]reached{}
	}
	r.made[key] = u
	return u
}

func (r *resolver) readInstance(f *file, at int) reached {
	e := f.closing(at + 2)
	if !f.at(at-1).p("=") || !stmtEnd(f.at(e+1)) || f.at(at-2).k != kID {
		return reached{}
	}
	k := at - 2
	start := k
	for f.at(start-1).p(".") && f.at(start-2).k == kID {
		start -= 2
	}
	if prev := f.at(start - 1); prev.k == kP && assigns[prev.v] || prev.p(".") {
		return reached{} // a = b.c = new C(...): every target is the instance
	}
	if start < k {
		if !r.installed(f, start, k) {
			return reached{}
		}
		return r.memberReached(f.at(k).v)
	}
	return r.nameReached(f, k)
}

// installed reports whether the member path from start to k is
// p.prototype.name, where p is a parameter of a named function no script
// calls - a plugin's install(app), which only the framework calls, with
// its own constructor: what is stored there is read as this.name by the
// framework's instances, and memberReached reads every mention of name.
// A container the scripts make or call a function with could be read
// whole, through an accessor or a proxy, by no name.
func (r *resolver) installed(f *file, start, k int) bool {
	if k != start+4 || !f.at(start+1).p(".") || !f.at(start+2).id("prototype") || f.at(start).k != kID {
		return false
	}
	name := f.at(start).v
	o := f.unitAt(start).owner(name)
	if o == nil || !o.fn || !o.bindsParam(name) {
		return false
	}
	fn, _, ok := definedName(f, o.def.at)
	return ok && r.callsOf(fn) == 0
}

// nameReached reads what can be done to an instance through the name at
// k, for every instance it is given, once.
func (r *resolver) nameReached(f *file, k int) reached {
	name := f.at(k).v
	o := f.unitAt(k).owner(name)
	if o == nil || exports(o, name) || classicTop(o) {
		return reached{} // a classic script's top-level name is every script's, and the global object's
	}
	key := binding{o, name}
	if u, ok := r.names[key]; ok {
		return u
	}
	u := reached{true, calls()}
	if r.names == nil {
		r.names = map[binding]reached{}
	}
	r.names[key] = reached{} // asked again while it is read: not safe
	g := o.f
	u.safe = r.everyUse(o, name, func(j int) bool {
		switch {
		case methodAt(g, j) != "":
			u.calls.m[methodAt(g, j)] = true
		case g.at(j+1).p("=") && g.at(j+2).id("new") && stmtEnd(g.at(g.closing(j+4)+1)) && !g.at(j-1).p("=") && !g.at(j-1).p("."):
			// s = new X(...): another instance, read where it is made
		case declarators[g.at(j-1).v] && (g.at(j+1).p(";") || g.at(j+1).p(",")):
			// let s; declared, given an instance later
		case g.at(j-1).p("=") && g.at(j-2).k == kID && g.at(j-3).p(".") && stmtEnd(g.at(j+1)):
			// p.prototype.$s = s: installed as well
			if !r.installed(g, j-6, j-2) || g.at(j-7).p(".") || g.at(j-7).k == kP && assigns[g.at(j-7).v] {
				return false
			}
			m := r.memberReached(g.at(j - 2).v)
			if m.calls != nil {
				for c := range m.calls.m {
					u.calls.m[c] = true
				}
			}
			return m.safe
		default:
			return false
		}
		return true
	})
	r.names[key] = u
	return u
}

// memberReached reads what can be done to an instance stored as a member
// of this name: every mention of the name in the scripts, beside where an
// instance or a name holding one is stored under it, calls a method on
// it. The scripts are read once, for every name.
func (r *resolver) memberReached(name string) reached {
	if r.done {
		return reached{}
	}
	if r.props == nil {
		r.props = map[string]bool{}
		for _, g := range r.files {
			for j, t := range g.ts {
				if r.over() {
					return reached{}
				}
				r.propMention(g, j, t)
			}
		}
	}
	if r.calledOn[name] == nil {
		r.propCall(name, "")
		delete(r.calledOn[name].m, "")
	}
	return reached{!r.props[name], r.calledOn[name]}
}

// propMention records what the token t at j does with a member of its
// name, for memberReached: a method called on it, an instance stored as
// it, or any other mention - read, written, destructured, a key, computed.
func (r *resolver) propMention(g *file, j int, t tok) {
	member := t.k == kID && (g.at(j-1).p(".") || g.at(j-1).p("?."))
	computed := t.k == kStr // x["name"], and the name handed as a string: defineProperty(x, "name")
	// {svc} and {svc: x}, in an object or a pattern, name it as well
	shorthand := t.k == kID && (g.at(j-1).p("{") || g.at(j-1).p(",")) && (g.at(j+1).p("}") || g.at(j+1).p(",") || g.at(j+1).p("=")) &&
		int(g.encl[j]) >= 0 && g.ts[g.encl[j]].p("{")
	if !member && !computed && !shorthand && (t.k != kID || !keyAt(g, j)) {
		return
	}
	switch {
	case member && g.at(j+1).p("=") && (g.at(j+2).id("new") || g.at(j+2).k == kID && stmtEnd(g.at(j+3))) && !g.at(j-3).p("="):
		// an instance stored, or a name holding one: read where it is
		// made, which another stored there fails
	case member && methodAt(g, j) != "":
		r.propCall(t.v, methodAt(g, j))
	default:
		r.props[t.v] = true // any other mention
	}
}

// propCall records that a method is called on a member of this name.
func (r *resolver) propCall(name, method string) {
	if r.calledOn == nil {
		r.calledOn = map[string]*callSet{}
	}
	if r.calledOn[name] == nil {
		r.calledOn[name] = calls()
	}
	r.calledOn[name].m[method] = true
}

// handedIn reports whether the argument at a is a parameter of a named
// function that no call the reader can follow passes arguments to - no
// name(...), x.name(...) or name.call(...): only the framework calls it,
// through apply or as a value it was handed - such as a plugin's
// install(app, {http}). Like a class the scripts never make, as a
// framework makes services, it is handed a client with no base the
// scripts show. A callback has no name, and is no such function; nor is
// one the scripts hand on in any other way than as an argument beside
// values that hold no client of theirs - aliased (make = setup), mapped
// over ([api].map(setup)), or handed to the framework with a client
// (app.use(plugin, api)): the client could be the one the scripts show.
func (r *resolver) handedIn(f *file, a span, depth int) bool {
	if a.hi != a.lo+1 || f.at(a.lo).k != kID || depth > maxDepth {
		return false
	}
	name := f.at(a.lo).v
	o := f.unitAt(a.lo).owner(name)
	if o == nil || !o.fn || !o.bindsParam(name) {
		return false
	}
	key := binding{o, name}
	if v, ok := r.handing[key]; ok {
		// read once for each parameter; asked again while it is read - a
		// function that hands itself on with the client,
		// poll(http){setTimeout(poll, t, http)} - it is unknown
		return v
	}
	if r.handing == nil {
		r.handing = map[binding]bool{}
	}
	r.handing[key] = false
	v := r.handedInto(f, o, name, depth)
	r.handing[key] = v
	return v
}

// handedInto is handedIn for the parameter name of o, read the first time.
func (r *resolver) handedInto(f *file, o *unit, name string, depth int) bool {
	if r.over() {
		return false
	}
	fn, at, ok := definedName(f, o.def.at)
	if !ok || r.callsOf(fn) != 0 {
		return false
	}
	sites, ok := r.valueSites(f, o, at)
	if !ok {
		return false
	}
	pk := paramKey(o, name)
	for _, s := range sites {
		if !r.handedAlone(f, s, pk, depth) {
			return false
		}
	}
	return true
}

// paramKey is the key a parameter name is taken from when the function
// is called with an object - function({http}) or ({http: h}) - or "" for
// a parameter that is given a whole argument.
func paramKey(fn *unit, name string) string {
	if fn.paramIndex(name) >= 0 {
		return ""
	}
	for _, p := range fn.def.patterns {
		for k, v := range p {
			if v == name {
				return k
			}
		}
	}
	return ""
}

// valueSites returns where the function whose name is at at, the
// parameters of fn, is handed on as a value: each use of its name, for a
// function declared; each use of the name an object literal holding it is
// bound to, or that literal itself where it is written as an argument, for
// a member. ok is false where it is handed on any other way.
func (r *resolver) valueSites(f *file, fn *unit, at int) ([]span, bool) {
	var lo, hi int
	switch {
	case f.at(at-1).id("function") && f.at(at+1).p("(") && declaration(f, at-1):
		// function name(...) {...}: its uses
		return r.otherUses(f, at)
	case f.at(at - 1).id("function"):
		lo, hi = at-1, f.closing(f.closing(fn.def.at)+1)+1 // a function expression: the value
		if lo > 0 && f.at(lo-1).id("async") {
			lo--
		}
	default:
		// a member - name(...) {...} or name: function(...) {...} - of an
		// object literal
		open := int(f.encl[at])
		if open <= 0 || !f.ts[open].p("{") || !objectOpen(f, open) {
			return nil, false
		}
		lo, hi = open, f.closing(open)+1
	}
	if f.at(lo-1).p("=") && f.at(lo-2).k == kID && !f.at(lo-3).p(".") && !f.at(lo-3).p("?.") {
		return r.otherUses(f, lo-2) // bound to a name: its uses
	}
	return []span{{lo, hi}}, true
}

// declaration reports whether the function keyword at i starts a
// declaration, not an expression.
func declaration(f *file, i int) bool {
	prev := f.at(i - 1)
	return i == 0 || prev.p(";") || prev.p("}") || prev.p("{") || prev.id("export") || prev.id("async") && declaration(f, i-1)
}

// otherUses returns the uses of the name defined at i, each a value, other
// than that definition; ok is false for a name bound more than once or
// exported, whose uses may be elsewhere.
func (r *resolver) otherUses(f *file, i int) ([]span, bool) {
	name := f.at(i).v
	o := f.unitAt(i).owner(name)
	if o == nil || o.bound[name] != 1 {
		return nil, false
	}
	if exports(o, name) {
		return nil, false
	}
	var out []span
	for _, j := range r.usesOf(o, name) {
		if r.over() {
			return nil, false
		}
		if int(j) != i {
			out = append(out, span{int(j), int(j) + 1})
		}
	}
	return out, true
}

// handedAlone reports whether the value at s is an argument of a call
// whose other arguments hand the function no client of the scripts' own:
// a value the scripts bind, or make, that is a client with a base or one
// the reader cannot read. A member of something the scripts never write -
// the framework's own object, fw.prototype.$http - is what a framework
// holds, and as with a class the scripts never make, no client the scripts
// show. A function stored in a container the scripts made - list.push(fn) -
// is called by the scripts with what they choose. For a parameter taken
// from an object by key, only that key's values count.
func (r *resolver) handedAlone(f *file, s span, key string, depth int) bool {
	open := int(f.encl[s.lo])
	before, after := f.at(s.lo-1), f.at(s.hi)
	if open <= 0 || !f.ts[open].p("(") || !before.p("(") && !before.p(",") || !after.p(")") && !after.p(",") {
		return false
	}
	// a call: a name, or a member of names - not [api].map(fn) or f()(fn),
	// whose receiver could hold a client
	k := open - 1
	if t := f.at(k); t.k != kID || notNames[t.v] {
		return false
	}
	for f.at(k-1).p(".") || f.at(k-1).p("?.") {
		if f.at(k-2).k != kID {
			return false
		}
		k -= 2
	}
	if k < open-1 && r.madeHere(f, k) {
		return false
	}
	shut := f.closing(open)
	for j := open + 1; j < shut; {
		stop := exprEnd2(f, j, shut)
		if j != s.lo && !r.noClient(f, span{j, stop}, key, depth+1) {
			return false
		}
		j = stop + 1
	}
	return true
}

// madeHere reports whether the name at i is bound to an array or object
// literal the scripts made.
func (r *resolver) madeHere(f *file, i int) bool {
	name := f.at(i).v
	o := f.unitAt(i).owner(name)
	if o == nil {
		return false
	}
	sp, ok := o.names[name]
	return ok && (f.at(sp.lo).p("[") || f.at(sp.lo).p("{"))
}

// noClient reports whether an argument hands a function no client of the
// scripts' own, as handedAlone counts them; for a key, an object literal's
// values under it, and every value of one taken whole.
func (r *resolver) noClient(f *file, a span, key string, depth int) bool {
	if depth > maxDepth {
		return false
	}
	if f.at(a.lo).p("{") && f.closing(a.lo) == a.hi-1 {
		for _, v := range objectValues(f, a.lo, key) {
			if !r.noClient(f, v, "", depth+1) {
				return false
			}
		}
		return true
	}
	if a.hi > a.lo+1 && memberRead(f, a) {
		// a member of a framework - an unbound global or a module the
		// scripts import, fw.prototype.$http - is the framework's, unless
		// the scripts give that member a value. A member of the global
		// object, window.api, is a global any script may set; a member of
		// this or of anything else the scripts bind is theirs.
		root := f.at(a.lo)
		o := f.unitAt(a.lo).owner(root.v)
		switch {
		case root.id("this") || o == nil && globalObject[root.v] || r.assignedPath(f, a):
			return false
		case o != nil:
			// a member of what the scripts bind is theirs, unless that is
			// a module they import - the framework
			_, imported := o.imports[root.v]
			return imported
		}
		return true
	}
	base, known := r.clientOf(f, a, nil, nil, depth+1)
	if known {
		return base == nil
	}
	// not a client the reader reads: a literal is none - any name or call
	// is unknown, so could be one
	t := f.at(a.lo)
	return a.hi == a.lo+1 && (t.k == kStr || t.k == kNum || t.k == kTpl)
}

// memberRead reports whether the span is a member path a.b.c, read and not
// called.
func memberRead(f *file, a span) bool {
	if f.at(a.lo).k != kID && !f.at(a.lo).id("this") {
		return false
	}
	j := a.lo + 1
	for j+1 < a.hi && (f.at(j).p(".") || f.at(j).p("?.")) && f.at(j+1).k == kID {
		j += 2
	}
	return j == a.hi
}

// assignedPath reports whether the scripts assign to the member path at
// a, written the same way anywhere: window.api = api, App.api = api. Every
// such write in the scripts is found in one pass, the first time it is
// asked.
func (r *resolver) assignedPath(f *file, a span) bool {
	if r.done {
		return true
	}
	if r.paths == nil {
		r.paths = map[string]bool{}
		for _, g := range r.files {
			for j, t := range g.ts {
				if r.over() {
					return true // out of time: what the member holds is not known
				}
				if (t.k != kID && !t.id("this")) || g.at(j-1).p(".") || g.at(j-1).p("?.") || !g.at(j+1).p(".") {
					continue
				}
				e := j + 1
				for (g.at(e).p(".") || g.at(e).p("?.")) && g.at(e+1).k == kID {
					e += 2
				}
				if after := g.at(e); after.k == kP && assigns[after.v] {
					r.paths[pathText(g, j, e)] = true
				}
			}
		}
	}
	return r.paths[pathText(f, a.lo, a.hi)]
}

// pathText is the member path from i to end, its optional chaining read as
// plain.
func pathText(f *file, i, end int) string {
	var b strings.Builder
	for j := i; j < end; j++ {
		if t := f.at(j); t.k == kID {
			b.WriteString(t.v)
		} else {
			b.WriteByte('.')
		}
	}
	return b.String()
}

// objectValues returns the values the object literal at open gives key,
// written key: value or as the shorthand key, and those it may give it: a
// spread, a computed key; every value for no key.
func objectValues(f *file, open int, key string) []span {
	var out []span
	end := f.closing(open)
	for m := open + 1; m < end; {
		stop := exprEnd2(f, m, end)
		switch t := f.at(m); {
		case t.p("..."):
			out = append(out, span{m + 1, stop}) // a spread may give it
		case t.p("[") && f.at(f.closing(m)+1).p(":"):
			out = append(out, span{f.closing(m) + 2, stop}) // a computed key may be it
		case (t.k == kID || t.k == kStr || t.k == kNum) && f.at(m+1).p(":") && (key == "" || t.v == key):
			out = append(out, span{m + 2, stop})
		case t.k == kID && stop == m+1 && (key == "" || t.v == key):
			out = append(out, span{m, m + 1})
		}
		m = stop + 1
	}
	return out
}

// usesOf returns where a name bound in u is written in u's file, its
// definition included: every mention not read as a member. The file is
// read once, for every name.
func (r *resolver) usesOf(u *unit, name string) []int32 {
	f := u.f
	m, ok := r.uses[f]
	if !ok {
		m = map[binding][]int32{}
		for j, t := range f.ts {
			if r.over() {
				break // out of time: the read that asked stops as well
			}
			if t.k != kID || notNames[t.v] || f.at(j-1).p(".") || f.at(j-1).p("?.") || f.at(j-1).id("as") || f.at(j+1).id("as") || inExportList(f, j) || keyAt(f, j) || paramBinding(f, j) {
				continue
			}
			if o := f.unitAt(j).owner(t.v); o != nil {
				k := binding{o, t.v}
				m[k] = append(m[k], int32(j))
			}
		}
		if r.uses == nil {
			r.uses = map[*file]map[binding][]int32{}
		}
		r.uses[f] = m
	}
	return m[binding{u, name}]
}

// baseKept reports whether the options bound in u keep the base they
// are written with up to the call at i. Used anywhere else - handed on
// whole (Object.assign(o, ...), tweak(o), p = o), a method called on
// them, or a base or an unknown member written - or exported to a module
// that writes or hands them on, they may hold another by then. Reading a
// member, or writing one that is no base (o.fetch = f), changes no base.
func (r *resolver) baseKept(u *unit, name string, i int) bool {
	key := binding{u, name}
	risky, ok := r.risky[key]
	if !ok {
		risky = r.riskyUses(u, name)
		if r.risky == nil {
			r.risky = map[binding][]int32{}
		}
		r.risky[key] = risky
	}
	return len(risky) == 0 || len(risky) == 1 && int(risky[0]) == i
}

// riskyUses returns the uses of options bound in u that could give them
// another base, as baseKept counts them, the call they are made into a
// client by among them; all of them, a sign alone, where the name is
// exported to a module that changes it, or is a global of a script that
// another script names.
func (r *resolver) riskyUses(u *unit, name string) []int32 {
	f := u.f
	if u.importers[name] || u.parent == nil && len(u.imports) == 0 && len(u.exports) == 0 && r.globalUse(name) {
		return []int32{-1}
	}
	var out []int32
	for _, j32 := range r.usesOf(u, name) {
		j := int(j32)
		if r.over() {
			return []int32{-1}
		}
		if definedHere(f, j, true) || exportGetter(f, j) {
			continue
		}
		path, known, end := memberPathAt(f, j)
		after := f.at(end)
		switch {
		case len(path) == 0:
			if !readOnly(f.at(j-1), after) {
				out = append(out, j32)
			}
		case !known || after.p("("):
			out = append(out, j32)
		case (memberWritten(f, j) || inPattern(f, j) || after.id("of") || after.id("in")) && baseKeys[path[0]]:
			// o.baseURL = x, [o.baseURL] = v, ({k: o.baseURL} = v), for (o.baseURL of list)
			out = append(out, j32)
		}
	}
	return out
}

// globalUse reports whether a script names the global name without
// binding it, or as a member of the global object (window.o, this.o at
// the top): a script's top-level names are shared by every classic script
// on the page, so another one, or the script itself through the global
// object, can change what one binds. The
// scripts are read once, for every name.
func (r *resolver) globalUse(name string) bool {
	if r.done {
		return true
	}
	if r.globals == nil {
		r.globals = map[string]bool{}
		for _, f := range r.files {
			for j, t := range f.ts {
				if r.over() {
					return true // out of time: any script may name it
				}
				if name := globalNamed(f, j, t); name != "" {
					r.globals[name] = true
				}
			}
		}
	}
	return r.globals[name]
}

// globalNamed returns the global the token t at j names, or "": a member
// of the global object - window.o, self.o, this.o where this is the global
// object, window["o"] - or a name no scope binds.
func globalNamed(f *file, j int, t tok) string {
	if globalRoot(f, j) >= 0 {
		if n := f.at(j + 1); n.p(".") && f.at(j+2).k == kID {
			return f.at(j + 2).v
		} else if n.p("[") && f.at(j+2).k == kStr && f.at(j+3).p("]") {
			return f.at(j + 2).v
		}
		return ""
	}
	if t.k != kID || notNames[t.v] || f.at(j-1).p(".") || f.at(j-1).p("?.") || f.at(j+1).p("=>") || keyAt(f, j) || f.unitAt(j).owner(t.v) != nil {
		return ""
	}
	return t.v
}

// globalRoot returns j where the token at j names the global object - an
// unbound window, self, globalThis or global, or this outside any
// function - and -1 elsewhere.
func globalRoot(f *file, j int) int {
	t := f.at(j)
	switch {
	case f.at(j-1).p(".") || f.at(j-1).p("?."):
		return -1
	case t.k == kID && globalObject[t.v] && f.unitAt(j).owner(t.v) == nil:
		return j
	case t.id("this"):
		for u := f.unitAt(j); u != nil; u = u.parent {
			if u.fn {
				return -1
			}
		}
		return j
	}
	return -1
}

// exportGetter reports whether the name at i is what a getter of a
// bundle's namespace object returns - {key: () => name} - which exports
// it, as an export list does: what a module reading it through the
// namespace does is read as for any export.
func exportGetter(f *file, i int) bool {
	return f.at(i-1).p("=>") && f.at(i-2).p(")") && f.at(i-3).p("(") && f.at(i-4).p(":") && (f.at(i+1).p(",") || f.at(i+1).p("}"))
}

// exports reports whether u exports the name it binds.
func exports(u *unit, name string) bool {
	for _, e := range u.exports {
		if e.local == name {
			return true
		}
	}
	return false
}

// paramBinding reports whether the name at i is bound by a function's
// parameters - (a, {k: b}) => ..., a => ... - which name a value of the
// function's own, not a use of a name outside it.
func paramBinding(f *file, i int) bool {
	if f.at(i + 1).p("=>") {
		return true
	}
	prev, next := f.at(i-1), f.at(i+1)
	if !bindsBefore[prev.v] || prev.k != kP || !bindsAfter[next.v] || next.k != kP {
		return false
	}
	ix := f.functions()
	for e, n := int(f.encl[i]), 0; e > 0 && n < maxNest; e, n = int(f.encl[e]), n+1 {
		if f.ts[e].p("(") {
			_, ok := ix.at[e]
			return ok
		}
		// a pattern nests in a pattern; an array or object after = is a
		// default's value, whose names are uses: (cfg = [o])
		if before := f.at(e - 1); !f.ts[e].p("{") && !f.ts[e].p("[") || before.k != kP || !bindsBefore[before.v] {
			return false
		}
	}
	return false
}

// keyAt reports whether the name at i is a key of an object literal or a
// pattern - {o: v}, {o() {...}} - or a method a class defines, which name
// a member, not the binding of that name.
func keyAt(f *file, i int) bool {
	open := int(f.encl[i])
	if open <= 0 || !f.ts[open].p("{") {
		return false
	}
	prev, next := f.at(i-1), f.at(i+1)
	if !prev.p("{") && !prev.p(",") && !prev.p(";") && !prev.p("}") {
		return false
	}
	return next.p(":") || next.p("(") && f.at(f.closing(i+1)+1).p("{")
}

// globalObject names the global object, whose members are global
// variables.
var globalObject = map[string]bool{"window": true, "globalThis": true, "self": true, "global": true}

// bindsBefore and bindsAfter are the punctuation around a name a
// parameter list binds.
var (
	bindsBefore = map[string]bool{":": true, ",": true, "(": true, "{": true, "[": true, "...": true}
	bindsAfter  = map[string]bool{",": true, ")": true, "}": true, "]": true, "=": true}
)

// binding is a name bound in a scope.
type binding struct {
	u    *unit
	name string
}

// definedName is the name a function whose parameters start at at is
// defined under: a method (name(...) {), a function declaration or
// expression (function name(...)), or a member given a function
// (name: function(...)).
func definedName(f *file, at int) (string, int, bool) {
	if !f.at(at).p("(") {
		return "", 0, false
	}
	switch j := at - 1; {
	case f.at(j).id("function") && f.at(j-1).p(":") && f.at(j-2).k == kID:
		return f.at(j - 2).v, j - 2, true
	case f.at(j).k == kID && f.at(j-1).id("function"):
		return f.at(j).v, j, true
	case f.at(j).k == kID && !f.at(j).id("function") && f.at(f.closing(at)+1).p("{") && !f.at(j-1).p("."):
		return f.at(j).v, j, true
	}
	return "", 0, false
}

// callsOf is how many calls across the scripts pass arguments the reader
// can follow to a function of this name - name(...), x.name(...),
// name.call(...) - other than where one is defined: counted once, for
// every name.
func (r *resolver) callsOf(name string) int {
	if r.done {
		return 1 // out of time: an index read in part is no answer
	}
	if r.mentions == nil {
		r.mentions = map[string]int{}
		for _, f := range r.files {
			for j, t := range f.ts {
				if r.over() {
					return 1 // out of time: as if it were called
				}
				if t.k != kID {
					continue
				}
				switch next := f.at(j + 1); {
				case next.p("("):
					if n, _, ok := definedName(f, j+1); ok && n == t.v {
						continue // name(...) {, function name(...)
					}
				case next.p(".") && f.at(j+2).id("call") && f.at(j+3).p("("):
				default:
					continue // a value, a read, or apply's arguments the reader cannot follow
				}
				r.mentions[t.v]++
			}
		}
	}
	return r.mentions[name]
}

// injectedBase is agreedClient for this.X read at i with no instance,
// where X is a field the class's constructor gives its parameter whole.
func (r *resolver) injectedBase(f *file, at int, names []string) ([]string, bool) {
	c := f.top.classAt(at)
	if c == nil || len(names) != 2 {
		return nil, false
	}
	sp, ok := c.fields[names[1]]
	if !ok || sp.hi != sp.lo+1 || f.at(sp.lo).k != kID {
		return nil, false
	}
	return r.agreedClient(f, c, names[1], sp.lo)
}

// newCalls returns, by class, where f makes an instance of each class it
// defines: new C(. One pass over the file, made once.
func (r *resolver) newCalls(f *file) map[int][]int {
	if m, ok := r.news[f]; ok {
		return m
	}
	m := map[int][]int{}
	var scoped map[binding]int
	for i, t := range f.ts {
		if t.id("new") && f.at(i+1).k == kID && f.at(i+2).p("(") {
			if cf, c := r.classNamed(f, i+1); c != nil && cf == f {
				m[c.lo] = append(m[c.lo], i)
			} else if f.className(f.at(i+1).v) == nil {
				// two classes of one name, each bound in its own block: the
				// instance is of the one the name is bound to where it is made
				if scoped == nil {
					scoped = scopedClasses(f)
				}
				name := f.at(i + 1).v
				if k, ok := scoped[binding{f.unitAt(i + 1).owner(name), name}]; ok && k >= 0 {
					m[f.cls[k].lo] = append(m[f.cls[k].lo], i)
				}
			}
		}
	}
	if r.news == nil {
		r.news = map[*file]map[int][]int{}
	}
	r.news[f] = m
	return m
}

// scopedClasses indexes the named classes of f by the scope that binds
// each name; -1 for two of one name in one scope.
func scopedClasses(f *file) map[binding]int {
	m := map[binding]int{}
	for k := range f.cls {
		c := &f.cls[k]
		if c.name == "" {
			continue
		}
		key := binding{f.unitAt(c.lo - 1).owner(c.name), c.name}
		if key.u == nil {
			continue
		}
		if _, seen := m[key]; seen {
			m[key] = -1
		} else {
			m[key] = k
		}
	}
	return m
}

// unreadBinding reports whether name, as bound in u, is a client whose
// base was given in a form this package did not read: its binding holds a
// base key (baseURL, prefix, ...) or a spread that may carry one - in the
// object it is made from, in a branch of a choice, or in an object bound to
// a name it is made from.
// Without such a key the name is no client with a base, and a path sent
// through it is relative to the page. A name bound more than once is
// unread: which binding a request goes through cannot be told.
func unreadBinding(u *unit, name string) bool {
	switch u.bound[name] {
	case 0, 1:
	default:
		return true
	}
	sp, ok := u.names[name]
	switch {
	case ok:
		return holdsBase(u, sp, 0) || unreadOptions(u, sp, 0)
	case u.fn && (slices.Contains(u.params, name) || slices.Contains(u.def.names, name)):
		return !fetchParam(u, name) // a parameter may be any client, base and all
	}
	return false // destructured from a value: no base is shown
}

// unreadOptions reports whether the value at sp is made by a call given
// options the reader cannot see - x.create(window.config), new C(cfg()) -
// or by a call of a function of the scripts that returns such a value, one
// level deep. A client made that way may have any base.
func unreadOptions(u *unit, sp span, depth int) bool {
	f := u.f
	end := sp.hi - 1
	if sp.hi <= sp.lo || !f.at(end).p(")") {
		return false
	}
	open := int(f.pair[end])
	if open <= sp.lo {
		return false
	}
	if open == end-1 {
		// a call with no argument: a function of the scripts may return
		// such a client
		if depth > 0 || f.at(open-1).k != kID || f.at(open-2).p(".") {
			return false
		}
		g := f.unitAt(open - 1).owner(f.at(open - 1).v)
		if g == nil {
			return false
		}
		ret, ok := returnedSpan(f, g, f.at(open-1).v)
		return ok && (unreadOptions(f.unitAt(ret.lo), ret, depth+1) || madeWithBase(f.unitAt(ret.lo), ret))
	}
	j := open + 1
	t := f.at(j)
	unknownArg := t.k == kID && !notNames[t.v] && (f.at(j+1).p(".") || f.at(j+1).p("?.") || f.at(j+1).p("(") || f.at(j+1).p("["))
	return unknownArg && makesClient(f, open) && !showsNoBase(f, j, f.closing(open))
}

// madeWithBase reports whether the value at sp is a client made from
// options that hold a base, as holdsBase finds one: x.create({baseURL}),
// x.create(o). Made inside a function, that base is not read where the
// function's result is used.
func madeWithBase(u *unit, sp span) bool {
	f := u.f
	end := sp.hi - 1
	if sp.hi <= sp.lo || !f.at(end).p(")") {
		return false
	}
	open := int(f.pair[end])
	if open <= sp.lo || !makesClient(f, open) {
		return false
	}
	// read once: every request through the function's client asks
	k := objKey{open, "madeWithBase"}
	if v, ok := f.read[k]; ok {
		return v.(bool)
	}
	held := holdsBase(u, span{open + 1, end}, 0)
	f.remember(k, held)
	return held
}

// showsNoBase reports whether the options at j..end visibly hold no base:
// Object.assign of object literals that set none and spread nothing, or
// JSON.parse of a string that names no base key.
func showsNoBase(f *file, j, end int) bool {
	switch {
	case f.at(j).id("Object") && f.at(j+1).p(".") && f.at(j+2).id("assign") && f.at(j+3).p("("):
		shut := f.closing(j + 3)
		if shut+1 != end {
			return false
		}
		for k := j + 4; k < shut; k = exprEnd2(f, k, shut) + 1 {
			if !f.at(k).p("{") || f.closing(k) != exprEnd2(f, k, shut)-1 {
				return false
			}
			for m := k + 1; m < f.closing(k); m++ {
				if _, _, ok := baseKeyAt(f, m); ok || f.at(m).p("...") {
					return false
				}
			}
		}
		return true
	case f.at(j).id("JSON") && f.at(j+1).p(".") && f.at(j+2).id("parse") && f.at(j+3).p("(") && f.at(j+4).k == kStr && f.at(j+5).p(")") && j+6 == end:
		for key := range baseKeys {
			if strings.Contains(f.at(j+4).v, `"`+key+`"`) {
				return false
			}
		}
		return true
	}
	return false
}

// makesClient reports whether the call whose parenthesis is at open makes
// a client from options, by a shape that survives minification: a member
// named create or extend, or one whose name starts with create
// (x.create(cfg), ky.extend(cfg), (0,a.createClient)(cfg)). A call of a
// call's result, o()(lib, Promise), makes no client, and neither does
// new X(...): a class the scripts define is read as an instance, and a
// builtin (new URLSearchParams(location.search)) is no client.
func makesClient(f *file, open int) bool {
	callee := open - 1
	if f.at(callee).p(")") && f.at(callee-1).k == kID && f.at(callee-2).p(".") {
		callee-- // (0, a.createClient)(cfg)
	}
	name := f.at(callee)
	switch {
	case name.k != kID:
		return false
	case f.at(callee-1).p(".") || f.at(callee-1).p("?."):
		return name.v == "create" || name.v == "extend" || strings.HasPrefix(name.v, "create")
	}
	return false
}

// returnedSpan returns the expression a function bound to name in u
// returns as its only statement: function name(){return X} or
// name = () => X.
func returnedSpan(f *file, u *unit, name string) (span, bool) {
	for _, s := range f.scopes {
		if !s.fn || s.parent != u || len(s.def.params) != 0 {
			continue
		}
		key, ok := defKey(f, s.def.at)
		if !ok || key.u != u || key.name != name {
			continue
		}
		body := f.closing(s.def.at) + 1
		switch {
		case f.at(body).p("{") && f.at(body+1).id("return"):
			end := exprEnd2(f, body+2, f.closing(body))
			return span{body + 2, end}, true
		case f.at(body).p("=>") && !f.at(body+1).p("{"):
			return span{body + 1, exprEnd2(f, body+1, len(f.ts))}, true
		}
	}
	return span{}, false
}

// holdsBase reports whether the expression at sp holds a base key, or
// names an object bound in u that does, one level deep.
func holdsBase(u *unit, sp span, depth int) bool {
	ts := u.f.ts
	for j := sp.lo; j < sp.hi && j < len(ts); j++ {
		t := ts[j]
		if e := u.f.encl[j]; e < 0 || !u.f.ts[e].p("{") || u.f.at(int(e)-1).p(":") {
			// not in an object, or in one that is a member's value, as
			// headers are: no base there
		} else if _, _, ok := baseKeyAt(u.f, j); ok {
			return true
		} else if t.p("...") {
			return true // a spread may carry a base
		}
		if depth == 0 && t.k == kID && (u.f.at(j-1).p("(") || u.f.at(j-1).p(",")) {
			if o := u.f.unitAt(j).owner(t.v); o != nil && o.bound[t.v] == 1 {
				s, ok := o.names[t.v]
				if !ok {
					s, ok = o.tally.value[t.v]
				}
				if ok && holdsBase(o, s, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

// unreadExport is unread for an imported name: for a module in the
// scripts, the export's own binding decides; a module id shared by two
// builds is unknown; a module that was not read belongs to a library.
func (r *resolver) unreadExport(imp imported, rest []string) bool {
	mod, name := imp.mod, imp.name
	if imp.ns {
		if len(rest) == 0 {
			return false
		}
		name = rest[0]
	}
	for range maxDepth {
		if r.dup[mod] {
			return true
		}
		m, ok := r.units[mod]
		if !ok {
			return false
		}
		e, ok := m.exports[name]
		switch {
		case !ok || e.isValue:
			return false
		case e.mod != "":
			mod, name = e.mod, e.name
			continue
		}
		return unreadBinding(m, e.local)
	}
	return true
}

// addresses reports whether every value is an API address: a
// root-relative path or a full URL that names something (not the bare
// root, which is also a string separator) and is not a static file.
func addresses(vals []string) bool {
	for _, v := range vals {
		path := v
		if rest, ok := strings.CutPrefix(v, "https://"); ok {
			path = "/" + strings.SplitN(rest, "/", 2)[len(strings.SplitN(rest, "/", 2))-1]
		} else if rest, ok := strings.CutPrefix(v, "http://"); ok {
			path = "/" + strings.SplitN(rest, "/", 2)[len(strings.SplitN(rest, "/", 2))-1]
		} else if !strings.HasPrefix(v, "/") {
			return false
		}
		if !strings.HasPrefix(v, "http") && !letters.MatchString(path) || staticFile.MatchString(path) {
			return false
		}
	}
	return true
}

// staticFile matches a segment that names a file a page loads, which is
// never a route or a client's base.
var staticFile = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|svg|ico|webp|avif|bmp|css|map|woff2?|ttf|otf|eot|mp4|webm|mp3|wav|pdf|js|mjs|html?|txt|xml)$`)

// arrowAt reports whether an arrow function starts at i: x => ...,
// (a, b) => ..., or async ... => ....
func arrowAt(f *file, i int) bool {
	if f.at(i).id("async") {
		i++
	}
	switch {
	case f.at(i).k == kID && f.at(i+1).p("=>"):
		return true
	case f.at(i).p("("):
		return f.at(f.closing(i) + 1).p("=>")
	}
	return false
}

// holdsFunction reports whether lo..hi contains a function: such an
// argument is code, not an address.
func holdsFunction(f *file, lo, hi int) bool {
	for j := lo; j < hi; j++ {
		if f.ts[j].p("=>") || f.ts[j].id("function") {
			return true
		}
	}
	return false
}

// collectClient records a client set up at i in out, or in poisoned if
// its base is overwritten with an unknown value.
func (r *resolver) collectClient(f *file, i int, out map[string][]string, parents map[string]string) {
	member := f.at(i-1).p(".") || f.at(i-1).p("?.")
	if f.ts[i].k != kID || member && !f.at(i-1).p(".") || member && !f.at(i-2).id("this") && !shared(f, i) {
		return // a member, except this.name and a property every instance shares
	}
	if member && f.at(i-2).id("this") && f.at(i+1).p("=") {
		// this.name set here, to whatever: not a property every instance
		// shares through its prototype
		r.thisSet[r.receiver(f.unitAt(i), []string{"this", f.at(i).v}, i)] = true
	}
	if key := r.forwardedClient(f, i); key != "" {
		// made by a factory whose verb methods forward their own verb to
		// one request function: its base is what the factory makes of its
		// options, which is not read, so its requests are partial
		r.poisoned[key], r.runtime[key], r.forwarded[key] = true, true, true
		return
	}
	key, base, w, maker := r.clientSetAt(f, i)
	set := key != "" // set up here, not by an interceptor
	if key == "" {
		var unread string
		key, base, unread = r.interceptorBase(f, i)
		if unread != "" {
			r.tainted[unread] = true // an interceptor whose handler is not read
		}
	}
	if maker != "" {
		if key != "" {
			parents[key] = maker
		}
		return
	}
	if !set {
		if key != "" {
			// an interceptor that sets the base, the url or the method: what
			// follows a base read at run time is not known either
			r.tainted[key] = true
		}
	}
	if key != "" && (base == nil || out[key] != nil && strings.HasPrefix(key, thisKey(f, ""))) {
		// unknown, or set on this outside a class more than once: which
		// function's this a request goes through cannot be told
		r.poisoned[key] = true
		if base == nil {
			// a base key given a value read at run time, or an interceptor
			// that sets one, which taints it above
			r.runtime[key] = true
		}
	}
	if key != "" && base != nil {
		out[key] = capped(append(out[key], base...))
		if w != nil {
			r.written[key] = append(r.written[key], *w)
		}
	}
}

// interceptorBase reads a client whose base is set by its request
// interceptor, api.interceptors.request.use(c => (c.baseURL = "/api",
// c)), and returns its key and base. A handler it cannot read - a function
// named, an async one - changes nothing it knows of, and its client's key
// comes back as unread.
func (r *resolver) interceptorBase(f *file, i int) (key string, base []string, unread string) {
	if f.at(i-1).p(".") || f.at(i-1).p("?.") {
		return "", nil, "" // read from the start of its path: this.http.interceptors...
	}
	names, j := memberPath(f, i)
	n := len(names)
	if n < 4 || names[n-3] != "interceptors" || names[n-2] != "request" || names[n-1] != "use" || !f.at(j).p("(") {
		return "", nil, ""
	}
	recv := names[:n-3]
	body, fn, param, two, ok := interceptorHandler(f, j)
	if !ok || two && !r.keepsRequest(f, fn, param) {
		return "", nil, r.receiver(f.unitAt(i), recv, i)
	}
	end := f.closing(j)
	key = r.receiver(f.unitAt(i), recv, i)
	for k := body; k < end; k++ {
		if r.over() || f.ts[k].id("interceptors") && k > body {
			// another interceptor inside: what this one sends is not read,
			// and reading each nested one whole would cost the square of
			// their depth
			return key, nil, ""
		}
		prop, at, ok := configWrite(f, k, param)
		switch {
		case ok && baseKeys[prop] && f.at(at).p("="):
			if conditional(f, k, fn) {
				return key, nil, "" // a base for some requests: which, is not read
			}
			stop := exprEnd2(f, at+1, end)
			return key, r.expression(f.unitAt(k), f, at+1, stop, k, 0), ""
		case ok && (prop == "url" || prop == "method"):
			// the request's address or method rewritten: how is not read,
			// so its routes are not known
			return key, nil, ""
		case f.at(k).p("{") && objectOpen(f, k) && configObject(f, k, fn, param):
			// ({...c, baseURL}), return {...c, baseURL}, Object.assign(c, {baseURL})
			if base, _, found := r.objectBase(f.unitAt(k), f, k); found {
				if conditional(f, k, fn) {
					return key, nil, ""
				}
				return key, base, ""
			}
		}
	}
	return "", nil, ""
}

// interceptorHandler reads the function handed to use( at j: where it
// starts, where its body opens and the name of its config parameter.
func interceptorHandler(f *file, j int) (body, fn int, param string, two, ok bool) {
	body = j + 1
	if f.at(body).p("(") && f.at(body+1).id("function") {
		body++ // use((function(e){...})), as a bundle writes it
	}
	fnKw := b2i(f.at(body).id("function"))
	if p := body + fnKw; f.at(p).p("(") && f.at(p+1).k == kID && f.at(p+2).p(",") && f.at(p+3).k == kID && f.at(p+4).p(")") &&
		(fnKw == 1 || f.at(p+5).p("=>")) {
		// (request, options) => ...: a handler given a request to send
		return body, functionBody(f, body), f.at(p + 1).v, true, true
	}
	switch {
	case f.at(body).k == kID && f.at(body+1).p("=>"):
		param = f.at(body).v
	case f.at(body).p("(") && f.at(body+1).k == kID && f.at(body+2).p(")") && f.at(body+3).p("=>"),
		f.at(body).id("function") && f.at(body+1).p("(") && f.at(body+2).k == kID && f.at(body+3).p(")"):
		param = f.at(body + 1 + b2i(f.at(body).id("function"))).v
	default:
		return 0, 0, "", false, false
	}
	return body, functionBody(f, body), param, false, true
}

// keepsRequest reports whether the interceptor whose body starts at fn,
// given the request as param, sends that request's address on as it was:
// every return gives back the request, or a request made from it - new
// Request(request, init) - by way of names that hold nothing else. A
// handler that returns anything else may send any address.
func (r *resolver) keepsRequest(f *file, fn int, param string) bool {
	if !f.at(fn).p("{") {
		return f.at(fn).id(param) && exprEnd2(f, fn, len(f.ts)) == fn+1
	}
	shut := f.closing(fn)
	// what each name of the body is assigned, by where its value starts
	values := map[string][]int{}
	for k := fn + 1; k < shut; k++ {
		if r.over() || f.ts[k].id("interceptors") {
			return false // another interceptor inside: not read, as interceptorBase does not, and each read whole would cost the square of their depth
		}
		if t := f.ts[k]; t.k == kID && !f.at(k-1).p(".") && f.at(k+1).p("=") {
			if t.v == param {
				return false // the request replaced
			}
			values[t.v] = append(values[t.v], k+2)
		}
	}
	same := map[string]bool{param: true}
	names := slices.Sorted(maps.Keys(values))
	for range 3 { // a name holding a name holding the request, and no deeper
		for _, name := range names {
			vs := values[name]
			if !same[name] && slices.IndexFunc(vs, func(v int) bool { return !madeFrom(f, v, same) }) < 0 {
				same[name] = true
			}
		}
	}
	returned := false
	for k := fn + 1; k < shut; k++ {
		if !f.ts[k].id("return") || nestedFunction(f, k, fn) {
			continue
		}
		last := k + 1
		end := exprEnd2(f, last, shut)
		for end < shut && f.at(end).p(",") {
			last = end + 1 // the value of a comma expression is its last
			end = exprEnd2(f, last, shut)
		}
		if end != last+1 || !same[f.at(last).v] || f.at(last).k != kID {
			return false
		}
		returned = true
	}
	return returned
}

// madeFrom reports whether the value at v is a name of same, or new
// Request(x, ...) with x one of them: the same address.
func madeFrom(f *file, v int, same map[string]bool) bool {
	end := exprEnd2(f, v, len(f.ts))
	if f.at(v).k == kID && same[f.at(v).v] && end == v+1 {
		return true
	}
	return f.at(v).id("new") && f.at(v+1).id("Request") && f.at(v+2).p("(") && f.at(v+3).k == kID && same[f.at(v+3).v] &&
		(f.at(v+4).p(",") || f.at(v+4).p(")")) && int(f.pair[v+2]) == end-1
}

// nestedFunction reports whether k is inside a function nested in the
// one whose body opens at fn.
func nestedFunction(f *file, k, fn int) bool {
	for e := int(f.encl[k]); e > fn; e = int(f.encl[e]) {
		if f.ts[e].p("{") && (f.at(e-1).p("=>") || f.at(e-1).p(")") && f.at(int(f.pair[e-1])-1).id("function")) {
			return true
		}
	}
	return false
}

// configWrite reads a write to the interceptor's config at k: c.name = or
// c["name"] =, also +=. It returns the property and where the operator is.
func configWrite(f *file, k int, param string) (string, int, bool) {
	if !f.at(k).id(param) || f.at(k-1).p(".") {
		return "", 0, false
	}
	switch {
	case f.at(k+1).p(".") && f.at(k+2).k == kID && (f.at(k+3).p("=") || f.at(k+3).p("+=")):
		return f.at(k + 2).v, k + 3, true
	case f.at(k+1).p("[") && f.at(k+2).k == kStr && f.at(k+3).p("]") && (f.at(k+4).p("=") || f.at(k+4).p("+=")):
		return f.at(k + 2).v, k + 4, true
	}
	return "", 0, false
}

// functionBody returns where the body of the function starting at k
// opens: the brace of a block, or the first token of an arrow's
// expression.
func functionBody(f *file, k int) int {
	if f.at(k).id("function") {
		return f.closing(k+1) + 1
	}
	for ; k < len(f.ts); k++ {
		if f.at(k).p("=>") {
			return k + 1
		}
	}
	return k
}

// conditional reports whether what is written at k is written only on a
// condition: inside a block or branch of the function body at fn, or as
// an if's statement, a choice's branch or one side of && or ||.
func conditional(f *file, k, fn int) bool {
	for e := int(f.encl[k]); e > fn; e = int(f.encl[e]) {
		if f.ts[e].p("{") && !objectOpen(f, e) {
			return true // a block of its own: if, else, a loop
		}
		if f.ts[e].p("(") && f.at(e-1).k == kID {
			break // a call's argument: Object.assign(c, {...})
		}
	}
	switch prev := f.at(statementStart(f, k) - 1); {
	case prev.p(")"):
		open := int(f.pair[statementStart(f, k)-1])
		return open >= 0 && (f.at(open-1).id("if") || f.at(open-1).id("while") || f.at(open-1).id("for"))
	case prev.id("else"), prev.p("?"), prev.p(":"), prev.p("&&"), prev.p("||"), prev.p("??"):
		return true
	}
	return false
}

// statementStart returns where the expression holding k begins at its own
// level: after the ;, {, (, comma or keyword before it.
func statementStart(f *file, k int) int {
	for j := k - 1; j >= 0; j-- {
		t := f.ts[j]
		switch {
		case t.p(")") || t.p("]") || t.p("}"):
			if int(f.pair[j]) < 0 || f.ts[j].p("}") && !objectOpen(f, int(f.pair[j])) {
				return j + 1
			}
			if t.p(")") {
				if open := int(f.pair[j]); f.at(open-1).id("if") || f.at(open-1).id("while") || f.at(open-1).id("for") {
					return j + 1
				}
			}
			j = int(f.pair[j])
		case t.p(";") || t.p("{") || t.p("(") || t.p(",") || t.p("=>") || t.id("return") || t.id("else"):
			return j + 1
		case t.p("?") || t.p(":") || t.p("&&") || t.p("||") || t.p("??"):
			return j + 1
		}
	}
	return 0
}

// configObject reports whether the object at k is the interceptor's
// config as it hands it on: what the function returns - its arrow's
// expression, or after return - or what is assigned onto the config with
// Object.assign(c, {...}). An object written into the config's data or
// headers is not.
func configObject(f *file, k, fn int, param string) bool {
	prev := f.at(k - 1)
	switch {
	case prev.id("return"):
		return true
	case k == fn, prev.p("(") && k-1 == fn:
		return true // c => ({...c, baseURL})
	case prev.p(",") && f.at(k-2).id(param) && f.at(k-3).p("(") && f.at(k-4).id("assign") && f.at(k-5).p("."):
		return true // Object.assign(c, {...})
	}
	return false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// memberPath reads a.b.c at i and returns its names and end.
func memberPath(f *file, i int) ([]string, int) {
	if f.at(i).k != kID {
		return nil, i
	}
	names := []string{f.at(i).v}
	j := i + 1
	for (f.at(j).p(".") || f.at(j).p("?.")) && f.at(j+1).k == kID {
		names = append(names, f.at(j+1).v)
		j += 2
	}
	return names, j
}

// objectBase returns the client base the object at open sets, how it is
// written, and whether it sets one at all: a base it sets to an unknown
// value comes back nil and found.
func (r *resolver) objectBase(u *unit, f *file, open int) (base []string, w *baseForm, found bool) {
	end := f.closing(open)
	for j := open + 1; j < end; j = exprEnd2(f, j, end) + 1 {
		if int(f.encl[j]) == open && baseAccessorAt(f, j) {
			return nil, nil, true // computed when read: the base is unknown
		}
		lo, key, ok := baseKeyAt(f, j)
		if !ok || int(f.encl[j]) != open {
			continue
		}
		stop := exprEnd2(f, lo, end)
		base = r.expression(u, f, lo, stop, j, 0)
		if key == "prefix" && !addresses(base) {
			return nil, nil, false // a prefix of something other than an address, such as keys or names
		}
		for k := stop; k < end; k = exprEnd2(f, k+1, end) {
			if f.at(k+1).p("...") && int(f.encl[k+1]) == open {
				return nil, nil, true // a spread after it may set another: the base is unknown
			}
		}
		return base, baseFormAt(u, f, lo, stop), true
	}
	return nil, nil, false
}

// baseKeyAt reports whether a property with a base key starts at j:
// baseURL: v, "baseURL": v, ["baseURL"]: v, or the shorthand {baseURL}.
// It returns where its value starts and the key.
func baseKeyAt(f *file, j int) (int, string, bool) {
	t := f.at(j)
	switch {
	case (t.k == kID || t.k == kStr) && baseKeys[t.v] && f.at(j+1).p(":") && !f.at(j-1).p(".") && !f.at(j-1).p("?"):
		return j + 2, t.v, true
	case t.p("[") && f.at(j+1).k == kStr && baseKeys[f.at(j+1).v] && f.at(j+2).p("]") && f.at(j+3).p(":"):
		return j + 4, f.at(j + 1).v, true
	case t.k == kID && baseKeys[t.v] && (f.at(j-1).p("{") || f.at(j-1).p(",")) && (f.at(j+1).p(",") || f.at(j+1).p("}")):
		if e := f.encl[j]; e >= 0 && f.ts[e].p("{") && !f.at(int(e)-1).id("import") && !f.at(int(e)-1).id("export") {
			return j, t.v, true // the shorthand: its value is the name itself
		}
	}
	return 0, "", false
}

// baseAccessorAt reports whether a property at j gives a base key by code
// run when it is read: get baseURL() {...}, set baseURL(v) {...}, or the
// method baseURL() {...}.
func baseAccessorAt(f *file, j int) bool {
	t := f.at(j)
	if (t.id("get") || t.id("set")) && !f.at(j+1).p("(") {
		j++
		t = f.at(j)
	}
	return (t.k == kID || t.k == kStr) && baseKeys[t.v] && f.at(j+1).p("(") && !f.at(j-1).p(".")
}

// shared reports whether the member set at i is shared by every
// instance: X.prototype.name, or app.config.globalProperties.name.
func shared(f *file, i int) bool {
	return f.at(i-1).p(".") && (f.at(i-2).id("prototype") || f.at(i-2).id("globalProperties"))
}

// thisKey is the key of this.name outside a class where no constructor
// function is known: one per file.
func thisKey(f *file, name string) string {
	return "this\x00" + f.key + "\x00-\x00" + name
}

// constructorOf returns the constructor function the this in u belongs
// to, outside class syntax: function X(){...}, or a method assigned as
// X.prototype.m = function(){...}. X is identified with the scope that
// binds it, since minifiers give many constructors one name. Arrows have
// no this of their own and are passed through.
func constructorOf(u *unit) string {
	f := u.f
	for ; u != nil; u = u.parent {
		if !u.fn || u.block {
			continue
		}
		open := u.def.at
		if !f.at(open).p("(") || f.at(f.closing(open)+1).p("=>") {
			continue // an arrow
		}
		k := open - 1
		if f.at(k).k == kID && f.at(k-1).id("function") {
			if f.at(k - 2).p("=") {
				k -= 2 // X.prototype.m = function m(){}
			} else {
				return ownedName(f, u.parent, k) // function X(){}
			}
		} else if f.at(k).id("function") && f.at(k-1).p("=") {
			k-- // X.prototype.m = function(){}
		} else if f.at(k).id("function") && f.at(k-1).p(":") && f.at(k-2).id("value") {
			// {key: "m", value: function(){}} in the list a class compiler
			// hands its helper with the constructor: helper(X, [...])
			if x, ok := compiledClass(f, k); ok {
				return ownedName(f, u.parent, x)
			}
			return ""
		} else {
			return ""
		}
		if f.at(k-1).k == kID && f.at(k-2).p(".") && f.at(k-3).id("prototype") && f.at(k-4).p(".") && f.at(k-5).k == kID {
			return ownedName(f, u.parent, k-5)
		}
		if f.at(k-1).k == kID && f.at(k-2).p(".") && f.at(k-3).id("this") {
			continue // this.m = function(){} in a constructor: its this is the instance
		}
		return ""
	}
	return ""
}

// compiledClass returns where the constructor is named for a method
// written {key, value: function(){}} at k in a compiled class's list of
// methods: helper(X, [{...}, ...]).
func compiledClass(f *file, k int) (int, bool) {
	obj := int(f.encl[k])
	if obj < 0 || !f.ts[obj].p("{") {
		return 0, false
	}
	list := int(f.encl[obj])
	if list < 0 || !f.ts[list].p("[") || !f.at(list-1).p(",") || f.at(list-2).k != kID || !f.at(list-3).p("(") {
		return 0, false
	}
	return list - 2, true
}

// ownedName is the name at i with the scope that binds it.
func ownedName(f *file, u *unit, i int) string {
	if u == nil {
		return ""
	}
	o := u.owner(f.at(i).v)
	if o == nil {
		return ""
	}
	return itoa(o.lo) + ":" + f.at(i).v
}

// clientKey returns the key of the client that name = at i binds: a name,
// a class field, or this.name.
func (r *resolver) clientKey(f *file, u *unit, i int) string {
	if f.at(i - 1).p(".") {
		if f.at(i - 2).id("this") {
			return r.receiver(u, []string{"this", f.at(i).v}, i)
		}
		if shared(f, i) {
			return "shared\x00" + f.at(i).v
		}
		return ""
	}
	if classField(f, i) {
		return r.receiver(u, []string{"this", f.at(i).v}, i)
	}
	return r.receiver(u, []string{f.at(i).v}, i)
}

// receiver identifies the client named by names at at, whatever a module
// calls it: an import followed to its exporting module, a class field, or
// a name in its binding unit. It returns "" if that cannot be determined.
func (r *resolver) receiver(u *unit, names []string, at int) string {
	if len(names) == 0 {
		return ""
	}
	head := names[0]
	if head == "this" {
		if len(names) < 2 {
			return ""
		}
		c := u.classAt(at)
		if c == nil {
			if ctor := constructorOf(u); ctor != "" {
				return thisKey(u.f, ctor+"\x00"+strings.Join(names[1:], "."))
			}
			return thisKey(u.f, strings.Join(names[1:], "."))
		}
		return "this\x00" + u.f.key + "\x00" + itoa(c.lo) + "\x00" + strings.Join(names[1:], ".")
	}
	for depth := 0; u != nil && depth < maxDepth; depth++ {
		if imp, ok := u.imports[head]; ok {
			return r.importKey(imp, names[1:])
		}
		if u.bound[head] > 0 {
			if u.bound[head] != 1 {
				return ""
			}
			if r.dup[u.key] {
				return "" // two builds' modules share an id: the client's owner is ambiguous
			}
			return r.nameKey(u, names)
		}
		u = u.parent
	}
	if u == nil {
		// bound nowhere in its file: a global shared by every script on the
		// page, such as a library loaded by a script tag
		return "global\x00" + strings.Join(names, ".")
	}
	return ""
}

// nameKey returns the key of the client names, bound in u. The key uses
// the binding scope, not just the file, because minifiers reuse the same
// few names in every function. A name bound once to another lone name
// takes that name's key: const api = client; export default api.
func (r *resolver) nameKey(u *unit, names []string) string {
	for range maxDepth {
		sp, ok := u.names[names[0]]
		if !ok || sp.hi != sp.lo+1 || u.f.ts[sp.lo].k != kID {
			break
		}
		other := u.f.ts[sp.lo].v
		o := u.f.unitAt(sp.lo).owner(other)
		if o == nil || o.bound[other] != 1 || o.imports[other].mod != "" {
			break
		}
		u, names = o, append([]string{other}, names[1:]...)
	}
	return "name\x00" + u.f.key + "\x00" + itoa(u.lo) + "\x00" + strings.Join(names, ".")
}

// importKey identifies an import and the member path after it, following
// re-exports to the exporting module.
func (r *resolver) importKey(imp imported, rest []string) string {
	mod, name := imp.mod, imp.name
	if imp.ns {
		if len(rest) == 0 {
			return "module\x00" + mod
		}
		name, rest = rest[0], rest[1:] //nolint:gosec // rest is not empty: checked above
		if imp.interop && name == "a" {
			name = "default"
		}
	}
	for range maxDepth {
		m, ok := r.units[mod]
		if !ok {
			break
		}
		e, ok := m.exports[name]
		if !ok {
			break
		}
		if e.mod == "" {
			if e.isValue || m.bound[e.local] != 1 {
				break
			}
			return r.nameKey(m, append([]string{e.local}, rest...))
		}
		mod, name = e.mod, e.name
	}
	return "import\x00" + mod + "\x00" + strings.Join(append([]string{name}, rest...), ".")
}

// clientAt returns the client a request at i is sent through: the
// receiver of .get(...) and similar calls, or the callee an object
// {url: ...} is passed to.
func clientAt(f *file, i int) ([]string, int) {
	prev := f.at(i - 1)
	switch {
	case prev.p("(") && f.at(i-2).k == kID && (f.at(i-3).p(".") || f.at(i-3).p("?.")):
		return receiverBefore(f, i-4)
	case prev.p("(") && f.at(i-2).k == kID && !notNames[f.at(i-2).v]:
		return pathBefore(f, i-2) // the client called directly: api(path)
	case prev.p(":") && f.at(i-2).id("url"):
		e := int(f.encl[i])
		if e <= 0 || !f.ts[e].p("{") || !f.at(e-1).p("(") {
			return nil, 0
		}
		callee := e - 2
		if f.at(callee).id("request") && f.at(callee-1).p(".") {
			return pathBefore(f, callee-2)
		}
		if f.at(callee).p(")") {
			return bundledCallee(f, callee)
		}
		if f.at(callee).k == kID && (f.at(callee-1).p(".") || f.at(callee-1).p("?.")) {
			return receiverBefore(f, callee-2) // client.get({url})
		}
		return pathBefore(f, callee)
	}
	return nil, 0
}

// receiverBefore reads the client a method is called on, ending at k: a
// name or a member path, or the default of a client a caller may replace,
// (options.client ?? api).get(...), which is the client unless one is
// given.
func receiverBefore(f *file, k int) ([]string, int) {
	if !f.at(k).p(")") {
		return pathBefore(f, k)
	}
	open := int(f.pair[k])
	if open < 0 || f.at(open-1).k == kID || f.at(open-1).p(")") || f.at(open-1).p("]") {
		return nil, 0 // a call's result, not a grouping
	}
	names, start := pathBefore(f, k-1)
	if names == nil || int(f.encl[start]) != open {
		return nil, 0
	}
	if op := f.at(start - 1); op.p("??") || op.p("||") {
		return names, start
	}
	return nil, 0
}

// bundledCallee reads the import a bundle calls, ending at the ) at k: (0,
// r.A) as webpack 5 and others write it, or Object(r["a"]) as webpack 4
// does.
func bundledCallee(f *file, k int) ([]string, int) {
	open := int(f.pair[k])
	if open < 0 {
		return nil, 0
	}
	switch {
	case f.at(open+1).is(kNum, "0") && f.at(open+2).p(","):
		if names, start := pathBefore(f, k-1); start == open+3 {
			return names, start
		}
	case f.at(open - 1).id("Object"):
		// r.a or r["a"], and nothing else
		if names, start := pathBefore(f, k-1); start == open+1 {
			return names, start
		}
		if f.at(open+1).k == kID && f.at(open+2).p("[") && f.at(open+3).k == kStr && f.at(open+4).p("]") && open+5 == k {
			return []string{f.at(open + 1).v, f.at(open + 3).v}, open + 1
		}
	}
	return nil, 0
}

// pathBefore reads a.b.c ending at k and returns its names and start, or
// none if something other than a name starts it.
func pathBefore(f *file, k int) ([]string, int) {
	var names []string
	for f.at(k).k == kID {
		names = append([]string{f.at(k).v}, names...)
		if !f.at(k-1).p(".") && !f.at(k-1).p("?.") {
			if f.at(k-1).p(")") || f.at(k-1).p("]") {
				return nil, 0 // a call's result, not a name
			}
			return names, k
		}
		k -= 2
	}
	return nil, 0
}

// baseAt returns the key and base of the client the request at i goes
// through, or nil.
func (r *resolver) baseAt(clients map[string][]string, f *file, u *unit, i int) (string, []string) {
	names, start := clientAt(f, i)
	if names == nil {
		return "", nil
	}
	key := r.clientKeyOf(u, names, start)
	if b := clients[key]; b != nil || names[0] != "this" || r.inst != nil {
		return key, b
	}
	if base, ok := r.injectedBase(f, start, names); ok && base != nil {
		return key, base // read with no instance: the base every new C(...) gives it
	}
	return key, nil
}

// ownBaseUnread reports whether a request names a base of its own whose
// value cannot be read.
func (r *resolver) ownBaseUnread(u *unit, f *file, i, end int) bool {
	base, found := r.optionBase(u, f, i, end)
	return found && base == nil
}

// madeAt reads the base of a client made and used in one expression:
// x.create({baseURL: "/api"}).get(path). found says the options name a
// base; base is nil where its value is unknown.
func (r *resolver) madeAt(u *unit, f *file, i int) (base []string, found bool) {
	if !f.at(i-1).p("(") || f.at(i-2).k != kID || !f.at(i-3).p(".") || !f.at(i-4).p(")") {
		return nil, false
	}
	k := int(f.pair[i-4])
	callee := f.at(k - 1)
	made := callee.k == kID && f.at(k-2).id("new") // new C({...}).get(path)
	derived := (callee.id("create") || callee.id("extend")) && f.at(k-2).p(".")
	if !made && !derived {
		return nil, false // what any other call returns is not known to be a client
	}
	if f.at(k+1).p("{") && f.closing(k+1) == i-5 {
		if base, _, found = r.objectBase(u, f, k+1); found {
			return base, found
		}
	} else if !f.at(k + 1).p(")") {
		return nil, false // made from something other than options
	}
	if derived {
		// x.create({timeout}).get(path): x's base, as a bound instance takes it
		names, start := pathBefore(f, k-3)
		if names == nil {
			return nil, false
		}
		key := r.receiver(u, names, start)
		if r.poisoned[key] {
			return nil, true
		}
		if b := r.clients[key]; b != nil {
			return b, true
		}
	}
	return nil, false
}

// clientKeyOf is receiver, except that this.name of nothing the scripts
// set on this is the property every instance shares, if one is set.
func (r *resolver) clientKeyOf(u *unit, names []string, start int) string {
	key := r.receiver(u, names, start)
	if names[0] == "this" && len(names) == 2 && r.clients[key] == nil && !r.poisoned[key] {
		if k, ok := r.superClient(u.f, start, names); ok {
			return k // this.http a class it extends sets up
		}
	}
	if names[0] == "this" && len(names) == 2 && r.clients[key] == nil && !r.poisoned[key] && !r.thisSet[key] {
		if k := "shared\x00" + names[1]; r.clients[k] != nil || r.poisoned[k] {
			return k
		}
	}
	return key
}

// superClient finds the key of this.X in a class the class at start
// extends, where that class sets X up and none between writes it.
func (r *resolver) superClient(f *file, start int, names []string) (string, bool) {
	cf, c := f, f.top.classAt(start)
	for depth := 0; c != nil && c.super != "" && depth < maxSupers; depth++ {
		if c.written[names[1]] {
			return "", false
		}
		cf, c = r.classByName(cf, cf.unitAt(c.lo-1), c.super)
		if c == nil {
			return "", false
		}
		k := r.receiver(cf.unitAt(c.lo), names, c.lo)
		if r.clients[k] != nil || r.poisoned[k] {
			return k, true
		}
	}
	return "", false
}

// joinBase joins a client's base and a path as such clients do: one slash
// between them. A full URL path keeps its own origin.
func joinBase(bases, paths []string) ([]string, bool) {
	var out []string
	routed := false // whether a value built with the base is a route
	for _, p := range paths {
		if strings.HasPrefix(p, "http:") || strings.HasPrefix(p, "https:") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, runtimeBase) {
			// a full URL keeps its own origin, and a base read at run time,
			// which may be one, its own place
			out = append(out, p)
			continue
		}
		for _, b := range bases {
			v := b
			if p != "" {
				v = strings.TrimRight(b, "/") + "/" + strings.TrimLeft(p, "/")
			}
			out = append(out, v)
			routed = routed || shape(v) != ""
		}
	}
	return capped(out), routed
}

// A request interceptor that rewrites every request's URL, as in
// X.clone({url: base + X.url}) on the request it receives, a pattern one
// framework's clients use, acts as a base for the requests a service
// sends through the client it keeps on this. It is used only when the
// scripts contain exactly one such rewriting: with two, which one applies
// where is unknown.

// rewrite is how the scripts rewrite every request URL: prefix + url +
// suffix. A guarded rewrite applies only to URLs starting with none of
// skip, as in url.startsWith("http") || url.startsWith("/") ? next(req) :
// next(req.clone({url: base + req.url})); an unguarded one applies only
// to URLs starting with a slash.
type rewrite struct {
	prefix, suffix string
	guarded        bool
	skip           string // prefixes the guard lets pass, joined by \x00
}

// rewriteOf returns the scripts' single URL rewriting, or nil if there is
// none or more than one.
func (r *resolver) rewriteOf(files []*file) *rewrite {
	var found []rewrite
	for _, f := range files {
		for i := range max(len(f.ts)-4, 0) {
			if f.at(i).k != kID || !f.at(i+1).p(".") || !f.at(i+2).id("clone") || !f.at(i+3).p("(") || !f.at(i+4).p("{") {
				continue
			}
			req := f.at(i).v
			open := i + 4
			end := f.closing(open)
			for j := open + 1; j < end; j++ {
				if !f.at(j).id("url") || !f.at(j+1).p(":") || int(f.encl[j]) != open {
					continue
				}
				stop := exprEnd2(f, j+2, end)
				if rw, ok := r.rewriteAt(f, j+2, stop, req); ok {
					if skip, ok := guard(f, i, req); ok {
						rw.guarded, rw.skip = true, strings.Join(skip, "\x00")
					}
					found = append(found, rw)
				} else if readsURL(f, j+2, stop, req) {
					r.rewriteUnknown = true // req.url rewritten in a way not read
				}
			}
		}
	}
	r.rewriting = r.rewriting || len(found) > 0
	if len(found) == 0 {
		return nil
	}
	for _, rw := range found[1:] {
		if rw != found[0] {
			return nil
		}
	}
	return &found[0]
}

// readsURL reports whether the expression at s..e reads req.url, in a
// template or as operands.
func readsURL(f *file, s, e int, req string) bool {
	for k := s; k < e; k++ {
		t := f.at(k)
		if t.id(req) && f.at(k+1).p(".") && f.at(k+2).id("url") {
			return true
		}
		if t.k == kTpl && slices.ContainsFunc(t.parts(), func(p part) bool { return p.expr && isURLOf(p.s, req) }) {
			return true
		}
	}
	return false
}

// rewriteAt reads base + req.url + rest, as a template or a
// concatenation, in which every other part is known.
func (r *resolver) rewriteAt(f *file, s, e int, req string) (rewrite, bool) {
	u := f.unitAt(s)
	var parts []string // known text, with urlMark for req.url
	urls := 0
	if e == s+1 && f.at(s).k == kTpl {
		for _, p := range f.at(s).parts() {
			switch {
			case p.expr && isURLOf(p.s, req):
				parts, urls = append(parts, urlMark), urls+1
			case p.expr:
				v, _ := r.template(u, []part{p}, s, 0)
				if len(v) != 1 || anyUnknown(v) {
					return rewrite{}, false
				}
				parts = append(parts, v[0])
			default:
				parts = append(parts, p.s)
			}
		}
	} else {
		nodes, end := chain(f, s, e)
		if nodes == nil || end != e {
			return rewrite{}, false
		}
		for _, n := range nodes {
			if n.k == 'r' && len(n.names) == 2 && n.names[0] == req && n.names[1] == "url" {
				parts, urls = append(parts, urlMark), urls+1
				continue
			}
			v, _ := r.value(u, n, s, 0)
			if len(v) != 1 || anyUnknown(v) {
				return rewrite{}, false
			}
			parts = append(parts, v[0])
		}
	}
	return rewriteOfParts(parts, urls)
}

// urlMark stands for req.url among a rewrite's parts.
const urlMark = "\x01"

// isURLOf reports whether an expression's source is req.url.
func isURLOf(src, req string) bool {
	ts := lex(src, exprTokens)
	return len(ts) == 3 && ts[0].id(req) && ts[1].p(".") && ts[2].id("url")
}

// rewriteOfParts returns the text before and after req.url, which must
// occur once with something before it.
func rewriteOfParts(parts []string, urls int) (rewrite, bool) {
	if urls != 1 {
		return rewrite{}, false
	}
	var before, after strings.Builder
	seen := false
	for _, p := range parts {
		switch {
		case p == urlMark && !seen:
			seen = true
		case seen:
			after.WriteString(p)
		default:
			before.WriteString(p)
		}
	}
	return rewrite{prefix: before.String(), suffix: after.String()}, before.Len() > 0
}

// rewritten returns a request's URLs at i after the scripts' rewriting.
// It applies only to a service's this.client.get("/path") and returns nil
// for any other request.
func (r *resolver) rewritten(f *file, i int, vals []string) []string {
	if r.rewrite == nil {
		return nil
	}
	if !serviceRequest(f, i) {
		return nil
	}
	var out []string
	for _, v := range vals {
		switch {
		case r.rewrite.guarded:
			if !slices.ContainsFunc(strings.Split(r.rewrite.skip, "\x00"), func(p string) bool { return strings.HasPrefix(v, p) }) {
				out = append(out, r.rewrite.prefix+v+r.rewrite.suffix)
			}
		case strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//"):
			out = append(out, r.rewrite.prefix+v+r.rewrite.suffix)
		}
	}
	return out
}

// serviceRequest reports whether the request at i is a service's
// this.client.get(path), the kind the scripts' URL rewriting applies to.
func serviceRequest(f *file, i int) bool {
	names, _ := clientAt(f, i)
	return len(names) == 2 && names[0] == "this" && f.at(i-1).p("(") && methods[f.at(i-2).v] != ""
}

// passes reports whether the scripts' rewriting lets every value through
// unchanged: its guard names a prefix each value starts with.
func (r *resolver) passes(vals []string) bool {
	if r.rewrite == nil || !r.rewrite.guarded || len(vals) == 0 {
		return false
	}
	skip := strings.Split(r.rewrite.skip, "\x00")
	for _, v := range vals {
		if !slices.ContainsFunc(skip, func(p string) bool { return strings.HasPrefix(v, p) }) {
			return false
		}
	}
	return true
}

// guard reads the condition a rewrite of req at i is made under: a
// ternary whose condition tests req.url with startsWith and whose other
// branch passes the request on unchanged. It returns the tested
// prefixes, which pass unrewritten.
func guard(f *file, i int, req string) ([]string, bool) {
	call := int(f.encl[i]) // the ( of next(req.clone(...))
	if call < 1 || !f.at(call-2).p(":") {
		return nil, false
	}
	level := f.encl[call-2]
	var skip []string
	q := -1
	for j := call - 3; j >= 0; j-- {
		t := f.ts[j]
		if (t.p(")") || t.p("]") || t.p("}")) && f.pair[j] >= 0 && f.encl[j] == level {
			j = int(f.pair[j]) // skip a group whole: its call is read at its name
			continue
		}
		if f.encl[j] != level {
			break
		}
		if t.p("?") && q < 0 {
			q = j
			continue
		}
		if q < 0 {
			continue
		}
		if t.k == kP && (t.p(",") || t.p(";") || t.p("=>") || t.p("(") || t.p("{")) {
			break
		}
		// req.url.startsWith("x")
		if t.id("startsWith") && f.at(j-1).p(".") && f.at(j-2).id("url") && f.at(j-4).id(req) &&
			f.at(j+1).p("(") && f.at(j+2).k == kStr && f.at(j+3).p(")") {
			skip = append(skip, f.at(j+2).v)
		}
	}
	return skip, q >= 0 && len(skip) > 0
}

// forwardedClient returns the key of the client named at i where it is
// bound to what a verb-forwarding factory returns, D = make(...), and ""
// otherwise. A name bound more than once has no key (receiver).
func (r *resolver) forwardedClient(f *file, i int) string {
	if f.at(i-1).p(".") || f.at(i-1).p("?.") || !f.at(i+1).p("=") || f.at(i+2).k != kID || !f.at(i+3).p("(") {
		return ""
	}
	u := f.unitAt(i)
	end := exprEnd2(f, i+2, len(f.ts))
	if int(f.pair[i+3]) != end-1 {
		return "" // the call is not the whole value: make(...).x, make(...) || y
	}
	if !r.forwarder(u, f.ts[i+2].v) {
		return ""
	}
	return r.clientKey(f, u, i)
}

// forwarder reports whether name, used in u, is a function the scripts
// bind once that returns an object whose HTTP verb methods each forward
// their own verb to one request function: {get: c("GET"), post:
// c("POST")}, where c = m => o => send({...o, method: m}). Such an object
// is an HTTP client, whatever it is called. Each binding is read once.
func (r *resolver) forwarder(u *unit, name string) bool {
	o := u.owner(name)
	if o == nil {
		return false
	}
	key := boundName{o, name}
	if v, ok := r.forwarders[key]; ok {
		return v
	}
	if r.forwarders == nil {
		r.forwarders = map[boundName]bool{}
	}
	r.forwarders[key] = false // until it is found to be one
	sp, ok := o.names[name]
	if !ok {
		return false
	}
	f := o.f
	body := arrowBody(f, sp.lo, sp.hi)
	if body < 0 {
		return false
	}
	shut := f.closing(body)
	for k := body + 1; k < shut; k++ {
		if r.over() {
			return false
		}
		if f.ts[k].id("return") && int(f.encl[k]) == body && f.at(k+1).p("{") && r.forwardingObject(f, k+1) {
			r.forwarders[key] = true
			return true
		}
	}
	return false
}

// arrowBody returns where the block of the arrow function written at
// lo..hi starts - (a, b) => { or a => { - or -1.
func arrowBody(f *file, lo, hi int) int {
	k := lo
	if f.at(k).id("async") {
		k++
	}
	switch {
	case f.at(k).p("("):
		k = int(f.pair[k]) + 1
	case f.at(k).k == kID:
		k++
	default:
		return -1
	}
	if k <= lo || !f.at(k).p("=>") || !f.at(k+1).p("{") || f.closing(k+1) != hi-1 {
		return -1
	}
	return k + 1
}

// forwardingObject reports whether the object literal at open has two
// HTTP verb methods or more, each the same function called with its own
// verb - get: c("GET") - and that function forwards the verb it is given
// as the method of the one request it makes.
func (r *resolver) forwardingObject(f *file, open int) bool {
	shut := f.closing(open)
	callee, verbs := "", 0
	for k := open + 1; k < shut; k = exprEnd2(f, k, shut) + 1 {
		key, v := f.at(k), f.at(k+2)
		if key.k != kID || methods[key.v] == "" || key.v != strings.ToLower(key.v) || !f.at(k+1).p(":") {
			continue
		}
		if v.k != kID || !f.at(k+3).p("(") || f.at(k+4).k != kStr || !f.at(k+5).p(")") ||
			methods[f.at(k+4).v] != methods[key.v] || exprEnd2(f, k+2, shut) != k+6 {
			return false // a verb that is something else: not this kind of object
		}
		if callee != "" && v.v != callee {
			return false
		}
		callee = v.v
		verbs++
	}
	return verbs >= 2 && forwardsVerb(f, f.unitAt(open), callee)
}

// forwardsVerb reports whether name, used in u, is bound once to
// m => o => send({...o, method: m}): a function given a verb that
// returns one making a request with that verb as its method.
func forwardsVerb(f *file, u *unit, name string) bool {
	o := u.owner(name)
	if o == nil || o.f != f {
		return false
	}
	sp, ok := o.names[name]
	if !ok {
		return false
	}
	verb, k := arrowParam(f, sp.lo)
	if verb == "" {
		return false
	}
	if _, k = arrowParam(f, k); k < 0 {
		return false
	}
	if f.at(k).k != kID || !f.at(k+1).p("(") || !f.at(k+2).p("{") || int(f.pair[k+1]) != sp.hi-1 {
		return false // not one call made at once, with one options object
	}
	shut := f.closing(k + 2)
	for j := k + 3; j < shut; j = exprEnd2(f, j, shut) + 1 {
		if f.at(j).id("method") && f.at(j+1).p(":") && f.at(j+2).id(verb) && j+3 == exprEnd2(f, j, shut) {
			return true
		}
	}
	return false
}

// arrowParam reads one parameter and the arrow after it at k - m => or
// (m) =>, async allowed before - and returns the parameter's name and
// where the arrow's body starts; "" and -1 for any other form.
func arrowParam(f *file, k int) (string, int) {
	if f.at(k).id("async") {
		k++
	}
	if f.at(k).p("(") && f.at(k+1).k == kID && f.at(k+2).p(")") && f.at(k+3).p("=>") {
		return f.at(k + 1).v, k + 4
	}
	if f.at(k).k == kID && f.at(k+1).p("=>") {
		return f.at(k).v, k + 2
	}
	return "", -1
}
