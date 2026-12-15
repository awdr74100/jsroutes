package jsroutes

import (
	"regexp"
	"slices"
	"strings"
)

// Request parameters are read where the code writes their names: in the
// URL's query; in a client's options (params, query, searchParams); in
// the body (body, data, json, as an object literal or the argument of
// JSON.stringify); or in the data argument after the URL in a client's
// post, put and patch. Only names written out are read: an object built
// elsewhere, or spread, contributes only the keys it shows.

// maxParams limits the parameter names kept for one route.
const maxParams = 64

var paramName = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$.\-\[\]]{0,63}$`)

// queryKeys, bodyKeys and configKeys are keys of a request's options.
var (
	queryKeys  = map[string]bool{"params": true, "query": true, "searchParams": true}
	bodyKeys   = map[string]bool{"body": true, "data": true, "json": true}
	configKeys = map[string]bool{
		"params": true, "query": true, "searchParams": true, "body": true, "data": true, "json": true,
		"headers": true, "method": true, "timeout": true, "signal": true, "baseURL": true, "baseUrl": true,
		"prefix": true, "prefixUrl": true, "responseType": true, "withCredentials": true, "credentials": true,
		"mode": true, "cache": true, "url": true, "type": true, "dataType": true, "contentType": true,
		// fetch, and what frameworks add to it
		"redirect": true, "keepalive": true, "integrity": true, "referrer": true, "referrerPolicy": true,
		"priority": true, "next": true, "window": true, "duplex": true,
		// axios
		"cancelToken": true, "auth": true, "maxRedirects": true, "validateStatus": true,
		"onUploadProgress": true, "onDownloadProgress": true, "transformRequest": true,
		"transformResponse": true, "paramsSerializer": true, "decompress": true, "proxy": true, "adapter": true,
		// ky
		"retry": true, "hooks": true, "throwHttpErrors": true,
	}
	// paramsParts are the members of openapi-fetch's params, of which
	// only query is the query.
	paramsParts = map[string]bool{"query": true, "path": true, "header": true, "cookie": true}
	// bodyFirst are the methods whose argument after the URL is the body.
	bodyFirst = map[string]bool{"post": true, "put": true, "patch": true, "POST": true, "PUT": true, "PATCH": true}
)

// queryNames returns the parameter names in a URL's query: ?q=…&page=….
func queryNames(v string) []string {
	_, q, ok := strings.Cut(v, "?")
	if !ok {
		return nil
	}
	q, _, _ = strings.Cut(q, "#")
	var out []string
	for pair := range strings.SplitSeq(q, "&") {
		name, _, _ := strings.Cut(pair, "=")
		if paramName.MatchString(name) {
			out = append(out, name)
		}
	}
	return out
}

// params returns the query and body parameter names written by the call
// whose address is at i..end.
func params(f *file, i, end int, method string) (query, body []string) {
	if e := int(f.encl[i]); e >= 0 && f.ts[e].p("{") && f.at(i-1).p(":") {
		// {url: ..., data: ..., params: ...}: this object holds the options
		return options(f, e, method)
	}
	if !f.at(end).p(",") {
		return nil, nil
	}
	second := end + 1
	callee := f.at(i - 2)
	if f.at(i-1).p("(") && (callee.id("fetch") || callee.id("$fetch")) {
		return options(f, second, method) // fetch(url, init): never data
	}
	if f.at(i-1).p("(") && callee.k == kID && f.at(i-3).p(".") && bodyFirst[callee.v] && !allOptions(f, second) {
		// client.post(path, data, config); client.post(path, options) is read
		// as options below
		body = objectKeys(f, valueAt(f, second))
		if third := exprEnd2(f, second, len(f.ts)); f.at(third).p(",") {
			q, _ := options(f, third+1, method)
			query = q
		}
		return query, body
	}
	if !f.at(second).p("{") {
		return nil, nil
	}
	if keys := objectKeys(f, second); len(keys) > 0 && !slices.ContainsFunc(keys, func(k string) bool { return configKeys[k] }) {
		// an object that is not a client's options is the request data:
		// $.get(path, {q}) sends q
		if method == "GET" || method == "HEAD" || method == "" {
			return keys, nil
		}
		return nil, keys
	}
	return options(f, second, method)
}

// allOptions reports whether the object at open is a client's options:
// every key it has is an options key.
func allOptions(f *file, open int) bool {
	keys := objectKeys(f, open)
	return len(keys) > 0 && !slices.ContainsFunc(keys, func(k string) bool { return !configKeys[k] })
}

// options returns the parameter names an options object at open sets.
func options(f *file, open int, method string) (query, body []string) {
	if !f.at(open).p("{") {
		return nil, nil
	}
	k := objKey{open, "options " + method}
	if v, ok := f.read[k]; ok {
		p := v.([2][]string)
		return p[0], p[1]
	}
	query, body = readOptions(f, open, method)
	f.remember(k, [2][]string{query, body})
	return query, body
}

func readOptions(f *file, open int, method string) (query, body []string) {
	obj := f.closing(open)
	for j := open + 1; j < obj; j = exprEnd2(f, j, obj) + 1 {
		key := f.at(j)
		if key.k != kID && key.k != kStr || !f.at(j+1).p(":") {
			continue
		}
		keys := objectKeys(f, valueAt(f, j+2))
		switch {
		case key.v == "params" && len(keys) > 0 && !slices.ContainsFunc(keys, func(k string) bool { return !paramsParts[k] }):
			// openapi-fetch: {params: {path: {id}, query: {limit}}}
			if lo, _ := keyValue(f, j+2, "query"); lo >= 0 {
				query = append(query, objectKeys(f, valueAt(f, lo))...)
			}
		case queryKeys[key.v]:
			query = append(query, keys...)
		case bodyKeys[key.v] && (method == "GET" || method == "HEAD"):
			query = append(query, keys...) // a GET sends its data in the query
		case bodyKeys[key.v]:
			body = append(body, keys...)
		}
	}
	return query, body
}

// valueAt returns where the object a value writes starts: the value
// itself, or the argument of JSON.stringify(...) or
// new URLSearchParams(...).
func valueAt(f *file, j int) int {
	switch {
	case f.at(j).id("JSON") && f.at(j+1).p(".") && f.at(j+2).id("stringify") && f.at(j+3).p("("):
		return j + 4
	case f.at(j).id("new") && f.at(j+1).id("URLSearchParams") && f.at(j+2).p("("):
		return j + 3
	}
	return j
}

// objectKeys returns the member names of the object literal at open.
func objectKeys(f *file, open int) []string {
	if !f.at(open).p("{") {
		return nil
	}
	obj := f.closing(open)
	var out []string
	for j := open + 1; j < obj && len(out) < maxParams; j = exprEnd2(f, j, obj) + 1 {
		key, next := f.at(j), f.at(j+1)
		if (key.k == kID || key.k == kStr) && (next.p(":") || next.p(",") || next.p("}") || next.p("(")) &&
			int(f.encl[j]) == open && paramName.MatchString(key.v) {
			out = append(out, key.v)
		}
	}
	return out
}

// names is a set of parameter names; sorted returns them in a fixed order.
type names map[string]bool

func (n names) add(vals []string) names {
	for _, v := range vals {
		if n == nil {
			n = names{}
		}
		if len(n) < maxParams {
			n[v] = true
		}
	}
	return n
}

func (n names) sorted() []string {
	if len(n) == 0 {
		return nil
	}
	out := make([]string, 0, len(n))
	for k := range n {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
