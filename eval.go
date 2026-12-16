package jsroutes

import (
	"context"
	"slices"
	"sort"
	"strings"
)

// Evaluation limits. A script controls how far one name leads to another,
// how many values an expression has and how long a concatenation is, so
// each is capped to keep the running time bounded.
const (
	maxDepth   = 24 // steps through names, fields, imports and scopes; cycles are caught separately
	maxAlts    = 4  // values one expression may have
	maxChain   = 64 // operands of one concatenation
	maxCondLen = 24 // tokens of a condition whose two branches are both taken
	// maxParenExpr is the longest parenthesized expression read as an
	// operand: a conditional is short, and a longer one is read through its
	// own parts.
	maxParenExpr = 128
	exprTokens   = 4096
)

// unknown marks an operand with an unknown value; unknownParam marks a
// function parameter that no call made known. At the end of a segment,
// unknown is what follows a name (a query or an extension), whereas a
// parameter is the rest of a path, as in "/api" + path.
const (
	unknown      = "\x00"
	unknownParam = "\x01"
	absent       = "\x02" // a parameter no argument was passed for: undefined
	pageHost     = "\x03" // location.host or location.origin: the page's own origin
)

// pageHosted reports whether names refer to the page's own host or
// origin: location.host, window.location.origin.
func pageHosted(names []string) bool {
	if len(names) == 3 && (names[0] == "window" || names[0] == "document" || names[0] == "self") {
		names = names[1:]
	}
	return len(names) == 2 && names[0] == "location" && (names[1] == "host" || names[1] == "origin")
}

// pageBase reports whether lo..hi is the page's own address, as the base
// a URL is made against: location.origin, location.href, document.baseURI.
func pageBase(f *file, lo, hi int) bool {
	names, end := memberPath(f, lo)
	if end != hi || len(names) == 0 {
		return false
	}
	if names[0] == "window" || names[0] == "self" || names[0] == "globalThis" {
		names = names[1:]
	}
	switch strings.Join(names, ".") {
	case "location.origin", "location.href", "document.baseURI", "document.location.origin", "document.location.href":
		return true
	}
	return false
}

var unknownCalls = map[string]bool{"encodeURIComponent": true, "encodeURI": true, "String": true, "Number": true, "parseInt": true}

// node is an operand of a concatenation.
type node struct {
	k     byte // 'l' literal, 't' template, 'r' name or member path, 's' this.X, 'g' group, 'x' parenthesized expression, 'c' call, 'u' unknown
	s     string
	names []string
	parts []part
	group []node
	f     *file // for 'x' and 'c': the file and position
	lo    int
	hi    int
}

// resolver indexes every unit of the scripts by key and caches the value
// of each name, so a name used a thousand times is evaluated once.
type resolver struct {
	fed            map[*file]map[int]bool // call arguments that filled a function's routes, by file and start
	sends          map[classKey]bool      // whether a class's code sends a request, read once
	ctx            context.Context
	units          map[string]*unit
	dup            map[string]bool // keys defined by more than one unit: ambiguous
	memo           map[memoKey][]string
	busy           map[memoKey]bool
	steps          int
	done           bool                  // ctx was found done
	fills          int                   // functions filled in for the call being followed
	filled         map[fillKey]int       // how many calls deep each function was read with its arguments
	fillsLeft      int                   // calls still to follow, in total
	stack          []memoKey             // names being evaluated, innermost last
	cyclic         map[memoKey]bool      // names found in a cycle: unknown
	env            *scope                // values a call gave the parameters of the function being read
	clients        map[string][]string   // base URLs of the clients the scripts create
	poisoned       map[string]bool       // clients whose base is set to something unknown
	rewrite        *rewrite              // the single URL rewriting the scripts set up
	written        map[string][]baseForm // how each client's base is written
	ownBases       map[objectPos]ownBase // the base each request object names
	thisSet        map[string]bool       // this.name keys a class or constructor sets itself
	rewriteUnknown bool                  // a request's URL is rewritten in a way not read
	used           map[string]bool       // clients a route was built through
	fns            map[fnKey]*fn         // functions with parameters that the scripts define
	// the scripts rewrite URLs, whether or not the rewriting could be read,
	// so a path sent as written may not be the one requested
	rewriting bool
}

