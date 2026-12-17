package jsroutes

import "sort"

// Scopes follow the language: the script, each function (declaration,
// expression, arrow or method), each catch clause, and each block or for
// loop that declares a let, const or class, nested in the scope around
// it. A name resolves to the nearest enclosing scope that binds it, so a
// function's own e leaves an outer e alone; this matters because
// minifiers reuse the same short names across thousands of functions. A
// var in a block belongs to the function around it.

// scopesOf builds a file's scopes: the script's top scope, the modules a
// bundle carries, and every function and catch clause. It assigns each
// token to its innermost scope once.
// bodiesOf returns the file's top and the scope of each function and
// module body in it.
func bodiesOf(f *file, mods []*unit) []*unit {
	byBody := map[int]*unit{}
	for _, m := range mods {
		byBody[m.lo] = m
	}
	scopes := []*unit{{f: f, key: f.key, lo: 0, hi: len(f.ts)}}
	for i := range len(f.ts) {
		if f.gone(i) {
			break
		}
		d, ok := scopeAt(f, i)
		if !ok {
			continue
		}
		if m, isMod := byBody[d.lo]; isMod {
			scopes = append(scopes, m)
			continue
		}
		scopes = append(scopes, &unit{f: f, key: f.key, lo: d.lo, hi: d.hi, params: d.bound(), fn: true, def: d})
	}
	return scopes
}

func scopesOf(f *file, mods []*unit) {
	scopes := bodiesOf(f, mods)
	top := scopes[0]
	scopes = append(scopes, blocksOf(f, scopes)...)
	sort.SliceStable(scopes, func(a, b int) bool {
		if scopes[a].lo != scopes[b].lo {
			return scopes[a].lo < scopes[b].lo
		}
		return scopes[a].hi > scopes[b].hi
	})
	// assign parents and token scopes with a stack of open scopes: scopes
	// are nested intervals
	f.scopeOf = make([]int32, len(f.ts))
	var stack []int
	next := 0
	for i := range f.ts {
		for len(stack) > 0 && scopes[stack[len(stack)-1]].hi <= i {
			stack = stack[:len(stack)-1]
		}
		for next < len(scopes) && scopes[next].lo <= i {
			s := scopes[next]
			if s.hi <= i {
				next++
				continue // an empty body
			}
			for len(stack) > 0 && scopes[stack[len(stack)-1]].hi < s.hi {
				stack = stack[:len(stack)-1] // pop scopes that do not contain it
			}
			if len(stack) > 0 {
				s.parent = scopes[stack[len(stack)-1]]
			}
			s.idx = next
			stack = append(stack, next)
			next++
		}
		if len(stack) > 0 {
			f.scopeOf[i] = int32(stack[len(stack)-1]) //nolint:gosec // scopes are fewer than tokens, which MaxTokens bounds
		}
	}
	for ; next < len(scopes); next++ {
		scopes[next].idx = next
	}
	for i, s := range f.scopeOf {
		scopes[s].toks = append(scopes[s].toks, int32(i))
	}
	f.scopes = scopes
	f.top = top
	f.mods = mods
}

// each visits the tokens a scope owns, excluding nested scopes, in order.
// visit returns how far it read; tokens up to there are skipped.
func (u *unit) each(visit func(i int) int) {
	toks := u.toks
	for k := 0; k < len(toks); {
		i := int(toks[k])
		next := visit(i)
		if next <= i {
			k++
			continue
		}
		k += sort.Search(len(toks)-k, func(m int) bool { return int(toks[k+m]) > next })
	}
}

// methodPosition reports whether a name after t is in method position.
// There even a reserved word followed by (...) { names a method, as in
// delete(e){...}, since no statement has that form.
func methodPosition(t tok) bool {
	return t.p("{") || t.p(",") || t.p("}") || t.p(";") || t.p("*") ||
		t.id("static") || t.id("async") || t.id("get") || t.id("set")
}

// scopeAt reads a function or catch clause starting at i: its parameters
// and body. i is where the parameters start: the parenthesis, or the
// single parameter of an arrow without parentheses.
func scopeAt(f *file, i int) (definition, bool) {
	t := f.at(i)
	switch {
	case t.k == kID && !notNames[t.v] && f.at(i+1).p("=>") && !f.at(i-1).p(".") && !f.at(i-1).p("?."):
		return paramsAndBody(f, i)
	case t.p("("):
		end := f.closing(i)
		after := f.at(end + 1)
		before := f.at(i - 1)
		switch {
		case after.p("=>"):
			return paramsAndBody(f, i)
		case after.p("{"):
			if before.k == kID && controls[before.v] && !before.id("catch") {
				return definition{}, false // if (...) { is a block
			}
			if before.k == kID && (!notNames[before.v] || methodPosition(f.at(i-2))) || before.id("function") || before.id("catch") || before.p("]") ||
				before.p("*") && f.at(i-2).id("function") || before.k == kStr || before.k == kNum {
				// function name(...){, function(...){, function*(...){, a method
				// (named, "quoted", numbered or [computed]), or catch (e) {
				return paramsAndBody(f, i)
			}
		}
	}
	return definition{}, false
}

