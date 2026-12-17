package jsroutes

import (
	"context"
	"maps"
	"math"
	"slices"
	"strings"
)

// file is a parsed script. For each token it records the matching bracket
// (pair, -1 for none) and the innermost enclosing bracket (encl, -1 at the
// top level), computed once so structural queries never rescan the
// script.
type file struct {
	late    func() bool // whether the deadline has passed, asked by the passes that read the file; nil when there is none
	key     string
	ts      []tok
	pair    []int32
	encl    []int32
	stop    []int32 // end of the expression starting at each token; see exprEnd2
	decl    []bool  // whether each token is in a declaration list; see inDeclaration
	declVar []bool  // whether that list is a var's
	top     *unit
	mods    []*unit        // a bundle's modules, in order, none nested in another
	scopes  []*unit        // every scope, ordered by start
	scopeOf []int32        // innermost scope of each token
	cls     []class        // classes, ordered by start
	byName  map[string]int // each class name's index in cls, -1 for a name two classes have: see className
	module  int            // 1 written as a module, -1 not, 0 not yet read: see esModule
	settled bool           // bindings are final, so lookups may be cached
	read    map[objKey]any // cached reads of object literals, by opening brace
	funcs   *funcIndex     // functions, indexed on first use
	levels  map[int]*level // brackets' separators and arrows, indexed on first use
	// a bundle runtime's require function, outside any module; code the
	// bundler hoisted out of a module calls it as that module's require
	require     string
	requireUnit *unit // the scope that binds require
}

func newFile(key string, ts []tok) *file {
	f := &file{key: key, ts: ts, pair: make([]int32, len(ts)), encl: make([]int32, len(ts))}
	var stack []int32
	for i, t := range ts {
		f.pair[i] = -1
		top := int32(-1)
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		f.encl[i] = top
		if t.k != kP {
			continue
		}
		switch t.v {
		case "(", "[", "{":
			stack = append(stack, int32(i))
		case ")", "]", "}":
			// A closing bracket of the wrong kind closes nothing, so an
			// unbalanced script does not shift the structure that follows.
			if top >= 0 && closes(ts[top].v, t.v) {
				stack = stack[:len(stack)-1]
				f.pair[i], f.pair[top] = top, int32(i)
				if len(stack) > 0 {
					f.encl[i] = stack[len(stack)-1]
				} else {
					f.encl[i] = -1
				}
			}
		}
	}
	f.stops()
	return f
}

// noStop marks an expression that runs into a bracket never closed;
// exprEnd2 ends it at the bound it is given.
const noStop = int32(math.MaxInt32)

// stops computes, for each token, where an expression starting there ends
// and whether it is in a declaration list. Both are the same for every
// token at one bracket level between two stops, so one right-to-left and
// one left-to-right pass replace a scan per token.
func (f *file) stops() {
	n := len(f.ts)
	f.stop, f.decl = make([]int32, n), make([]bool, n)
	level := func(e int32) int { return int(e) + 1 } // top level is -1
	next := make([]int32, n+1)
	for i := range next {
		next[i] = noStop - 1 // end of the script: any bound comes first
	}
	for k, t := range slices.Backward(f.ts) {
		e, at := level(f.encl[k]), int32(k) //nolint:gosec // tokens are bounded by MaxTokens, far inside int32
		switch {
		case t.p(")") || t.p("]") || t.p("}"):
			f.stop[k] = at
			if p := f.pair[k]; p >= 0 {
				next[level(p)] = at // end of the bracket's contents
			} else {
				next[e] = at
			}
		case t.p(",") || t.p(";"):
			f.stop[k] = at
			next[e] = at
		case (t.p("(") || t.p("[") || t.p("{")) && f.pair[k] < 0:
			next[e] = noStop
			f.stop[k] = noStop
		default:
			f.stop[k] = next[e]
		}
	}
	declaring, isVar := make([]bool, n+1), make([]bool, n+1)
	f.declVar = make([]bool, n)
	for k, t := range f.ts {
		e := level(f.encl[k])
		f.decl[k] = declaring[e]
		f.declVar[k] = declaring[e] && isVar[e]
		switch {
		case t.p(";"):
			declaring[e] = false
		case t.k == kID && declarators[t.v]:
			declaring[e], isVar[e] = true, t.v == "var"
		case (t.p("(") || t.p("[") || t.p("{")) && k+1 <= n:
			declaring[level(int32(k))] = false
		}
	}
}

func closes(open, shut string) bool {
	return open == "(" && shut == ")" || open == "[" && shut == "]" || open == "{" && shut == "}"
}

// funcIndex looks up a file's functions by where their definition starts,
// and declared functions by name and declaring scope.
type funcIndex struct {
	at       map[int]*unit
	declared map[declKey]*unit
}

