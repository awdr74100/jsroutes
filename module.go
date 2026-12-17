package jsroutes

import "sort"

// Bundled modules. Each format follows a bundler's own convention, which
// is the same for every application built with that bundler.

// webpackKey returns the module key for a webpack module id, which is the
// same in every chunk of one build.
func webpackKey(id string) string { return "\x00webpack:" + id }

// modulesOf finds the modules of a webpack bundle. They are functions in
// an object keyed by module id (123:(e,t,n)=>{...},
// HPzk:function(e,t,n){...}, "./src/x.js":(e,t,n)=>{...}) or, in webpack
// 3 and earlier, elements of an array indexed by id, whether wrapped by the
// runtime or by a chunk's push. A function in such a position that is not
// a module is still a scope, and a narrower scope is never a wrong one.
func modulesOf(f *file) []*unit {
	var out []*unit
	ts := f.ts
	for i := 1; i+3 < len(ts); i++ {
		if f.gone(i) {
			return out
		}
		t := ts[i]
		switch {
		case (t.k == kNum || t.k == kStr || t.k == kID) && ts[i+1].p(":") && (ts[i-1].p("{") || ts[i-1].p(",")):
			// an identifier key is as often an ordinary method as a
			// module: it is a module only if it uses what webpack passes
			if u, end, ok := moduleAt(f, i+2, t.v); ok && (t.k != kID || usesWebpack(f, u)) {
				out = append(out, u)
				i = end
			}
		case (t.k == kNum || t.k == kStr || t.k == kID) && ts[i+1].p("(") && (ts[i-1].p("{") || ts[i-1].p(",")):
			// webpack 5 writes a module as a method: 607(e,t,r){...}
			if u, end, ok := moduleAt(f, i+1, t.v); ok && (t.k != kID || usesWebpack(f, u)) {
				out = append(out, u)
				i = end
			}
		case t.p("[") && f.at(i+1).id("function"):
			mods, end := arrayModules(f, i)
			out = append(out, mods...)
			if len(mods) > 0 {
				i = end
			}
		}
	}
	return out
}

// arrayModules reads an array of modules at open, where each element's
// index is its id, and returns the modules and the array's end.
func arrayModules(f *file, open int) ([]*unit, int) {
	var out []*unit
	end := f.closing(open)
	id, j := 0, open+1
	for j < end {
		if f.at(j).p(",") {
			id++ // an empty slot
			j++
			continue
		}
		u, stop, ok := moduleAt(f, j, itoa(id))
		if !ok {
			break
		}
		out = append(out, u)
		j = stop + 1
		if f.at(j).p(",") {
			id++
			j++
		}
	}
	return out, end
}

// usesWebpack reports whether a module body uses what webpack passes to a
// module: module.exports, the export definitions, or require(id).
func usesWebpack(f *file, u *unit) bool {
	p := u.params
	for i := u.lo; i < u.hi; i++ {
		t := f.ts[i]
		if t.k != kID || f.at(i-1).p(".") {
			continue
		}
		switch {
		case len(p) >= 1 && t.v == p[0] && f.at(i+1).p(".") && f.at(i+2).id("exports"):
			return true
		case len(p) >= 3 && t.v == p[2] && (f.at(i+1).p("(") || f.at(i+1).p(".") && (f.at(i+2).id("d") || f.at(i+2).id("r") || f.at(i+2).id("n"))):
			return true
		}
	}
	return false
}