type memoKey struct {
	u    *unit
	name string
	at   int    // a class's start, for this.X
	f    *file  // a class's file, for this.X
	env  *scope // the call being read, for a name of a function read per call
}

// operand reads the operand at i and returns where it ends. A string's
// replace() keeps the string, so a placeholder replaced by a value stays
// the route's placeholder. A call is an operand with an unknown value.
// Brackets come from the file's table, never from scanning, so deeply
// nested brackets still take time linear in the script's length.
func operand(f *file, i, hi, depth int) (node, int, bool) {
	if i >= hi || depth > maxNest {
		return node{}, i, false
	}
	t := f.ts[i]
	var n node
	var j int
	switch {
	case t.p("("):
		var ok bool
		if n, j, ok = parenthesised(f, i, depth); !ok {
			return node{}, i, false
		}
	case t.k == kStr:
		n, j = node{k: 'l', s: t.v}, i+1
	case t.p("{") && f.at(f.closing(i)+1).p(".") && f.at(f.closing(i)+2).k == kID:
		// {NODE_ENV: "production", API: "/api"}.API, as builds inline the
		// variables they were given
		v, known := inlineMember(f.ts, i, f.closing(i), f.at(f.closing(i)+2).v)
		if !known || v == nil {
			return node{k: 'u'}, f.closing(i) + 3, true
		}
		n, j = node{k: 'l', s: *v}, f.closing(i)+3
	case t.k == kTpl:
		n, j = node{k: 't', parts: t.parts()}, i+1
	case t.id("new") && f.at(i+1).id("URL") && f.at(i+2).p("(") && i+2 < hi:
		// new URL(path) or new URL(path, location.origin): the path
		shut := f.closing(i + 2)
		arg := exprEnd2(f, i+3, shut)
		if followed(f, shut+1) || arg == i+3 || arg < shut && !pageBase(f, arg+1, shut) {
			return node{k: 'u'}, skipCalls(f, i+2, hi), true
		}
		n, j = node{k: 'x', f: f, lo: i + 3, hi: arg}, shut+1
	case t.k == kID && unknownCalls[t.v] && i+1 < hi && f.ts[i+1].p("("):
		return node{k: 'u'}, skipCalls(f, i+1, hi), true
	case t.k == kID && (t.v == "this" || !notNames[t.v]):
		var ok bool
		if n, j, ok = named(f, i, hi, depth); !ok {
			return node{}, i, false
		}
		if n.k == 'u' {
			return n, j, true
		}
	default:
		return node{}, i, false
	}
	n, j = stringMethods(f, n, j, hi, depth)
	return n, min(j, hi), true
}

// maxGroup is the most tokens parentheses around an operand may hold:
// a concatenation has at most maxChain operands, each short.
const maxGroup = 1024

// parenthesised reads (a + b), and (0, a), which bundlers write for a
// value they call: its value is the last. Parentheses after a name, ) or
// ] belong to a call and are not an operand: x.delete( is a method call,
// delete ( is not.
func parenthesised(f *file, i, depth int) (node, int, bool) {
	ts := f.ts
	if i > 0 {
		member := i > 1 && (ts[i-2].p(".") || ts[i-2].p("?."))
		if prev := ts[i-1]; prev.k == kID && (!beforeRegex[prev.v] || member) || prev.p(")") || prev.p("]") {
			return node{}, i, false
		}
	}
	end := f.closing(i)
	if end-i > maxGroup {
		return node{}, i, false // longer than any piece of a route: read token by token
	}
	start := i + 1
	if start+1 < end && ts[start].k == kNum && ts[start+1].p(",") {
		start += 2
	}
	nodes, at := chainAt(f, start, end, depth+1)
	switch {
	case nodes != nil && at == end:
		return node{k: 'g', group: nodes}, end + 1, true
	case start < end && end-start <= maxParenExpr:
		// (c ? "/a" : "") and the like: a short expression of its own;
		// parentheses around a whole script hold no operand
		return node{k: 'x', f: f, lo: start, hi: end}, end + 1, true
	}
	return node{}, i, false
}