type declKey struct {
	in   *unit
	name string
}

// functions builds the file's funcIndex on first use.
func (f *file) functions() *funcIndex {
	if f.funcs != nil {
		return f.funcs
	}
	ix := &funcIndex{at: map[int]*unit{}, declared: map[declKey]*unit{}}
	for _, s := range f.scopes {
		if !s.fn {
			continue
		}
		if _, dup := ix.at[s.def.at]; !dup {
			ix.at[s.def.at] = s
		}
		if f.at(s.def.at-2).id("function") && f.at(s.def.at-1).k == kID {
			k := declKey{s.parent, f.at(s.def.at - 1).v}
			if _, dup := ix.declared[k]; !dup {
				ix.declared[k] = s
			}
		}
	}
	f.funcs = ix
	return ix
}

// objKey identifies a cached read of an object literal.
type objKey struct {
	open int
	what string
}

// remember caches a read of an object literal, so options shared by many
// requests are read once.
func (f *file) remember(k objKey, v any) {
	if f.read == nil {
		f.read = map[objKey]any{}
	}
	f.read[k] = v
}

// at returns the token at i, or a semicolon past either end.
func (f *file) at(i int) tok {
	if i < 0 || i >= len(f.ts) {
		return tok{k: kP, v: ";"}
	}
	return f.ts[i]
}

// closing returns the index of the bracket that closes the one at i, or
// the end of the script.
func (f *file) closing(i int) int {
	if p := int(f.pair[i]); p > i {
		return p
	}
	return len(f.ts)
}

// unit is a scope that names are counted in: a script, one module of a
// bundle, or a function.
type unit struct {
	f      *file
	key    string
	lo, hi int
	params []string
	parent *unit

	bound        map[string]int           // number of times each name is bound here
	names        map[string]span          // names bound once, and the expression they are bound to
	picks        map[string]picked        // names destructured from a member path: {k: e} = a.b gives e a.b.k
	objects      map[string]object        // names bound once to an object literal of strings
	literals     map[string]span          // names bound once to an object literal, where it is written
	imports      map[string]imported      // names bound by an import
	exports      map[string]exported      // exports, by exported name
	mutable      map[string]bool          // names whose object may be changed
	importers    map[string]bool          // exports a module importing them writes or hands on
	outward      []outward                // effects on other units' exports
	fn           bool                     // a function scope, read for one call at a time
	block        bool                     // a block or for loop with let, const or class of its own
	tally        tally                    // values given to its names
	idx          int                      // index among the file's scopes
	def          definition               // a function's definition
	owners       map[string]*unit         // cached lookups: name to binding scope, nil if unbound
	toks         []int32                  // tokens it owns, in order
	methodWrites map[string][]methodWrite // what each name's method is set to here: see methodWritesOf
	paramAt      map[string]int           // each parameter's index, -1 for a name only a pattern binds: see paramIndex
}

type span struct{ lo, hi int }

// object holds the members of an object literal that are strings or
// objects of strings.
type object map[string]any

type imported struct {
	mod      string // key of the source unit
	name     string // exported name; empty for a namespace
	ns       bool
	interop  bool // webpack's n(m) interop wrapper: its .a is the module's default
	assigned bool // bound by assignment (var r = n(1)), so counted with the unit's writes
}

type exported struct {
	local string // the local name
	mod   string // or, when re-exported, the source unit and name
	name  string
	// or a string the export is defined as: a bundle's property defined
	// with a value is read-only
	value   string
	isValue bool
}

var declarators = map[string]bool{"var": true, "let": true, "const": true}

// notNames are the reserved words, which never name a bound value. get,
// set, async, static, from, as and of are ordinary names outside the
// positions that give them meaning.
var notNames = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true, "with": true, "return": true, "typeof": true,
	"new": true, "case": true, "void": true, "delete": true, "throw": true, "in": true, "of": true, "instanceof": true,
	"else": true, "do": true, "yield": true, "await": true, "function": true, "class": true, "var": true, "let": true,
	"const": true, "import": true, "export": true, "default": true, "this": true, "true": true, "false": true,
	"null": true, "undefined": true, "super": true, "extends": true, "try": true, "finally": true, "break": true,
	"continue": true, "debugger": true, "arguments": true, "eval": true, "enum": true,
}

var assigns = map[string]bool{
	"=": true, "+=": true, "-=": true, "*=": true, "/=": true, "%=": true, "**=": true, "<<=": true, ">>=": true,
	">>>=": true, "&=": true, "|=": true, "^=": true, "&&=": true, "||=": true, "??=": true,
}