// moduleAt reads a module function at j, function(e,t,n){...} or
// (e,t,n)=>{...} with one to three parameters, and returns where it ends.
func moduleAt(f *file, j int, id string) (*unit, int, bool) {
	ts := f.ts
	if f.at(j).id("function") {
		j++
	}
	if !f.at(j).p("(") {
		return nil, j, false
	}
	end := f.closing(j)
	if end-j > 6 {
		return nil, j, false
	}
	var params []string
	for k := j + 1; k < end; k++ {
		if ts[k].k == kID {
			params = append(params, ts[k].v)
		}
	}
	body := end + 1
	if f.at(body).p("=>") {
		body++
	}
	if len(params) < 1 || len(params) > 3 || !f.at(body).p("{") {
		return nil, j, false
	}
	end = f.closing(body)
	return &unit{f: f, key: webpackKey(id), lo: body + 1, hi: end, params: params}, end, true
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

// links reads a unit's imports and exports: ES import and export
// statements, and in a webpack module, require(id) calls and the
// d(exports, {name: () => local}) call on its require function.
func (u *unit) links(resolve func(from, spec string) string) {
	f, ts := u.f, u.f.ts
	u.imports, u.exports = map[string]imported{}, map[string]exported{}
	req := ""
	if len(u.params) == 3 {
		req = u.params[2]
	} else if f.require != "" && u.owner(f.require) == f.requireUnit {
		req = f.require
	}
	u.each(func(i int) int {
		t := ts[i]
		switch {
		case t.id("import") && !f.at(i+1).p("(") && !f.at(i+1).p(".") && !f.at(i-1).p("."):
			return u.importAt(i, resolve)
		case t.id("export") && !f.at(i-1).p("."):
			return u.exportAt(i, resolve)
		case req != "" && t.id(req) && f.at(i+1).p(".") && f.at(i+2).id("d") && f.at(i+3).p("("):
			u.webpackExports(i + 3)
		case req != "" && t.k == kID && f.at(i+1).p("=") && f.at(i+2).id(req) && f.at(i+3).p(".") && f.at(i+4).id("n") &&
			f.at(i+5).p("(") && f.at(i+6).k == kID && f.at(i+7).p(")"):
			// var d = require.n(m): d.a is the default of m, a CommonJS module
			if imp, ok := u.imports[f.at(i+6).v]; ok && imp.ns {
				u.imports[t.v] = imported{mod: imp.mod, ns: true, interop: true, assigned: true}
			}
		case req != "" && t.k == kID && f.at(i+1).p("=") && f.at(i+2).id(req) && f.at(i+3).p("(") &&
			(f.at(i+4).k == kNum || f.at(i+4).k == kStr) && f.at(i+5).p(")") && exprEnd2(f, i+2, len(ts)) == i+6:
			// var r = require(123): counted as a binding where it is assigned
			u.imports[t.v] = imported{mod: webpackKey(f.at(i + 4).v), ns: true, assigned: true}
		}
		return i
	})
}

// runtimeRequire returns the require function a bundle's runtime declares,
// and the scope that binds it. It is the function declared under that name
// that calls each module with the module, its exports and itself:
// e[n](i, i.exports, r) or e[n].call(i.exports, i, i.exports, r).
func runtimeRequire(f *file) (string, *unit) {
	ts := f.ts
	for i := 4; i+2 < len(ts); i++ {
		if !ts[i].id("exports") || !ts[i-1].p(".") || ts[i-2].k != kID || !ts[i+1].p(",") || ts[i+2].k != kID || !f.at(i+3).p(")") {
			continue
		}
		name := ts[i+2].v
		open := int(f.encl[i])
		if open < 0 || !ts[open].p("(") || !f.at(open-1).p("]") && !f.at(open-1).id("call") {
			continue
		}
		// the enclosing function must be function name(...) { ... }
		body := f.unitAt(i)
		params := int(f.pair[max(body.lo-2, 0)])
		if body.lo < 3 || !f.at(body.lo-1).p("{") || !f.at(body.lo-2).p(")") || params < 2 ||
			!f.at(params-1).id(name) || !f.at(params-2).id("function") {
			continue
		}
		if u := f.unitAt(params - 2).owner(name); u != nil && u.tally.given[name]+u.tally.plain[name] == 1 {
			return name, u
		}
	}
	return "", nil
}

func (u *unit) importAt(i int, resolve func(from, spec string) string) int {
	f := u.f
	j := i + 1
	for j < u.hi && !f.at(j).id("from") && !f.at(j).p(";") && f.at(j).k != kStr {
		j++
	}
	if !f.at(j).id("from") || f.at(j+1).k != kStr {
		return j
	}
	mod := resolve(u.key, f.at(j+1).v)
	for k := i + 1; k < j; k++ {
		t := f.ts[k]
		switch {
		case k == i+1 && t.k == kID && !t.id("as"):
			u.addImport(t.v, imported{mod: mod, name: "default"})
		case t.p("*") && f.at(k+1).id("as") && f.at(k+2).k == kID:
			u.addImport(f.at(k+2).v, imported{mod: mod, ns: true})
			k += 2
		case t.p("{"):
			end := min(f.closing(k), j)
			for _, p := range pairs(f, k+1, end) {
				u.addImport(p[1], imported{mod: mod, name: p[0]})
			}
			k = end
		}
	}
	return j + 1
}

// addImport records a name an import binds. It counts as a binding, so a
// name bound again elsewhere in the unit is not an import.
func (u *unit) addImport(name string, imp imported) {
	u.bound[name]++
	if u.bound[name] == 1 {
		u.imports[name] = imp
	} else {
		delete(u.imports, name)
	}
}

func (u *unit) exportAt(i int, resolve func(from, spec string) string) int {
	f := u.f
	next := f.at(i + 1)
	switch {
	case next.p("{"):
		end := f.closing(i + 1)
		from := ""
		if f.at(end+1).id("from") && f.at(end+2).k == kStr {
			from = resolve(u.key, f.at(end+2).v)
		}
		for _, p := range pairs(f, i+2, end) {
			if from != "" {
				u.exports[p[1]] = exported{mod: from, name: p[0]}
			} else {
				u.exports[p[1]] = exported{local: p[0]}
			}
		}
		return end
	case next.k == kID && (declarators[next.v] || next.v == "function" || next.v == "class") && f.at(i+2).k == kID:
		u.exports[f.at(i+2).v] = exported{local: f.at(i + 2).v}
	case next.id("default") && (f.at(i+2).id("class") || f.at(i+2).id("function")) && f.at(i+3).k == kID:
		u.exports["default"] = exported{local: f.at(i + 3).v} // export default class Name
	case next.id("default") && f.at(i+2).k == kID && (f.at(i+3).p(";") || i+3 >= u.hi):
		u.exports["default"] = exported{local: f.at(i + 2).v}
	case next.id("default") && f.at(i+2).p("{"):
		u.exports["default"] = exported{local: defaultObject} // its methods are keyed by it
	}
	return i
}

// pairs reads "a as b, c" in an import or export list as [a b], [c c].
func pairs(f *file, lo, hi int) [][2]string {
	var out [][2]string
	for j := lo; j < hi; j++ {
		t := f.ts[j]
		if t.k != kID && t.k != kStr {
			continue
		}
		if f.at(j+1).id("as") && j+2 < hi && (f.at(j+2).k == kID || f.at(j+2).k == kStr) {
			out = append(out, [2]string{t.v, f.at(j + 2).v})
			j += 2
			continue
		}
		out = append(out, [2]string{t.v, t.v})
	}
	return out
}

// webpackExports reads a webpack module's exports: webpack 5 writes
// d(exports, {A: () => local, B: function(){return local}}), and webpack 4
// writes d(exports, "a", function(){return local}), optionally with the
// function in parentheses.
func (u *unit) webpackExports(open int) {
	f := u.f
	end := f.closing(open)
	j := open + 1
	for j < end && !f.at(j).p(",") {
		j++
	}
	j++
	if f.at(j).k == kStr && f.at(j+1).p(",") {
		if local, ok := getter(f, j+2); ok {
			u.exports[f.at(j).v] = exported{local: local}
		}
		return
	}
	if f.at(j).p("[") {
		u.webpackExportList(j)
		return
	}
	if !f.at(j).p("{") {
		return
	}
	obj := f.closing(j)
	for k := j + 1; k < obj; {
		key := f.at(k)
		if (key.k == kID || key.k == kStr) && f.at(k+1).p(":") {
			if local, ok := getter(f, k+2); ok {
				u.exports[key.v] = exported{local: local}
			}
		}
		k = exprEnd2(f, k, obj) + 1
	}
}

// webpackExportList reads the exports webpack 5 lists in an array: a name
// and a getter, or a name, 0 and the value itself, as in
// r.d(t, ["A", () => x, "B", 0, "/api"]).
func (u *unit) webpackExportList(open int) {
	f := u.f
	end := f.closing(open)
	var elems [][2]int // each element's first token and end
	for k := open + 1; k < end && len(elems) < 3*maxExports; {
		e := exprEnd2(f, k, end)
		elems = append(elems, [2]int{k, e})
		k = e + 1
	}
	for i := 0; i+1 < len(elems); {
		name := f.at(elems[i][0])
		if name.k != kStr {
			return // not an export list: stop reading
		}
		second := elems[i+1]
		if f.at(second[0]).is(kNum, "0") && second[1] == second[0]+1 && i+2 < len(elems) {
			v := elems[i+2]
			switch t := f.at(v[0]); {
			case v[1] != v[0]+1:
			case t.k == kStr:
				u.exports[name.v] = exported{value: t.v, isValue: true}
			case t.k == kID:
				u.exports[name.v] = exported{local: t.v}
			}
			i += 3
			continue
		}
		if local, ok := getter(f, second[0]); ok {
			u.exports[name.v] = exported{local: local}
		}
		i += 2
	}
}

// maxExports limits the exports read from one module.
const maxExports = 10000

// getter returns the name a function at m returns: () => local or
// function(){ return local }, optionally in parentheses.
func getter(f *file, m int) (string, bool) {
	if f.at(m).p("(") && (f.at(m+1).id("function") || f.at(m+1).p("(")) {
		m++
	}
	switch {
	case f.at(m).p("(") && f.at(m+1).p(")") && f.at(m+2).p("=>") && f.at(m+3).k == kID:
		return f.at(m + 3).v, true
	case f.at(m).id("function") && f.at(m+1).p("(") && f.at(m+2).p(")") && f.at(m+3).p("{") &&
		f.at(m+4).id("return") && f.at(m+5).k == kID:
		return f.at(m + 5).v, true
	}
	return "", false
}

// class describes a class: its body, the fields its instances get through
// this.X, the name it is bound to, and the class it extends.
type class struct {
	lo, hi  int
	fields  map[string]span
	written map[string]bool // every name this.X, or an alias of this, writes: a field written twice is in written, not fields
	opaque  bool            // Object.assign(this, x) of anything but a parameter: any field may be anything
	hooked  map[string]bool // fields given an interceptor: what their requests are sent to is not read
	assigns []int           // Object.assign(this, p) of a parameter p: where p is, so that an instance's argument can override fields
	name    string
	super   string
}

// classesOf finds a file's classes and the fields each binds once: a
// field declared in its body, or this.X = in any of its methods.
func classesOf(f *file) []class {
	var out []class
	for i := range f.ts {
		if f.gone(i) {
			return nil
		}
		if !f.ts[i].p("{") || !classBody(f, i) {
			continue
		}
		name, super := classNames(f, i)
		out = append(out, class{lo: i + 1, hi: f.closing(i), name: name, super: super})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].lo < out[b].lo })
	fieldsOf(f, out)
	return out
}