// unitAt returns the innermost scope that contains token i.
func (f *file) unitAt(i int) *unit {
	if i < 0 || i >= len(f.scopeOf) {
		return f.top
	}
	return f.scopes[f.scopeOf[i]]
}

// owner returns the scope that binds a name used in u: u or the nearest
// enclosing scope that binds it, or nil if none does.
func (u *unit) owner(name string) *unit {
	if u.f.settled {
		return u.settledOwner(name)
	}
	for s := u; s != nil; s = s.parent {
		if s.binds(name) {
			return s
		}
	}
	return nil
}

func (s *unit) binds(name string) bool {
	return s.bound[name] > 0 || s.imports[name].mod != "" || s.tally.given[name] > 0 || s.tally.plain[name] > 0
}

// holds reports whether s is u or nested in it. Scopes of a file are
// nested intervals, so this compares positions instead of walking parents.
func (u *unit) holds(s *unit) bool {
	return s != nil && s.f == u.f && (s == u || u.lo <= s.lo && s.hi <= u.hi && s.idx > u.idx)
}

// settledOwner is owner once a file's bindings are final. Each scope on
// the walk caches the answer, so a lookup from deep inside nested
// functions pays for the depth once, not on every use.
func (u *unit) settledOwner(name string) *unit {
	var path []*unit
	var found *unit
	for s := u; s != nil; s = s.parent {
		if o, ok := s.owners[name]; ok {
			found = o
			break
		}
		if s.binds(name) {
			found = s
			break
		}
		path = append(path, s)
	}
	if len(path) < 4 {
		return found // a short walk is cheaper than caching it
	}
	// kept where the walk started, and at every 16th scope on the way, so
	// a walk from deeper stops there: scopes nested n deep, each naming
	// what the ones around it bind, keep n*n/16 entries, not n*n
	for k, s := range path {
		if k == 0 || k%16 == 15 {
			if s.owners == nil {
				s.owners = map[string]*unit{}
			}
			s.owners[name] = found
		}
	}
	return found
}

// blocksOf returns the blocks and for loops that declare a let, const or
// class of their own, as scopes. bodies are the scopes found so far, whose
// braces are no block.
func blocksOf(f *file, bodies []*unit) []*unit {
	body := make(map[int]bool, len(bodies))
	for _, s := range bodies {
		body[s.lo] = true
	}
	var out []*unit
	seen := map[int32]bool{}
	for i, t := range f.ts {
		if f.gone(i) {
			break
		}
		if t.k != kID || !blockDeclaration(f, i) {
			continue
		}
		e := f.encl[i]
		if e < 0 || seen[e] {
			continue
		}
		open := int(e)
		lo, hi := open+1, f.closing(open)
		switch {
		case f.ts[open].p("{") && !body[lo] && (block(f, open) || caseBlock(f, open)):
		case f.ts[open].p("(") && f.at(open-1).id("for") && i == lo && f.at(hi+1).p("{"):
			hi = f.closing(hi + 1) // the head's names are the loop's
		default:
			continue
		}
		seen[e] = true
		out = append(out, &unit{f: f, key: f.key, lo: lo, hi: hi, block: true})
	}
	return out
}

// blockDeclaration reports whether a let, const or class declaration
// starts at i.
func blockDeclaration(f *file, i int) bool {
	t, prev, next := f.ts[i], f.at(i-1), f.at(i+1)
	if prev.p(".") || prev.p("?.") {
		return false
	}
	switch t.v {
	case "let", "const":
		return next.k == kID && !next.id("in") && !next.id("of") || next.p("{") || next.p("[")
	case "class":
		return next.k == kID && !next.id("extends") && (prev.p("{") || prev.p(";") || prev.p("}") || prev.p(")") || prev.p(":"))
	}
	return false
}

// perCall reports whether names in u take their values from each call
// of a function: u is a function, or a block in one.
func (u *unit) perCall() bool {
	for s := u; s != nil; s = s.parent {
		if s.fn {
			return true
		}
		if !s.block {
			return false
		}
	}
	return false
}

// hoisted returns the scope a var declared in u belongs to: the nearest
// that is not a block.
func (u *unit) hoisted() *unit {
	s := u
	for s.block && s.parent != nil {
		s = s.parent
	}
	return s
}

// caseBlock reports whether the brace at open starts a block after a
// switch's case label: switch (x) { case 1: { ... } }.
func caseBlock(f *file, open int) bool {
	e := int(f.encl[open])
	if !f.at(open-1).p(":") || e < 1 || !f.ts[e].p("{") || !f.at(e-1).p(")") {
		return false
	}
	p := int(f.pair[e-1])
	return p > 0 && f.at(p-1).id("switch")
}