var controls = map[string]bool{"if": true, "while": true, "switch": true, "with": true, "for": true, "catch": true}

// Binding rules. A name is declared in a scope (var, let, const, function,
// class, parameter, catch, import) and written wherever code assigns to
// it; a write goes to the nearest enclosing declaration, or to the
// script's top scope if there is none. A name has a single value only if
// it is given a value once, by a declaration or a write. Every form of
// assignment counts (parameter, destructuring, loop variable, compound
// assignment, ++), so a function's own e is never confused with an outer
// e. A declaration without an initializer gives no value; with one such
// declaration and one write, the write is the value, because bundlers
// declare names first and assign each one later, once.

// tally counts the values given to a scope's names.
type tally struct {
	given   map[string]int  // values given: initialized declarations, writes, parameters
	plain   map[string]int  // declarations without an initializer
	value   map[string]span // the expression given by = or an initializer
	inits   map[string]int  // declarations with an initializer
	written map[string]bool // written in this scope or a nested one
}

// declare records the declarations among a scope's own tokens.
func (u *unit) declare() {
	f := u.f
	u.tally = tally{given: map[string]int{}, plain: map[string]int{}, value: map[string]span{}, inits: map[string]int{}, written: map[string]bool{}}
	for _, p := range u.params {
		if p != "" {
			u.tally.give(p, nil)
		}
	}
	u.each(func(i int) int {
		prev := f.at(i - 1)
		if i == u.lo {
			prev = tok{k: kP, v: ";"}
		}
		if prev.p(".") || prev.p("?.") {
			return i
		}
		return u.declaredAt(i, prev)
	})
}

// give counts a value given to name and records its expression, if any.
func (t tally) give(name string, s *span) {
	if notNames[name] {
		return
	}
	t.given[name]++
	if s != nil {
		t.value[name] = *s
	}
}

// declaredAt records a declaration at i, if any, and returns where to
// continue.
func (u *unit) declaredAt(i int, prev tok) int {
	f, t, tk := u.f, u.tally, u.f.ts[i]
	declaring := prev.k == kID && declarators[prev.v] || prev.p(",") && inDeclaration(f, i, u.lo)
	if u.block && declaring && f.declVar[i] {
		t = u.hoisted().tally // a var is the function's
	}
	switch {
	case tk.k == kID && declaring:
		if f.at(i + 1).p("=") {
			t.give(tk.v, &span{i + 2, exprEnd2(f, i+2, u.hi)})
			t.inits[tk.v]++
		} else if !notNames[tk.v] {
			t.plain[tk.v]++
		}
	case tk.k == kID && (prev.id("function") || prev.id("class")):
		t.give(tk.v, nil)
	case (tk.p("{") || tk.p("[")) && declaring:
		// const {a, b: c} = ..., let [d] = ...: each name gets an unknown value
		end := f.closing(i)
		for j := i + 1; j < end; j++ {
			if boundIn(f, j) {
				t.give(f.ts[j].v, nil)
			}
		}
		return end
	}
	return i
}

// writes records every write in a file against the scope whose declaration
// it assigns.
func writes(f *file) {
	for i := range f.ts {
		if prev := f.at(i - 1); !prev.p(".") && !prev.p("?.") {
			writtenAt(f, i)
		}
	}
}

// writtenAt records a write at i, if any.
func writtenAt(f *file, i int) {
	tk, prev, next := f.ts[i], f.at(i-1), f.at(i+1)
	switch {
	case tk.k == kID && prev.k == kID && declarators[prev.v], tk.k == kID && prev.p(",") && inDeclaration(f, i, f.unitAt(i).lo):
		// a declaration: recorded by declaredAt
	case tk.k == kID && next.p("=") && classField(f, i):
		// an instance property of a class, not a name
	case tk.k == kID && next.k == kP && assigns[next.v]:
		switch {
		case next.v == "+=" && appendsQuery(f, i+2):
			// u += "?" + params: a query appended keeps the path u holds
		case next.v != "=":
			write(f, i, tk.v, nil)
		case selfReplace(f, i):
			// r = r.replace("{id}", ...) fills a placeholder; .replace keeps it
			// a placeholder, so r keeps its value
		case assignsValue(f, i, prev):
			write(f, i, tk.v, &span{i + 2, exprEnd2(f, i+2, len(f.ts))})
		}
		// a default in a pattern or parameter list is counted with it
	case tk.k == kID && (next.p("++") || next.p("--") || prev.p("++") || prev.p("--")):
		write(f, i, tk.v, nil)
	case tk.p("(") && prev.id("for"):
		// for (x of y), for (x in y): written on each iteration
		if j := i + 1; f.at(j).k == kID && !declarators[f.at(j).v] && (f.at(j+1).id("of") || f.at(j+1).id("in")) {
			write(f, j, f.at(j).v, nil)
		}
	case (tk.p("}") || tk.p("]")) && next.p("="):
		if open := int(f.pair[i]); open >= 0 && (tk.p("]") || !block(f, open)) && !declaredPattern(f, open) {
			writePattern(f, open, i)
		}
	}
}