// fieldsOf computes each class's fields in one pass. A token belongs to
// its innermost class, so a nested class has its own fields and the cost
// stays linear in tokens.
func fieldsOf(f *file, classes []class) {
	counts := make([]map[string]int, len(classes))
	hooked := make([]map[string]bool, len(classes))
	given := make([]map[string]span, len(classes))
	opaque := make([]bool, len(classes))
	assigns := make([][]int, len(classes))
	var stack []int
	next := 0
	for i := range f.ts {
		if f.gone(i) {
			break
		}
		for len(stack) > 0 && classes[stack[len(stack)-1]].hi <= i {
			stack = stack[:len(stack)-1]
		}
		for next < len(classes) && classes[next].lo <= i {
			stack = append(stack, next)
			counts[next], given[next], hooked[next] = map[string]int{}, map[string]span{}, map[string]bool{}
			next++
		}
		if len(stack) == 0 {
			continue
		}
		c := stack[len(stack)-1]
		fieldAt(f, i, classes[c].lo, classes[c].hi, counts[c], given[c], hooked[c])
		if f.at(i).id("Object") && f.at(i+1).p(".") && f.at(i+2).id("assign") && f.at(i+3).p("(") && f.at(i+4).id("this") && f.at(i+5).p(",") {
			// Object.assign(this, x): a name, which a constructor's
			// parameter may be, overrides what an instance's argument says;
			// anything else, any member
			if f.at(i+6).k == kID && f.at(i+7).p(")") {
				assigns[c] = append(assigns[c], i+6)
			} else {
				opaque[c] = true
			}
		}
	}
	for k := range classes {
		classes[k].fields, classes[k].written, classes[k].opaque, classes[k].assigns = map[string]span{}, map[string]bool{}, opaque[k], assigns[k]
		classes[k].hooked = hooked[k]
		for name, n := range counts[k] {
			classes[k].written[name] = true
			if s, ok := given[k][name]; n == 1 && ok && !opaque[k] {
				classes[k].fields[name] = s
			}
		}
	}
}