// named reads a name or member path at i: this.X or a name, with its
// replace() and concat(). A call of a plain name is a 'c' node, whose
// value is what the function returns; any other call is unknown.
func named(f *file, i, hi, depth int) (node, int, bool) {
	ts := f.ts
	names := []string{ts[i].v}
	j := i + 1
	for j+1 < hi && (ts[j].p(".") || ts[j].p("?.")) && ts[j+1].k == kID {
		names = append(names, ts[j+1].v)
		j += 2
	}
	last := names[len(names)-1]
	var concat []node
	switch {
	case (last == "replace" || last == "replaceAll") && len(names) > 1 && j < hi && ts[j].p("("):
		j = f.closing(j) + 1
		names = names[:len(names)-1]
	case last == "concat" && len(names) > 1 && j < hi && ts[j].p("("):
		concat = args(f, j, depth)
		j = f.closing(j) + 1
		names = names[:len(names)-1]
	case len(names) <= 2 && names[0] != "this" && j < hi && ts[j].p("(") && !followed(f, f.closing(j)+1):
		// a call used as the value: what the function returns
		return node{k: 'c', names: names, f: f, lo: i}, f.closing(j) + 1, true
	case j < hi && (ts[j].p("(") || ts[j].p("[")):
		return node{k: 'u'}, skipCalls(f, j, hi), true
	}
	if pageHosted(names) {
		return node{k: 'l', s: pageHost}, j, true
	}
	var n node
	if names[0] == "this" {
		if len(names) < 2 {
			return node{}, i, false
		}
		n = node{k: 's', names: names[1:]}
	} else {
		n = node{k: 'r', names: names}
	}
	if concat != nil {
		n = node{k: 'g', group: append([]node{n}, concat...)}
	}
	return n, j, true
}

// stringMethods reads the string methods after an operand that keep it a
// string. replace() keeps it, so a placeholder replaced by a value stays
// the route's placeholder; concat() is a concatenation, as compilers
// write templates for older JavaScript.
func stringMethods(f *file, n node, j, hi, depth int) (node, int) {
	ts := f.ts
	for j+2 < hi && ts[j].p(".") && ts[j+2].p("(") {
		switch {
		case ts[j+1].id("replace") || ts[j+1].id("replaceAll"):
			j = f.closing(j+2) + 1
			continue
		case ts[j+1].id("concat"):
			n = node{k: 'g', group: append([]node{n}, args(f, j+2, depth)...)}
			j = f.closing(j+2) + 1
			continue
		}
		break
	}
	return n, j
}

// args returns the arguments of the call whose parenthesis is at open,
// each as an operand: a concatenation, or an unknown value.
func args(f *file, open, depth int) []node {
	end := f.closing(open)
	var out []node
	for k := open + 1; k < end; {
		stop := exprEnd2(f, k, end)
		nodes, at := chainAt(f, k, stop, depth+1)
		switch {
		case nodes == nil || at != stop:
			out = append(out, node{k: 'u'})
		case len(nodes) == 1:
			out = append(out, nodes[0])
		default:
			out = append(out, node{k: 'g', group: nodes})
		}
		k = stop + 1
	}
	return out
}

func skipCalls(f *file, j, hi int) int {
	ts := f.ts
	for j < hi && (ts[j].p("(") || ts[j].p("[")) {
		j = f.closing(j) + 1
		for j+1 < hi && (ts[j].p(".") || ts[j].p("?.")) && ts[j+1].k == kID {
			j += 2
		}
	}
	return min(j, hi)
}

// chain reads the concatenation at i and returns its operands and end.
func chain(f *file, i, hi int) ([]node, int) { return chainAt(f, i, hi, 0) }

func chainAt(f *file, i, hi, depth int) ([]node, int) {
	first, j, ok := operand(f, i, hi, depth)
	if !ok || first.k == 'u' {
		return nil, i
	}
	nodes := []node{first}
	for j < hi && f.ts[j].p("+") && len(nodes) < maxChain {
		n, k, ok := operand(f, j+1, hi, depth)
		if !ok {
			// an unreadable operand is one unknown value, and the concatenation
			// continues after it: "/a/" + e.trim() + "/b"
			n, k = node{k: 'u'}, operandEnd(f, j+1, hi)
			if k == j+1 {
				nodes = append(nodes, n)
				j++
				break
			}
		}
		nodes = append(nodes, n)
		j = k
	}
	return nodes, j
}