// appendsQuery reports whether the expression at j starts a query string:
// "?..." or `?${...}`, or the same with "&".
func appendsQuery(f *file, j int) bool {
	t := f.at(j)
	switch t.k {
	case kStr:
		return strings.HasPrefix(t.v, "?") || strings.HasPrefix(t.v, "&")
	case kTpl:
		if ps := t.parts(); len(ps) > 0 && !ps[0].expr {
			return strings.HasPrefix(ps[0].s, "?") || strings.HasPrefix(ps[0].s, "&")
		}
	default:
	}
	return false
}

// selfReplace reports whether the assignment to the name at i assigns it
// its own value followed only by .replace calls:
// r = r.replace(a, b).replace(c, d).
func selfReplace(f *file, i int) bool {
	j := i + 2
	if !f.at(j).id(f.ts[i].v) {
		return false
	}
	end := exprEnd2(f, j, len(f.ts))
	j++
	for j < end {
		if !f.at(j).p(".") || !f.at(j+1).id("replace") && !f.at(j+1).id("replaceAll") || !f.at(j+2).p("(") {
			return false
		}
		j = f.closing(j+2) + 1
	}
	return j == end && end > i+3
}

// write records a write at i against the scope whose declaration it
// assigns: the nearest enclosing one, or the script's top scope.
func write(f *file, i int, name string, s *span) {
	if notNames[name] {
		return
	}
	o := f.unitAt(i).owner(name)
	if o == nil {
		o = f.top
	}
	o.tally.given[name]++
	o.tally.written[name] = true
	if s != nil {
		o.tally.value[name] = *s
	}
}

// writePattern records a write of every name a destructuring assignment
// between open and shut binds. A nested pattern that is itself assigned
// is handled by its own visit, so nesting costs its tokens once.
func writePattern(f *file, open, shut int) {
	for j := open + 1; j < shut; j++ {
		if t := f.ts[j]; (t.p("[") || t.p("{")) && int(f.pair[j]) > j && f.at(int(f.pair[j])+1).p("=") {
			j = int(f.pair[j])
			continue
		}
		if boundIn(f, j) {
			write(f, j, f.ts[j].v, nil)
		}
	}
}

// declaredPattern reports whether the pattern at open belongs to a
// declaration.
func declaredPattern(f *file, open int) bool {
	prev := f.at(open - 1)
	return prev.k == kID && declarators[prev.v] || prev.p(",") && inDeclaration(f, open, 0) || inParams(f, open)
}

// inParams reports whether the pattern at open is a parameter of a
// function, ({signal: n} = {}) => ...: its = gives a default, and the
// names it binds are the function's, never a write to the scope around.
func inParams(f *file, open int) bool {
	e := int(f.encl[open])
	if e < 0 || !f.ts[e].p("(") {
		return false
	}
	after := f.at(f.closing(e) + 1)
	if after.p("=>") {
		return true
	}
	before := f.at(e - 1)
	return after.p("{") && (before.id("function") || before.k == kID && !controls[before.v])
}

// settleNames computes from a scope's tally how many values each name is
// given, and the expression of each name given exactly one.
func (u *unit) settleNames() {
	t := u.tally
	u.bound = maps.Clone(t.given)
	// a declaration without an initializer that one write assigns is one
	// binding; any other declaration without an initializer adds one
	for name, d := range t.plain {
		if d > 1 || t.given[name] == 0 || t.inits[name] > 0 {
			u.bound[name] += d
		}
	}
	// an import is a binding; one rebound in the unit is not an import:
	// an ES import the unit also declares or writes, or a require assigned
	// more than once
	for name, imp := range u.imports {
		switch {
		case imp.assigned && u.bound[name] != 1, !imp.assigned && u.bound[name] > 0:
			delete(u.imports, name)
			u.bound[name]++
		case !imp.assigned:
			u.bound[name] = 1
		}
	}
	u.names, u.objects, u.literals = map[string]span{}, map[string]object{}, map[string]span{}
	f := u.f
	for name, n := range u.bound {
		s, ok := t.value[name]
		if n != 1 || !ok {
			continue
		}
		if f.at(s.lo).p("{") && f.closing(s.lo) == s.hi-1 {
			if o := objectAt(f, s.lo, 0); o != nil {
				u.objects[name] = o
			}
			u.literals[name] = s
			continue
		}
		u.names[name] = s
	}
}