// fieldAt counts the effect of the token at i on a field of the class
// whose body is lo..hi: a field declaration, or a write to this.name.
func fieldAt(f *file, i, lo, hi int, count map[string]int, given map[string]span, hooked map[string]bool) {
	t := f.ts[i]
	if t.k == kID && int(f.encl[i]) == lo-1 {
		prev := f.at(i - 1)
		atStart := i == lo || prev.p(";") || prev.p("}")
		next := f.at(i + 1)
		switch {
		case atStart && next.k == kP && assigns[next.v]:
			count[t.v]++
			if next.v == "=" {
				given[t.v] = span{i + 2, exprEnd2(f, i+2, hi)}
			}
		}
		// a field declared without a value (name;) is undefined until the
		// constructor or a method sets it, as compilers declare every typed
		// field: no write of its own
	}
	if t.id("this") && f.at(i+1).p(".") && f.at(i+2).k == kID {
		next := f.at(i + 3)
		if deepWrite(f, i+3) {
			// this.http.defaults.baseURL = x, this.http.interceptors...: the
			// field's object is changed, which is a write of its own
			count[f.at(i+2).v] += 2
			if f.at(i + 4).id("interceptors") {
				hooked[f.at(i+2).v] = true
			}
		}
		if next.k == kP && (assigns[next.v] || next.v == "++" || next.v == "--") {
			name := f.at(i + 2).v
			count[name]++
			if next.v == "=" {
				given[name] = span{i + 4, exprEnd2(f, i+4, hi)}
			}
		}
	}
}