// operandEnd returns where the concatenation operand starting at i ends:
// at the next + or anything that ends an expression, at its own bracket
// level.
func operandEnd(f *file, i, hi int) int {
	k := i
	for k < hi {
		t := f.ts[k]
		switch {
		case t.p("(") || t.p("[") || t.p("{"):
			k = f.closing(k) + 1
			continue
		case t.k == kP && operandStops[t.v]:
			return k
		}
		k++
	}
	return min(k, hi)
}

// operandStops are the punctuators that end a concatenation operand.
var operandStops = map[string]bool{
	"+": true, ",": true, ")": true, "]": true, "}": true, ";": true, "?": true, ":": true,
	"&&": true, "||": true, "??": true, "=": true, "==": true, "===": true, "!=": true, "!==": true,
	"=>": true, "<": true, ">": true, "<=": true, ">=": true,
}

// lookup returns the values of a name or member path in u, or nil if they
// cannot be determined.
func (r *resolver) lookup(u *unit, names []string, depth int) []string {
	if depth > maxDepth || r.over() || u.mutable[names[0]] {
		return nil
	}
	if v, ok := r.given(u, names); ok {
		return v
	}
	head := names[0]
	if s, ok := u.names[head]; ok {
		if len(names) > 1 {
			return nil
		}
		return r.named(u, head, s, depth)
	}
	if o, ok := u.objects[head]; ok {
		if s := member(o, names[1:]); s != "" || len(names) > 1 && hasMember(o, names[1:]) {
			return []string{s}
		}
		return nil
	}
	if src, ok := u.picks[head]; ok && u.bound[head] == 1 {
		// destructured once from a member path: read through it, where the
		// pattern reads it
		return r.lookup(src.at, append(slices.Clone(src.path), names[1:]...), depth+1)
	}
	if imp, ok := u.imports[head]; ok {
		name, rest := imp.name, names[1:]
		if imp.ns {
			if len(names) < 2 {
				return nil
			}
			name, rest = names[1], names[2:]
		}
		return r.exported(imp.mod, name, rest, depth+1)
	}
	if u.parent != nil && u.bound[head] == 0 {
		return r.lookup(u.parent, names, depth+1)
	}
	return nil
}

// given returns the value a call gave the parameter names[0], when the
// function being read for that call binds it. It returns false if no
// call gave it one.
func (r *resolver) given(u *unit, names []string) ([]string, bool) {
	for s := r.env; s != nil; s = s.up {
		if s.u != u {
			continue
		}
		v, ok := s.vals[names[0]]
		if !ok {
			return nil, false
		}
		if len(names) == 2 {
			if m, ok := s.vals[names[0]+"."+names[1]]; ok {
				return m, true
			}
		}
		if len(names) > 1 {
			return nil, true
		}
		return v, true
	}
	return nil, false
}

// named returns the values of a name bound once to the expression at s.
// In a script or module the result is cached; in a function, names take
// their values from each call.
func (r *resolver) named(u *unit, head string, s span, depth int) []string {
	key := memoKey{u: u, name: head}
	if u.perCall() {
		// a function's name takes its value from the call being read, whose
		// parameters do not change while it is read: it is worked out once
		// per call. Read again at each use, a name used n times in the next
		// name's value, and so on down, cost n to the power of the depth.
		key.env = r.env
	}
	return r.once(key, func() []string { return r.expression(u, u.f, s.lo, s.hi, -1, depth+1) })
}

// once evaluates a name's value once and caches it. A name reached again
// while its own value is being evaluated is in a cycle (b = "/api" + b,
// or two names defined by each other). Every name in the cycle is
// unknown, whichever is asked first, so the result does not depend on
// the order names are read in.
func (r *resolver) once(key memoKey, value func() []string) []string {
	if v, done := r.memo[key]; done {
		return v
	}
	if r.busy[key] {
		for _, k := range slices.Backward(r.stack) {
			r.cyclic[k] = true
			if k == key {
				break
			}
		}
		return nil
	}
	r.busy[key] = true
	r.stack = append(r.stack, key)
	v := value()
	r.stack = r.stack[:len(r.stack)-1]
	delete(r.busy, key)
	if r.cyclic[key] {
		v = nil
	}
	r.memo[key] = v
	return v
}