// destructured is a pattern that reads members of a name or member path:
// const {a, b: c} = x.y, or ({a} = x). Each binding reads x.y.a, ...; a
// rest element reads what is left, every member at once.
type destructured struct {
	open, shut int      // the pattern's braces
	src        []string // the name and members it reads from; nil if not a path
	srcAt      int      // where that path starts
	keys       []pick
}

type pick struct {
	key, name string
	at        int  // the name's token
	rest      bool // ...rest: every member left
}

// destructuringAt reads the pattern that the = at eq assigns, if it is an
// object pattern assigned a name or member path and nothing more.
func destructuringAt(f *file, eq int) (destructured, bool) {
	shut := eq - 1
	if !f.at(eq).p("=") || !f.at(shut).p("}") {
		return destructured{}, false
	}
	open := int(f.pair[shut])
	if open < 0 || !f.ts[open].p("{") || !declaredPattern(f, open) && !f.at(open-1).p("(") {
		return destructured{}, false
	}
	d := destructured{open: open, shut: shut, srcAt: eq + 1}
	if f.at(eq+1).k == kID {
		path, known, end := memberPathAt(f, eq+1)
		if known && ends(f.at(end)) {
			d.src = append([]string{f.at(eq + 1).v}, path...)
		}
	}
	for j := open + 1; j < shut; {
		end := exprEnd2(f, j, shut)
		switch {
		case f.at(j).p("...") && f.at(j+1).k == kID && j+2 == end:
			d.keys = append(d.keys, pick{name: f.at(j + 1).v, at: j + 1, rest: true})
		case (f.at(j).k == kID || f.at(j).k == kStr) && f.at(j+1).p(":") && f.at(j+2).k == kID && j+3 == end:
			d.keys = append(d.keys, pick{key: f.at(j).v, name: f.at(j + 2).v, at: j + 2})
		case f.at(j).k == kID && j+1 == end:
			d.keys = append(d.keys, pick{key: f.at(j).v, name: f.at(j).v, at: j})
		default:
			// a default, a nested pattern or a computed key: read nothing
			// through it, and take nothing as known
			d.keys = append(d.keys, pick{rest: true, at: -1})
		}
		j = end + 1
	}
	return d, true
}

// ends reports whether t ends the expression a pattern is assigned.
func ends(t tok) bool {
	return t.p(";") || t.p(",") || t.p(")") || t.p("}")
}

// picked is the member path a destructured name reads, and the scope the
// pattern reads it in.
type picked struct {
	path []string
	at   *unit
}

// picks records, for every name a declaration destructures from a member
// path, the path it reads: lookups follow it as they follow a.b.k.
func picks(f *file) {
	for i, t := range f.ts {
		if !t.p("=") {
			continue
		}
		d, ok := destructuringAt(f, i)
		if !ok || d.src == nil || !declaredPattern(f, d.open) {
			continue
		}
		for _, k := range d.keys {
			if k.rest || k.at < 0 {
				continue
			}
			u := f.unitAt(k.at).owner(k.name)
			if u == nil {
				continue
			}
			if u.picks == nil {
				u.picks = map[string]picked{}
			}
			// the source is read where the pattern is, which a var hoisted
			// out of a block is not
			u.picks[k.name] = picked{path: append(append([]string{}, d.src...), k.key), at: f.unitAt(i)}
		}
	}
}

// boundIn reports whether the token at j, in a parameter list or a
// pattern, is a name it binds: not a member, not the object of a member
// written, and not a key before a colon.
func boundIn(f *file, j int) bool {
	t := f.ts[j]
	if t.k != kID || notNames[t.v] {
		return false
	}
	prev := f.at(j - 1)
	if prev.p(".") || prev.p("?.") {
		return false
	}
	next := f.at(j + 1)
	// o.k, o?.k, o[k]: a member the pattern writes, not a name it binds
	return !next.p(":") && !next.p(".") && !next.p("?.") && !next.p("[")
}

// assignsValue reports whether name = at i assigns the value that
// follows, rather than a default in a pattern or a parameter list.
func assignsValue(f *file, i int, prev tok) bool {
	if prev.k == kID && declarators[prev.v] {
		return true
	}
	e := f.encl[i]
	if e < 0 {
		return true
	}
	end := f.closing(int(e))
	switch f.ts[e].v {
	case "{":
		if f.at(end + 1).p("=") {
			return false // a default in a destructuring pattern
		}
		return block(f, int(e))
	case "[":
		return !f.at(end + 1).p("=")
	case "(":
		after := f.at(end + 1)
		return !after.p("=>") && !after.p("{")
	}
	return true
}