// deepWrite reports whether a member reached at j - this.X at j-2 - is
// reached further and changed there: X.Y = v, X.Y.Z = v, X[k] = v, or
// given an interceptor of any kind. Read further or called - new
// URL(X.defaults.baseURL), X.get(...) - it changes nothing.
func deepWrite(f *file, j int) bool {
	if (f.at(j).p(".") || f.at(j).p("?.")) && f.at(j+1).id("interceptors") {
		return true // an interceptor can change anything a request sends
	}
	k := j
	for {
		switch t := f.at(k); {
		case (t.p(".") || t.p("?.")) && f.at(k+1).k == kID:
			k += 2
			continue
		case t.p("[") && f.closing(k) > k:
			k = f.closing(k) + 1
			continue
		}
		break
	}
	next := f.at(k)
	return k > j && next.k == kP && (assigns[next.v] || next.v == "++" || next.v == "--")
}

// aliasWrites takes back the fields a class writes through an alias of
// this as well (var _this = this; ... _this.base = cfg.url), and every
// field of a class that assigns into an alias with Object.assign: a field
// written again elsewhere is not what its constructor gave it. It runs
// once a file's scopes are settled, which aliases need.
func aliasWrites(f *file) {
	// only a name some binding gives this can be an alias of it: the rest
	// are not looked up, which would walk every scope around each
	aliases := map[string]bool{}
	for i, t := range f.ts {
		if t.id("this") && f.at(i-1).p("=") && f.at(i-2).k == kID {
			aliases[f.at(i-2).v] = true
		}
	}
	if len(aliases) == 0 {
		return
	}
	for i := range f.ts {
		if t := f.ts[i]; t.k != kID || !aliases[t.v] || f.at(i-1).p(".") || !thisAlias(f, i) {
			continue
		}
		c := f.top.classAt(i)
		if c == nil {
			continue
		}
		if f.at(i-1).p("(") && f.at(i-2).id("assign") && f.at(i-3).p(".") && f.at(i-4).id("Object") && f.at(i+1).p(",") {
			c.opaque, c.fields = true, map[string]span{}
			continue
		}
		if f.at(i+1).p(".") && f.at(i+2).k == kID {
			if next := f.at(i + 3); next.k == kP && (assigns[next.v] || next.v == "++" || next.v == "--") {
				c.written[f.at(i+2).v] = true
				delete(c.fields, f.at(i+2).v)
			}
		}
	}
}

