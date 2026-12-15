package jsroutes

import "strings"

// Some client libraries describe requests in shapes of their own rather
// than calling a client with an address: an API definition whose
// endpoints return paths (RTK Query), a client whose procedures are
// reached as member chains (tRPC), a GraphQL client given its endpoint.
// Each is read by the option keys and property names its documentation
// defines, which minifiers keep.

// procedures are the calls that send a tRPC procedure, and their method.
var procedures = map[string]string{
	"query": "GET", "useQuery": "GET", "useSuspenseQuery": "GET", "useInfiniteQuery": "GET", "subscribe": "GET",
	"mutate": "POST", "useMutation": "POST",
}

// endpointKinds are the builder calls that define an RTK Query endpoint.
var endpointKinds = map[string]bool{"query": true, "mutation": true, "infiniteQuery": true}

// apis reads the API definitions of every file: first those that set a
// base, then those that extend one defined elsewhere.
func (sc *scan) apis(files []*file) {
	defs := map[string][]string{}  // an API definition's base, by the key of the name it is bound to
	procs := map[string][]string{} // a procedure client's address, likewise
	for _, f := range files {
		for i := range f.ts {
			if sc.r.over() {
				return
			}
			switch t := f.ts[i]; {
			case t.id("baseQuery") && f.at(i+1).p(":"):
				sc.definition(f, i, defs)
			case t.id("links") && f.at(i+1).p(":") && f.at(i+2).p("["):
				sc.procedureClient(f, i, procs)
			case t.id("new"):
				sc.graphql(f, i)
			}
		}
	}
	for _, f := range files {
		for i := range f.ts {
			switch t := f.ts[i]; {
			case t.id("injectEndpoints") && f.at(i-1).p(".") && f.at(i+1).p("(") && f.at(i+2).p("{"):
				if f.at(i-2).k == kID && !f.at(i-3).p(".") && !f.at(i-3).p("?.") {
					key := sc.r.receiver(f.unitAt(i), []string{f.at(i - 2).v}, i-2)
					if base := defs[key]; base != nil {
						sc.endpoints(f, i+2, base)
					}
				}
			case len(procs) > 0 && t.k == kID && !f.at(i-1).p(".") && !f.at(i-1).p("?."):
				sc.procedure(f, i, procs)
			}
		}
	}
}

// definition reads an API definition at its baseQuery key: the base its
// base query is given, and the endpoints beside it. The name the
// definition is bound to keeps the base for endpoints injected later.
func (sc *scan) definition(f *file, i int, defs map[string][]string) {
	obj := int(f.encl[i])
	if obj < 0 || !f.ts[obj].p("{") {
		return
	}
	u := f.unitAt(i)
	open := calleeEnd(f, i+2) // the base query's maker: fetchBaseQuery, or what a bundle calls it
	if !f.at(open).p("(") || !f.at(open+1).p("{") {
		return
	}
	base, _, _ := sc.r.objectBase(u, f, open+1)
	if base == nil {
		return
	}
	if lo, _ := keyValue(f, open+1, "baseUrl"); lo >= 0 {
		sc.piece(f, lo)
	}
	sc.endpoints(f, obj, base)
	call := obj - 1
	if !f.at(call).p("(") {
		return
	}
	// createApi({...}).enhanceEndpoints({...}).injectEndpoints({endpoints})
	for j := f.closing(call) + 1; f.at(j).p(".") && f.at(j+1).k == kID && f.at(j+2).p("("); j = f.closing(j+2) + 1 {
		if f.at(j+1).id("injectEndpoints") && f.at(j+3).p("{") {
			sc.endpoints(f, j+3, base)
		}
	}
	// X = createApi({...}) ...: X carries the base for endpoints injected later
	start := calleeStart(f, call-1)
	if f.at(start-1).p("=") && f.at(start-2).k == kID && !f.at(start-3).p(".") {
		key := sc.r.receiver(u, []string{f.at(start - 2).v}, start-2)
		defs[key] = base
	}
}