// block reports whether the brace at open starts a statement block rather
// than an object or a pattern.
func block(f *file, open int) bool {
	prev := f.at(open - 1)
	if open == 0 {
		return true
	}
	switch prev.k {
	case kP:
		return prev.v == ")" || prev.v == "=>" || prev.v == ";" || prev.v == "}" || prev.v == "{"
	case kID:
		return prev.v == "else" || prev.v == "try" || prev.v == "finally" || prev.v == "do"
	default:
		return false
	}
}

// classField reports whether name = at i is a field declared directly in
// a class body.
func classField(f *file, i int) bool {
	e := f.encl[i]
	if e < 0 || !f.ts[e].p("{") {
		return false
	}
	prev := f.at(i - 1)
	if int(e) != i-1 && !prev.p(";") && !prev.p("}") {
		return false
	}
	return classBody(f, int(e))
}

// classBody reports whether the brace at open starts a class body: it
// follows class, an optional name, and an optional extends clause.
func classBody(f *file, open int) bool {
	for k := open - 1; k >= 0 && k >= open-12; k-- {
		t := f.ts[k]
		if t.id("class") {
			return !f.at(k+1).p(":") && !f.at(k-1).p(".")
		}
		if t.k == kP && (t.v == ";" || t.v == "{" || t.v == "}" || t.v == "=>") {
			return false
		}
		if t.k == kP && t.v == ")" {
			if p := f.pair[k]; p >= 0 && int(p) < k {
				k = int(p)
			}
		}
	}
	return false
}

// inDeclaration reports whether a name after a comma is another binding
// of a var, let or const declaration at its own depth.
func inDeclaration(f *file, i, _ int) bool {
	return i >= 0 && i < len(f.decl) && f.decl[i]
}

// exprEnd2 returns where the expression starting at i ends: at a comma or
// semicolon at its own depth, or at the bracket that encloses it.
func exprEnd2(f *file, i, hi int) int {
	if i < 0 || i >= hi || i >= len(f.ts) {
		return min(hi, len(f.ts))
	}
	if s := f.stop[i]; s != noStop && int(s) < hi {
		return int(s)
	}
	return min(hi, len(f.ts))
}

// maxObjectDepth limits how deeply nested object literals are read.
const maxObjectDepth = 3

// objectAt returns the members of the object literal opening at i that
// are strings, templates without substitutions, or objects of those.
// Computed keys, spreads, getters and methods are skipped.
func objectAt(f *file, i, depth int) object {
	if depth > maxObjectDepth || !f.at(i).p("{") {
		return nil
	}
	end := f.closing(i)
	o := object{}
	for j := i + 1; j < end; {
		t := f.ts[j]
		switch {
		case t.p("[") && f.at(j+1).k == kStr && f.at(j+2).p("]") && f.at(j+3).p(":"):
			// ["b"]: v is b: v; read below as if written so
			delete(o, f.at(j+1).v)
			if v := f.at(j + 4); v.k == kStr && exprEnd2(f, j+4, end) == j+5 {
				o[f.at(j+1).v] = v.v
			}
			j = exprEnd2(f, j+4, end) + 1
			continue
		case t.p("["):
			clear(o) // a key worked out at run time may be any member
		case (t.id("get") || t.id("set")) && (f.at(j+1).k == kID || f.at(j+1).k == kStr) && f.at(j+2).p("("):
			delete(o, f.at(j+1).v) // an accessor: what the member holds is not read
		}
		if (t.k == kID || t.k == kStr || t.k == kNum) && f.at(j+1).p(":") {
			v := f.at(j + 2)
			stop := exprEnd2(f, j+2, end)
			delete(o, t.v) // the last member of a name is the one
			switch {
			case v.k == kStr && stop == j+3:
				o[t.v] = v.v
			case v.k == kTpl && len(v.parts()) == 1 && stop == j+3:
				o[t.v] = v.parts()[0].s
			case v.p("{"):
				if inner := objectAt(f, j+2, depth+1); len(inner) > 0 {
					o[t.v] = inner
				}
			}
			j = stop + 1
			continue
		}
		j = exprEnd2(f, j, end) + 1
	}
	return o
}

// escapes finds the objects that may be changed. An object may change
// when a member is written, through the name or a member path; when it,
// or an object a member path reaches, is assigned to another name, passed
// to a call, returned, spread or nested in another object; when a method
// is called on it, which can change it through this; or through Object.
// A string reached by a path escapes unchanged, as does a value converted
// to a string or compared. JavaScript has no other way to change an
// object, so an object with none of these uses keeps its literal value.
// Each use of a name is resolved to the scope that binds it there.
func escapes(ctx context.Context, f *file) {
	for _, s := range f.scopes {
		s.mutable = map[string]bool{}
		s.outward = nil
	}
	for i := range f.ts {
		if i&4095 == 0 && ctx.Err() != nil {
			return // read stops here, and drops the file
		}
		escapeAt(f, i)
	}
}