// thisAlias reports whether the name at i stands for this: bound once, to
// this itself, as compilers write var _this = this for the callbacks of a
// method. A write through it is a write to the instance.
func thisAlias(f *file, i int) bool {
	t := f.at(i)
	if t.k != kID || t.id("this") {
		return false
	}
	o := f.unitAt(i).owner(t.v)
	if o == nil || o.bound[t.v] != 1 {
		return false
	}
	sp, ok := o.names[t.v]
	return ok && sp.hi == sp.lo+1 && f.at(sp.lo).id("this")
}

// classNames reads the head of a class whose body opens at open:
// class X extends Y {, X = class extends Y {, or X = new class extends Y {.
func classNames(f *file, open int) (name, super string) {
	k := open - 1
	for k >= 0 && k >= open-12 && !f.at(k).id("class") {
		k--
	}
	if !f.at(k).id("class") {
		return "", ""
	}
	if n := f.at(k + 1); n.k == kID && !n.id("extends") {
		name = n.v
	}
	for j := k + 1; j < open; j++ {
		if f.at(j).id("extends") && f.at(j+1).k == kID {
			super = f.at(j + 1).v
		}
	}
	switch {
	case name != "":
	case f.at(k-1).p("=") && f.at(k-2).k == kID:
		name = f.at(k - 2).v
	case f.at(k-1).id("new") && f.at(k-2).p("=") && f.at(k-3).k == kID:
		name = f.at(k - 3).v
	}
	return name, super
}

// classOf returns the class whose body starts at lo.
func (f *file) classOf(lo int) *class {
	i := sort.Search(len(f.cls), func(i int) bool { return f.cls[i].lo >= lo })
	if i < len(f.cls) && f.cls[i].lo == lo {
		return &f.cls[i]
	}
	return nil
}

// className returns the class bound to name, or nil if none is or several
// are, since those cannot be told apart.
func (f *file) className(name string) *class {
	if f.byName == nil {
		// indexed once: a file of many classes looks each up at once
		f.byName = map[string]int{}
		for i := range f.cls {
			if _, seen := f.byName[f.cls[i].name]; seen {
				f.byName[f.cls[i].name] = -1 // two of one name: neither is the class
			} else {
				f.byName[f.cls[i].name] = i
			}
		}
	}
	if i, ok := f.byName[name]; ok && i >= 0 {
		return &f.cls[i]
	}
	return nil
}