func member(o object, path []string) string {
	var v any = o
	for _, p := range path {
		m, ok := v.(object)
		if !ok {
			return ""
		}
		if v, ok = m[p]; !ok {
			return ""
		}
	}
	s, _ := v.(string)
	return s
}

func hasMember(o object, path []string) bool {
	var v any = o
	for _, p := range path {
		m, ok := v.(object)
		if !ok {
			return false
		}
		if v, ok = m[p]; !ok {
			return false
		}
	}
	_, ok := v.(string)
	return ok
}

// exported returns what a unit exports under name, following re-exports.
func (r *resolver) exported(mod, name string, rest []string, depth int) []string {
	if depth > maxDepth || r.dup[mod] {
		return nil
	}
	m, ok := r.units[mod]
	if !ok {
		return nil
	}
	e, ok := m.exports[name]
	if !ok {
		return nil
	}
	if e.mod != "" {
		return r.exported(e.mod, e.name, rest, depth+1)
	}
	if e.isValue {
		if len(rest) > 0 {
			return nil
		}
		return []string{e.value}
	}
	return r.lookup(m, append([]string{e.local}, rest...), depth+1)
}

// expression returns the values of the expression ts[s:e]: a
// concatenation; A || "x" or A ?? "x", where A is what a build leaves of
// a variable it was not given; or c ? A : B, with both branches taken.
func (r *resolver) expression(u *unit, f *file, s, e, at, depth int) []string {
	ts := f.ts
	if s >= e || depth > maxDepth || r.over() {
		return nil
	}
	if q := topLevel(ts, s, e, "?"); q >= 0 {
		c := topLevel(ts, q+1, e, ":")
		if c < 0 || q-s > maxCondLen {
			return nil
		}
		// a condition known to be true or false takes one branch; an unknown
		// one takes both, since the code may take either
		switch truth(r.expression(u, f, s, q, at, depth+1)) {
		case 1:
			return r.expression(u, f, q+1, c, at, depth+1)
		case -1:
			return r.expression(u, f, c+1, e, at, depth+1)
		}
		a := r.expression(u, f, q+1, c, at, depth+1)
		b := r.expression(u, f, c+1, e, at, depth+1)
		return capped(append(a, b...))
	}
	for _, op := range []string{"||", "??"} {
		if o := topLevel(ts, s, e, op); o >= 0 {
			// a variable the build left unset, or a parameter no call
			// gave, is undefined, so the right side is the value; a known
			// left side is the value; anything else is unknown
			if unset(ts[s:o]) {
				return r.expression(u, f, o+1, e, at, depth+1)
			}
			left := r.expression(u, f, s, o, at, depth+1)
			switch {
			case all(left, absent):
				return r.expression(u, f, o+1, e, at, depth+1)
			case all(left, unknownParam):
				// a parameter a call may or may not pass: where it does
				// not, the right side (the code's own default) is the
				// value; where it does, the value is unknown and nothing
				// is taken
				return r.expression(u, f, o+1, e, at, depth+1)
			case left != nil && !anyUnknown(left):
				return left
			}
			return nil
		}
	}
	nodes, end := chain(f, s, e)
	if nodes == nil || end != e {
		return nil
	}
	vals, _ := r.evaluate(u, nodes, at, depth+1, true)
	return vals
}

func capped(v []string) []string {
	if len(v) > maxAlts {
		return v[:maxAlts]
	}
	return v
}

// topLevel returns the first op at the bracket depth of ts[s], or -1.
func topLevel(ts []tok, s, e int, op string) int {
	depth := 0
	for j := s; j < e; j++ {
		t := ts[j]
		if t.k != kP {
			continue
		}
		switch t.v {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		default:
			if depth == 0 && t.v == op {
				return j
			}
		}
	}
	return -1
}