// escapeAt records what the use of a name at i does to its object, as
// escapes counts it.
func escapeAt(f *file, i int) {
	t := f.ts[i]
	if t.k != kID {
		return
	}
	prev, next := f.at(i-1), f.at(i+1)
	// an arrow's parameter, a => ..., is its binding: looked up, an arrow
	// nested in a thousand others walks a thousand scopes
	if prev.p(".") || prev.p("?.") || prev.k == kID && (prev.v == "import" || prev.v == "as") || next.id("as") || next.p("=>") {
		return
	}
	u := f.unitAt(i).owner(t.v)
	if u == nil {
		return
	}
	_, obj := u.objects[t.v]
	imp, isImport := u.imports[t.v]
	if !obj && !isImport || definedHere(f, i, obj) || inExportList(f, i) || inImportList(f, i) {
		return
	}
	path, known, end := memberPathAt(f, i)
	if d, ok := destructuringAt(f, i-1); ok && d.src != nil && d.srcAt == i {
		// a pattern reads the members it names: only one that holds an
		// object gives that object away
		for _, k := range d.keys {
			if k.rest {
				u.gave(t.v, imp, isImport, path, known)
				break
			}
			u.gave(t.v, imp, isImport, append(slices.Clone(path), k.key), known)
		}
		return
	}
	switch {
	case len(path) > 0 && (memberWritten(f, i) || inPattern(f, i)):
		// o.k = v, and [o.k] = v, ({a: o.k} = v): a member written
		u.changed(t.v, imp, isImport, path, known)
	case len(path) == 1 && f.at(end).p("(") && obj && thisless(f, u.tally.value[t.v], path[0]):
		// a function it holds that cannot change it through this
	case len(path) > 0 && f.at(end).p("("):
		// a method call: its receiver is the method's this
		u.gave(t.v, imp, isImport, path[:len(path)-1], known)
	case readOnly(prev, f.at(end)):
		// converted to a string or compared
	default:
		u.gave(t.v, imp, isImport, path, known)
	}
}

// memberPathAt returns the members a use of the name at i reads (a.b.c),
// whether every member name is known, and where the path ends.
func memberPathAt(f *file, i int) ([]string, bool, int) {
	var path []string
	known := true
	j := i + 1
	for len(path) < 64 {
		switch {
		case (f.at(j).p(".") || f.at(j).p("?.")) && f.at(j+1).k == kID:
			path = append(path, f.at(j+1).v)
			j += 2
			continue
		case f.at(j).p("[") && int(f.pair[j]) > j:
			if k := f.at(j + 1); (k.k == kStr || k.k == kNum) && f.at(j+2).p("]") {
				path = append(path, k.v)
			} else {
				known = false
				path = append(path, "")
			}
			j = f.closing(j) + 1
			continue
		}
		break
	}
	return path, known, j
}

// readOnly reports whether a value between before and after is only read:
// an operand of arithmetic, a comparison or a test, which keeps no
// reference to an object.
func readOnly(before, after tok) bool {
	return before.k == kP && readsBefore[before.v] || before.k == kID && (before.v == "typeof" || before.v == "void") ||
		after.k == kP && readsAfter[after.v] || after.k == kID && (after.v == "instanceof" || after.v == "in")
}

var (
	readsAfter  = map[string]bool{"+": true, "-": true, "*": true, "/": true, "%": true, "**": true, "===": true, "!==": true, "==": true, "!=": true, "<": true, ">": true, "<=": true, ">=": true, "?": true}
	readsBefore = map[string]bool{"+": true, "-": true, "*": true, "/": true, "%": true, "**": true, "===": true, "!==": true, "==": true, "!=": true, "<": true, ">": true, "<=": true, ">=": true, "!": true}
)

// definedHere reports whether the name at i is its definition or
// declaration rather than a use.
func definedHere(f *file, i int, obj bool) bool {
	prev, next := f.at(i-1), f.at(i+1)
	if obj && next.p("=") && (prev.k == kID && declarators[prev.v] || prev.p(",") || prev.p(";") || prev.p("{") || prev.p("}") || prev.p("(")) {
		return true
	}
	return prev.k == kID && declarators[prev.v] || prev.p(",") && inDeclaration(f, i, 0)
}