// calleeEnd is where the callee starting at j ends: after a name or a
// member path, or a bundle's (0, x.y) form.
func calleeEnd(f *file, j int) int {
	if f.at(j).p("(") && f.at(j+1).is(kNum, "0") && f.at(j+2).p(",") {
		return f.closing(j) + 1
	}
	for j < len(f.ts) && (f.at(j).k == kID || f.at(j).p(".")) {
		j++
	}
	return j
}

// calleeStart is where the callee ending at j begins: the first name of a
// member path, or the opening of a bundle's (0, x.y) form.
func calleeStart(f *file, j int) int {
	if f.at(j).p(")") && f.pair[j] >= 0 {
		return int(f.pair[j])
	}
	for f.at(j).k == kID && (f.at(j-1).p(".") && f.at(j-2).k == kID) {
		j -= 2
	}
	return j
}

// endpoints reads the endpoints of the definition object at obj: each
// builder.query({query: fn}) or builder.mutation({query: fn}), where fn
// returns the path, or {url, method}, joined to base.
func (sc *scan) endpoints(f *file, obj int, base []string) {
	end := f.closing(obj)
	for j := obj + 1; j < end; j = exprEnd2(f, j, end) + 1 {
		if !f.at(j).id("endpoints") || !f.at(j+1).p(":") {
			continue
		}
		stop := exprEnd2(f, j+2, end)
		for k := j + 2; k < stop; k++ {
			if f.ts[k].k == kID && endpointKinds[f.ts[k].v] && f.at(k-1).p(".") && f.at(k+1).p("(") && f.at(k+2).p("{") {
				sc.endpoint(f, k+2, base)
			}
		}
	}
}

// endpoint reads one endpoint's options at open: what its query function
// returns, joined to base. A query with no method is a GET.
func (sc *scan) endpoint(f *file, open int, base []string) {
	end := f.closing(open)
	for j := open + 1; j < end; j = exprEnd2(f, j, end) + 1 {
		if !f.at(j).id("query") || !f.at(j+1).p(":") {
			continue
		}
		lo, hi := returned(f, j+2, exprEnd2(f, j+2, end))
		if lo < 0 {
			return
		}
		method, query, body := "GET", []string(nil), []string(nil)
		if f.at(lo).p("{") && f.closing(lo) == hi-1 {
			// {url, method, body, params}
			if m := keyedMethod(f, lo); m != "" {
				method = m
			}
			query, body = options(f, lo, method)
			lo, hi = keyValue(f, lo, "url")
			if lo < 0 {
				return
			}
		}
		vals := sc.r.expression(f.unitAt(lo), f, lo, hi, lo, 0)
		vals, _ = joinBase(base, vals)
		for _, v := range vals {
			if p := shape(v); p != "" {
				if e := sc.add(f, p, method); e != nil {
					e.sent = true
					e.query = e.query.add(query)
					e.body = e.body.add(body)
				}
			}
		}
		sc.piece(f, lo)
		return
	}
}

// returned is the expression a function at lo..hi returns: an arrow's
// body, parenthesised or not, or the value of a block's first return.
// -1 where it is no function of that form.
func returned(f *file, lo, hi int) (int, int) {
	arrow := -1
	for k := lo; k < hi; k++ {
		if f.ts[k].p("=>") {
			arrow = k
			break
		}
		if f.ts[k].p("(") || f.ts[k].p("{") || f.ts[k].p("[") {
			k = f.closing(k)
		}
	}
	if arrow < 0 {
		return -1, -1
	}
	body := arrow + 1
	switch {
	case f.at(body).p("(") && f.closing(body) == hi-1:
		return body + 1, hi - 1
	case f.at(body).p("{"):
		blockEnd := f.closing(body)
		for k := body + 1; k < blockEnd; k++ {
			if f.ts[k].id("return") && int(f.encl[k]) == body {
				return k + 1, exprEnd2(f, k+1, blockEnd)
			}
		}
		return -1, -1
	}
	return body, hi
}