// unset reports whether ts is what a build leaves of a variable it was
// not given: void 0, undefined, or the variable itself, process.env.X or
// import.meta.env.X.
func unset(ts []tok) bool {
	switch {
	case len(ts) == 2 && ts[0].id("void") && ts[1].is(kNum, "0"), len(ts) == 1 && ts[0].id("undefined"):
		return true
	case len(ts) == 5 && ts[0].id("process") && ts[1].p(".") && ts[2].id("env") && ts[3].p(".") && ts[4].k == kID:
		return true
	case len(ts) == 7 && ts[0].id("import") && ts[1].p(".") && ts[2].id("meta") && ts[3].p(".") && ts[4].id("env") && ts[5].p(".") && ts[6].k == kID:
		return true
	case len(ts) >= 4 && ts[0].p("{") && ts[len(ts)-2].p(".") && ts[len(ts)-1].k == kID && ts[len(ts)-3].p("}"):
		// {NODE_ENV: "production"}.API: a member the object lacks
		v, known := inlineMember(ts, 0, len(ts)-3, ts[len(ts)-1].v)
		return known && v == nil
	}
	return false
}

// inlineMember reads member key of the object literal ts[open..shut]. It
// returns the string value, or nil if the object has no such member, and
// whether that can be determined: an object with a spread, a computed
// key or a non-string value cannot tell.
func inlineMember(ts []tok, open, shut int, key string) (*string, bool) {
	var found *string
	for j := open + 1; j < shut; {
		end := memberEnd(ts, j, shut)
		if k := ts[j]; k.k != kID && k.k != kStr || !tokAt(ts, j+1).p(":") {
			return nil, false
		}
		if ts[j].v == key {
			if end != j+3 || ts[j+2].k != kStr {
				return nil, false // not a lone string
			}
			v := ts[j+2].v
			found = &v
		}
		j = end + 1
	}
	return found, true
}

// memberEnd returns where the object literal member starting at j ends:
// at its comma on the object's own level, or at shut.
func memberEnd(ts []tok, j, shut int) int {
	depth := 0
	for ; j < shut; j++ {
		switch {
		case ts[j].p("(") || ts[j].p("[") || ts[j].p("{"):
			depth++
		case ts[j].p(")") || ts[j].p("]") || ts[j].p("}"):
			depth--
		case depth == 0 && ts[j].p(","):
			return j
		}
	}
	return shut
}

func tokAt(ts []tok, i int) tok {
	if i < 0 || i >= len(ts) {
		return tok{k: kP, v: ";"}
	}
	return ts[i]
}

// value returns the values of one operand, or nil if unknown, and how
// many names went into them: a name, this.X, or those in a template.
func (r *resolver) value(u *unit, n node, at, depth int) ([]string, int) {
	switch n.k {
	case 'l':
		return []string{n.s}, 0
	case 't':
		return r.template(u, n.parts, at, depth)
	case 's':
		v := r.field(u, n, at, depth)
		return v, used(v)
	case 'r':
		v := r.lookup(u, n.names, depth+1)
		return v, used(v)
	case 'g':
		return r.evaluate(u, n.group, at, depth+1, true)
	case 'x':
		v := r.expression(u, n.f, n.lo, n.hi, at, depth+1)
		return v, used(v)
	case 'c':
		v := r.returned(u, n, depth+1)
		if v == nil {
			return nil, 0
		}
		return v, max(used(v), 1) // the function counts as a name used
	}
	return nil, 0
}

// followed reports whether a member access, call or index follows at i,
// in which case the call before it is not the value.
func followed(f *file, i int) bool {
	return f.at(i).p(".") || f.at(i).p("?.") || f.at(i).p("(") || f.at(i).p("[")
}