// memberWritten reports whether a member path from the name at i is
// written: assigned, incremented, decremented or deleted.
func memberWritten(f *file, i int) bool {
	j := i + 1
	for {
		if (f.at(j).p(".") || f.at(j).p("?.")) && f.at(j+1).k == kID {
			j += 2
			continue
		}
		if f.at(j).p("[") {
			j = f.closing(j) + 1
			continue
		}
		break
	}
	after := f.at(j)
	return after.k == kP && (assigns[after.v] || after.v == "++" || after.v == "--") || f.at(i-1).id("delete")
}

// outward is an effect of a unit on another unit's export: a member
// written, or the export (or what a member path reaches) escaping, which
// changes it only if it is an object. The exporting module decides which
// once every module is read (see resolver.spread).
type outward struct {
	mod, name string   // the module and the exported name; "" for every name
	path      []string // the members, for an escape
	known     bool     // whether every member name is known
	given     bool
}

// changed marks a name's object as changed and, for an import, records the
// change against the exporting module.
func (u *unit) changed(name string, imp imported, isImport bool, path []string, known bool) {
	u.mutable[name] = true
	if isImport {
		u.outward = append(u.outward, outwardOf(imp, path, known, false))
	}
}

// gave records that a name, or a member path of it, escapes. The unit's
// own object changes when the path can reach one of its objects; for an
// import, the exporting module decides.
func (u *unit) gave(name string, imp imported, isImport bool, path []string, known bool) {
	if isImport {
		u.outward = append(u.outward, outwardOf(imp, path, known, true))
		return
	}
	if reaches(u.objects[name], path, known) {
		u.mutable[name] = true
	}
}

// reaches reports whether a member path of an object literal can reach an
// object in it: the object itself or an object member. A string is not
// an object, and a member the literal does not define (an array, a value
// set later) reaches none of it: a literal is a tree, and anything that
// could make it reach one would change the literal first.
func reaches(o object, path []string, known bool) bool {
	if !known {
		return true
	}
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
	_, isObject := v.(object)
	return isObject
}

// outwardOf returns the effect, through an import and a member path, on
// what the module exports.
func outwardOf(imp imported, path []string, known, given bool) outward {
	name := imp.name
	if imp.ns {
		name = ""
		if len(path) > 0 {
			name, path = path[0], path[1:]
			if imp.interop && name == "a" {
				name = "default"
			}
		}
	}
	return outward{mod: imp.mod, name: name, path: path, known: known, given: given}
}

// inImportList reports whether the name at i is in an import { ... } list.
func inImportList(f *file, i int) bool {
	e := int(f.encl[i])
	if e <= 0 || !f.ts[e].p("{") {
		return false
	}
	return f.at(e-1).id("import") || f.at(e-1).p(",") && f.at(e-3).id("import")
}

// inExportList reports whether the name at i is in an export { ... } list.
func inExportList(f *file, i int) bool {
	e := f.encl[i]
	return e > 0 && f.ts[e].p("{") && f.at(int(e)-1).id("export")
}

// thisless reports whether the object literal at sp holds as key a
// function that cannot reach the object through this: an arrow, which
// has no this of its own, or a function whose body never names this.
func thisless(f *file, sp span, key string) bool {
	if !f.at(sp.lo).p("{") {
		return false
	}
	if lo, _ := keyValue(f, sp.lo, key); lo >= 0 && arrowAt(f, lo) {
		return true
	}
	at := memberFunction(f, sp.lo, key)
	s, ok := f.functions().at[at]
	if at < 0 || !ok {
		return false
	}
	for j := s.def.lo; j < s.def.hi; j++ {
		if f.ts[j].id("this") {
			return false
		}
	}
	return true
}

// paramIndex returns the index of the parameter name of a function, or -1:
// a function of thousands of parameters is not searched once for each.
func (u *unit) paramIndex(name string) int {
	if u.paramAt == nil {
		u.paramAt = make(map[string]int, len(u.def.params))
		for i, p := range u.def.params {
			if _, seen := u.paramAt[p]; !seen && p != "" {
				u.paramAt[p] = i
			}
		}
		for _, p := range u.def.bound() {
			if _, seen := u.paramAt[p]; !seen {
				u.paramAt[p] = -1
			}
		}
	}
	if i, ok := u.paramAt[name]; ok {
		return i
	}
	return -1
}

// bindsParam reports whether the function's parameters bind name, in any
// pattern.
func (u *unit) bindsParam(name string) bool {
	u.paramIndex(name)
	_, ok := u.paramAt[name]
	return ok
}

// gone reports, every few thousand tokens, whether the deadline has passed
// while a pass reads the file at i: the file is then dropped whole, so a
// pass may stop where it is.
func (f *file) gone(i int) bool {
	return i&4095 == 4095 && f.late != nil && f.late()
}