// keyValue is the span of key's value in the object at open, or -1.
func keyValue(f *file, open int, key string) (int, int) {
	end := f.closing(open)
	for j := open + 1; j < end; j = exprEnd2(f, j, end) + 1 {
		if (f.at(j).id(key) || f.at(j).is(kStr, key)) && f.at(j+1).p(":") {
			return j + 2, exprEnd2(f, j+2, end)
		}
	}
	return -1, -1
}

// procedureClient reads a procedure client made by X = F({links: [...]}):
// the addresses its links are given, kept by the key of X.
func (sc *scan) procedureClient(f *file, i int, procs map[string][]string) {
	obj := int(f.encl[i])
	if obj < 1 || !f.ts[obj].p("{") || !f.at(obj-1).p("(") || f.at(obj-2).k != kID {
		return
	}
	call := obj - 1
	if !f.at(call-2).p("=") || f.at(call-3).k != kID {
		return
	}
	links := i + 2
	end := f.closing(links)
	u := f.unitAt(i)
	var urls []string
	for k := links + 1; k < end; k++ {
		if f.ts[k].id("url") && f.at(k+1).p(":") && f.ts[int(f.encl[k])].p("{") {
			stop := exprEnd2(f, k+2, end)
			urls = append(urls, sc.r.expression(u, f, k+2, stop, k, 0)...)
			sc.piece(f, k+2)
			sc.filled[f][k+2] = true // the client's address, not a route of its own
		}
	}
	if len(urls) > 0 {
		key := sc.r.receiver(u, []string{f.at(call - 3).v}, call-3)
		procs[key] = capped(append(procs[key], urls...))
	}
}

// procedure reads a procedure call at i: client.a.b.query(...) is the
// procedure a.b at the client's address.
func (sc *scan) procedure(f *file, i int, procs map[string][]string) {
	names, j := memberPath(f, i)
	if len(names) < 3 || !f.at(j).p("(") || procedures[names[len(names)-1]] == "" {
		return
	}
	base := procs[sc.r.receiver(f.unitAt(i), names[:1], i)]
	if base == nil {
		return
	}
	vals, _ := joinBase(base, []string{strings.Join(names[1:len(names)-1], ".")})
	for _, v := range vals {
		if p := shape(v); p != "" {
			if e := sc.add(f, p, procedures[names[len(names)-1]]); e != nil {
				e.sent = true
			}
		}
	}
}

// graphql reads new X({uri}), new X({url}) or new X(url) given a GraphQL
// endpoint - an address whose last segment is graphql - as a POST route,
// the method GraphQL over HTTP sends queries with.
func (sc *scan) graphql(f *file, i int) {
	k := i + 1
	for f.at(k).k == kID && (f.at(k+1).p(".") && f.at(k+2).k == kID) {
		k += 2
	}
	if f.at(k).k != kID || !f.at(k+1).p("(") {
		return
	}
	open := k + 1
	end := f.closing(open)
	lo, hi := open+1, exprEnd2(f, open+1, end)
	if f.at(lo).p("{") {
		if lo, hi = keyValue(f, open+1, "uri"); lo < 0 {
			lo, hi = keyValue(f, open+1, "url")
		}
		if lo < 0 {
			return
		}
	}
	for _, v := range sc.r.expression(f.unitAt(lo), f, lo, hi, lo, 0) {
		p := shape(v)
		if p == "" || !strings.HasSuffix(strings.TrimSuffix(p, "/"), "/graphql") {
			continue
		}
		if e := sc.add(f, p, "POST"); e != nil {
			e.sent = true
		}
	}
}

// piece counts the literal at i, where it is one, as a piece of the
// routes just read rather than a path of its own.
func (sc *scan) piece(f *file, i int) {
	if s, ok := literalKey(f.at(i)); ok && exprEnd2(f, i, len(f.ts)) == i+1 {
		sc.standalone[s]--
		sc.consumed[s]++
	}
}