// returned returns what a function called by name returns, when its body
// is a single returned expression: () => `/api/pets` or
// function(){ return x }. Its parameters are unknown.
func (r *resolver) returned(u *unit, n node, depth int) []string {
	if depth > maxDepth || r.over() {
		return nil
	}
	name := n.names[0]
	o := u.owner(name)
	if o == nil || o.bound[name] != 1 {
		return nil
	}
	o, name = r.definer(o, name)
	if o == nil {
		return nil
	}
	f := o.f
	start := -1
	if len(n.names) == 2 {
		// api.user(id): a function an object bound once holds
		sp, ok := o.tally.value[name]
		if !ok || o.mutable[name] || !f.at(sp.lo).p("{") || f.closing(sp.lo) != sp.hi-1 {
			return nil
		}
		if start = memberFunction(f, sp.lo, n.names[1]); start < 0 {
			return nil
		}
	} else if sp, ok := o.names[name]; ok {
		start = sp.lo // name = (...) => ..., name = function(...) {...}
		if f.at(start).id("async") {
			return nil
		}
		if f.at(start).id("function") {
			start++
		}
	} else if s, ok := f.functions().declared[declKey{o, name}]; ok { // function name(...) {...}
		start = s.def.at
	}
	if s, ok := f.functions().at[start]; ok {
		lo, hi := s.def.lo, s.def.hi
		if !s.def.expr {
			// { return x }: nothing after a return runs
			if !f.at(lo).id("return") {
				return nil
			}
			lo, hi = lo+1, exprEnd2(f, lo+1, hi)
		}
		return r.expression(s, f, lo, hi, lo, depth)
	}
	return nil
}

// definer follows an imported name to the module that defines it, and
// returns that unit and its local name, or u and name if not imported.
func (r *resolver) definer(u *unit, name string) (*unit, string) {
	imp, ok := u.imports[name]
	if !ok || imp.mod == "" {
		return u, name
	}
	if imp.ns {
		return nil, ""
	}
	mod, name := imp.mod, imp.name
	for range maxDepth {
		m, ok := r.units[mod]
		if !ok || r.dup[mod] {
			return nil, ""
		}
		e, ok := m.exports[name]
		switch {
		case !ok || e.isValue:
			return nil, ""
		case e.mod != "":
			mod, name = e.mod, e.name
			continue
		}
		if m.bound[e.local] != 1 {
			return nil, ""
		}
		return m, e.local
	}
	return nil, ""
}

// memberFunction returns where the function the object at open holds as
// key starts, as functions() indexes it, or -1: key: x => ...,
// key: function (x) {...}, or key(x) {...}.
func memberFunction(f *file, open int, key string) int {
	end := f.closing(open)
	for j := open + 1; j < end; j = exprEnd2(f, j, end) + 1 {
		t := f.at(j)
		if t.k != kID && t.k != kStr || t.v != key || int(f.encl[j]) != open {
			continue
		}
		switch next := f.at(j + 1); {
		case next.p("("):
			return j + 1 // a method
		case next.p(":") && f.at(j+2).id("function"):
			k := j + 3 + b2i(f.at(j+3).p("*"))
			return k + b2i(f.at(k).k == kID) // function name(...)
		case next.p(":") && !f.at(j+2).id("async"):
			return j + 2
		}
		return -1
	}
	return -1
}

func used(v []string) int {
	if v == nil {
		return 0
	}
	return 1
}

// template returns the values of a template, with unknown for each
// expression whose value is unknown.
func (r *resolver) template(u *unit, parts []part, at, depth int) ([]string, int) {
	outs, names := []string{""}, 0
	for _, p := range parts {
		if len(p.s) > maxRoute {
			return nil, 0 // longer than any route: not part of one
		}
		if !p.expr {
			for i := range outs {
				outs[i] += p.s
			}
			continue
		}
		sub := newFile("", lex(p.s, exprTokens))
		var v []string
		if nodes, end := chain(sub, 0, len(sub.ts)); nodes != nil && end == len(sub.ts) {
			var k int
			v, k = r.evaluate(u, nodes, at, depth+1, true)
			names += k
		} else if v = r.expression(u, sub, 0, len(sub.ts), at, depth+1); v != nil {
			names++ // a choice of values: a || b, c ? a : b
		}
		if v == nil {
			v = []string{unknown} // shape rejects a value that starts with unknown
		}
		outs = product(outs, v)
	}
	return outs, names
}

// field returns the values of this.X in the class enclosing at.
func (r *resolver) field(u *unit, n node, at, depth int) []string {
	{
		if at < 0 || len(n.names) != 1 {
			return nil
		}
		c := u.classAt(at)
		if c == nil {
			return nil
		}
		s, ok := c.fields[n.names[0]]
		if !ok {
			return nil
		}
		// evaluated where it is written (a constructor's parameters and
		// locals, or what the class sees), not in the scope of the use
		key := memoKey{name: n.names[0], at: c.lo, f: u.f}
		return r.once(key, func() []string { return r.expression(u.f.unitAt(s.lo), u.f, s.lo, s.hi, s.lo, depth+1) })
	}
}

// truth reports whether a condition's values are all true (1), all false
// (-1), or unknown (0). A string is true unless empty; undefined is false.
func truth(v []string) int {
	if len(v) == 0 || anyUnknownButAbsent(v) {
		return 0
	}
	t := 0
	for _, x := range v {
		k := 1
		if x == "" || x == absent {
			k = -1
		}
		if t != 0 && k != t {
			return 0
		}
		t = k
	}
	return t
}

func anyUnknownButAbsent(v []string) bool {
	for _, x := range v {
		if x != absent && strings.ContainsAny(x, unknown+unknownParam+absent) {
			return true
		}
	}
	return false
}

// all reports whether every value is s.
func all(v []string, s string) bool {
	if len(v) == 0 {
		return false
	}
	for _, x := range v {
		if x != s {
			return false
		}
	}
	return true
}

// anyUnknown reports whether any value has an unknown part.
func anyUnknown(v []string) bool {
	for _, x := range v {
		if strings.ContainsAny(x, unknown+unknownParam+absent) {
			return true
		}
	}
	return false
}

// rootedAll reports whether every value is a root-relative path: one
// leading slash, not two, which would start a host.
func rootedAll(v []string) bool {
	if len(v) == 0 {
		return false
	}
	for _, s := range v {
		if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
			return false
		}
	}
	return true
}

func product(a, b []string) []string {
	out := make([]string, 0, len(a)*len(b))
	for _, x := range a {
		for _, y := range b {
			if len(x)+len(y) > maxRoute {
				// longer than any route: not built, so a long string joined a
				// thousand times is not copied a thousand times
				out = append(out, unknown)
				continue
			}
			out = append(out, x+y)
		}
	}
	return capped(out)
}

// evaluate returns the values of a concatenation, with unknown for each
// unknown operand, and how many names went into them. An unknown first
// operand yields no value, unless strict is false and a root-relative
// path follows it, written or evaluated: a host followed by a path is the
// path.
func (r *resolver) evaluate(u *unit, nodes []node, at, depth int, strict bool) ([]string, int) {
	if len(nodes) == 0 || depth > maxDepth || r.over() {
		return nil, 0
	}
	vals := make([][]string, len(nodes))
	names := make([]int, len(nodes))
	for i, n := range nodes {
		if n.k == 'u' {
			continue
		}
		var k int
		vals[i], k = r.value(u, n, at, depth)
		names[i] = k
	}
	used := 0
	for _, k := range names {
		used += k
	}
	if vals[0] == nil {
		if strict {
			return nil, 0
		}
		lead := -1
		for i := 1; i < len(vals) && lead < 0; i++ {
			if rootedAll(vals[i]) {
				lead = i
			}
		}
		if lead < 0 {
			return nil, 0
		}
		used = 0
		for _, k := range names[lead:] {
			used += k
		}
		vals = vals[lead:]
	}
	outs := []string{""}
	for _, v := range vals {
		if v == nil {
			v = []string{unknown}
		}
		outs = product(outs, v)
	}
	return outs, used
}

// over reports whether ctx is done. It is called often, so it checks ctx
// only once every 4096 calls, and stays true once it is.
func (r *resolver) over() bool {
	if r.done {
		return true
	}
	r.steps++
	if r.steps%4096 != 0 {
		return false
	}
	r.done = r.ctx.Err() != nil
	return r.done
}

// classAt returns the innermost class enclosing position at: among the
// classes that start before it, the smallest that contains it, looking
// back no further than maxNestedClasses.
func (u *unit) classAt(at int) *class {
	cs := u.f.cls
	i := sort.Search(len(cs), func(i int) bool { return cs[i].lo > at })
	var best *class
	for k := i - 1; k >= 0 && k >= i-maxNestedClasses; k-- {
		c := &cs[k]
		if c.lo <= at && at < c.hi && (best == nil || c.hi-c.lo < best.hi-best.lo) {
			best = c
		}
	}
	return best
}

// maxNestedClasses limits how many preceding classes classAt examines.
const maxNestedClasses = 256
