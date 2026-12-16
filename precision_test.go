package jsroutes

import (
	"slices"
	"strings"
	"testing"
)

// TestResolve_Precision pins false routes a review found beside real ones.
func TestResolve_Precision(t *testing.T) {
	cases := []struct {
		name    string
		scripts []string
		want    []string
	}{
		// a client belongs to the scope that binds it, not to its whole file
		{"a parameter of a client's name", []string{`a.js: const api=axios.create({baseURL:"/api"});items.forEach(function(api){api.get("/users/list")})`}, nil},
		{"an arrow's parameter of a client's name", []string{`a.js: const api=axios.create({baseURL:"/api"});items.forEach(api=>api.get("/users/list"))`}, nil},
		{"two functions, each with a client of its own", []string{`a.js: function a(){const t=axios.create({baseURL:"/auth"});t.post("/login")}function b(){const t=axios.create({baseURL:"/billing"});t.get("/invoices")}`}, []string{"GET /billing/invoices", "POST /auth/login"}},
		{"a client in one module, a parameter of its name in another", []string{`a.js: x({1:(e,t,r)=>{function o(){const e=r.A.create({baseURL:"/api/v1"});e.get("/me/profile")}},2:(e,t,r)=>{function a(e){return{page:e.get("page/next")}}}})`}, []string{"GET /api/v1/me/profile"}},
		{"a client a nested function reads", []string{`a.js: const api=axios.create({baseURL:"/api"});function load(){return api.get("/users/list")}`}, []string{"GET /api/users/list"}},
		// unknown text inside a segment becomes {x}, and reading continues
		{"an unknown inside a segment", []string{"a.js: const API=`/api`;fetch(`${API}/users/${user.id}.json`)"}, []string{"GET /api/users/{x}.json"}},
		{"two unknowns in a segment, and more after", []string{"a.js: const API=`/api`;axios.delete(`${API}/users/${u.id}_${slot}/avatar`)"}, []string{"DELETE /api/users/{x}/avatar"}},
		{"a version written into a segment", []string{"a.js: const API=`/api`;fetch(`${API}/v${cfg.version}/users`)"}, []string{"GET /api/v{x}/users"}},
		{"a file name from an unknown under a CDN", []string{"a.js: const CDN=`https://cdn.x.test`;img.src=`${CDN}/${p.id}@2x.png`"}, nil},
		// a base followed by an unknown without a slash is not a route
		{"a base and a location's path", []string{`a.js: const B="/api";fetch(B+window.location.pathname)`}, nil},
		{"a base and a parameter", []string{`a.js: const API="/api";const url=p=>API+p;fetch(url(q))`}, nil},
		{"a base and a parameter a call gives", []string{`a.js: const API="/api";const url=p=>API+p;fetch(url("/users"))`}, []string{"GET /api/users"}},
		{"a base and a name not known", []string{`a.js: const B="/api/v1";const u=B+suffix;xhr.open(m,B+q)`}, nil},
		{"a base, a slash, a name not known", []string{`a.js: const B="/api/v1";fetch(B+"/"+q)`}, []string{"GET /api/v1/{x}"}},
		// GET only where the options cannot set another method
		{"a spread after the method", []string{`a.js: const API="/api";function request(path,options){return fetch(API+path,{method:"GET",headers:h,...options})}request("/users",{method:"POST"});request("/users/"+id,{method:"DELETE"})`}, []string{"DELETE /api/users/{x}", "POST /api/users"}},
		{"a spread after the method, of options that set none", []string{`a.js: const API="/api";function request(path,options){return fetch(API+path,{method:"PUT",...options})}request("/users",{headers:h})`}, []string{"PUT /api/users"}},
		{"a spread before the method", []string{`a.js: const API="/api";fetch(API+"/users",{...o,method:"POST"})`}, []string{"POST /api/users"}},
		{"options in a name", []string{`a.js: const API="/api";const options={method:"POST",body:b};fetch(API+"/users",options)`}, []string{"POST /api/users"}},
		{"options a call makes", []string{`a.js: const API="/api";fetch(API+"/users",buildInit("POST"))`}, []string{"/api/users"}},
		{"options chosen between", []string{`a.js: const API="/api";fetch(API+"/users",edit?{method:"PUT"}:{method:"POST"})`}, []string{"/api/users"}},
		{"no options at all", []string{`a.js: const API="/api";fetch(API+"/users")`}, []string{"GET /api/users"}},
		{"options that say no method", []string{`a.js: const API="/api";fetch(API+"/users",{headers:h,credentials:"include"})`}, []string{"GET /api/users"}},
		{"a config object spread", []string{`a.js: const B="/api";$.ajax({type:"GET",...extra,url:B+"/x/y"})`}, []string{"/api/x/y"}},
		// a method name on a collection, not a client
		{"a map's delete", []string{"a.js: const API=`/api`;const inflight=new Map;const url=`${API}/users/${id}`;inflight.delete(url)"}, []string{"/api/users/{x}"}},
		{"search params' delete", []string{`a.js: const P="/filters";const params=new URLSearchParams(location.search);params.delete(P+"/status")`}, []string{"/filters/status"}},
		{"a client's delete", []string{`a.js: const API="/api";axios.delete(API+"/users/"+id)`}, []string{"DELETE /api/users/{x}"}},
		// a client called directly: GET only where nothing says otherwise
		{"a client called with options in a name", []string{`a.js: const api=o.create({baseURL:"/api"});api("/users/"+id,opts)`}, []string{"/api/users/{x}"}},
		{"a client called with a method not known", []string{`a.js: const api=o.create({baseURL:"/api"});api("/users/"+id,{method:m})`}, []string{"/api/users/{x}"}},
		{"a client called with options spread", []string{`a.js: const api=o.create({baseURL:"/api"});api("/users/"+id,{...o})`}, []string{"/api/users/{x}"}},
		{"a client called, then told its verb", []string{`a.js: const useMyFetch=createFetch({baseUrl:"/api"});useMyFetch("posts").post(b)`}, []string{"POST /api/posts"}},
		{"a client called with nothing else", []string{`a.js: const api=o.create({baseURL:"/api"});api("/orders")`}, []string{"GET /api/orders"}},
		// a prefix is a client's base only if it is an address
		{"a storage prefix", []string{`a.js: const ls=createStorage({prefix:"app"});ls.get("token/value")`}, nil},
		{"a storage made and read at once", []string{`a.js: new SecureLS({prefix:"myapp"}).get("user/profile")`}, nil},
		{"a prefix that is an address", []string{`a.js: const a=ky.create({prefix:"/api/v1"});a.get("items")`}, []string{"GET /api/v1/items"}},
		// a request with no path goes to the base
		{"a client asked with no path", []string{`a.js: const users=wretch("/api/users");users.get().json();users.url("/"+id).delete()`}, []string{"DELETE /api/users/{x}", "GET /api/users"}},
		// a base overwritten with an unknown value
		{"a client's base written over", []string{`a.js: const http=axios.create({baseURL:"/api"});http.defaults.baseURL=cfg.url;http.get("/users/9")`}, nil},
		{"a global's base written over in another script", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: axios.defaults.baseURL=window.__CFG__.api;`, `c.js: axios.get("users/list")`}, nil},
		// placeholders
		{"a placeholder in double braces", []string{`a.js: const B="/static";i18n.init({backend:{loadPath:B+"/locales/{{lng}}/{{ns}}.json"}})`}, []string{"/static/locales/{x}/{x}.json"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, c.scripts...); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_NestedLiteral treats a literal in a nested call as standalone.
func TestResolve_NestedLiteral(t *testing.T) {
	_, res := run(t, `a.js: const API="/api";fetch(API+"/q?next="+encodeURIComponent("/users"));fetch(API+"/users")`)
	if slices.Contains(res.Fragments, "/users") {
		t.Errorf("fragments %q", res.Fragments)
	}
}

// TestResolve_BaseAskedIsNoFragment reports a requested base as a route.
func TestResolve_BaseAskedIsNoFragment(t *testing.T) {
	_, res := run(t, `a.js: const users=wretch("/api/users");users.get().json();users.url("/"+id).delete()`)
	if slices.Contains(res.Fragments, "/api/users") {
		t.Errorf("fragments %q", res.Fragments)
	}
}

// TestResolve_NoControlCharacters keeps unprintable text out of routes.
func TestResolve_NoControlCharacters(t *testing.T) {
	for _, src := range []string{
		`const B="https://evil.example\u001b[2K\rhttps://trusted.example";fetch(B+"/api/admin",{method:"DELETE"})`,
		`const B="https://a.example https:";fetch(B+"/api/x")`,
		`const B="https://a.example\u0085x";fetch(B+"/api/x")`,
		`const B="https://a.example\x7fx";fetch(B+"/api/x")`,
		"const B=\"https://a.ex\xffample\";fetch(B+\"/api/x\")",
		`const B="/api\u000b";fetch(B+"/x/y")`,
	} {
		res := Resolve(t.Context(), []Script{{URL: site + "a.js", Source: src}}, nil)
		for _, r := range res.Routes {
			if strings.ContainsFunc(r.Path, func(c rune) bool { return c < 0x20 || c == 0x7f || c == 0x85 || c == 0x2028 || c == 0xfffd }) {
				t.Errorf("%q: route %q", src, r.Path)
			}
		}
	}
}

// TestLex_Escapes decodes escapes as JavaScript does, never into a mark.
func TestLex_Escapes(t *testing.T) {
	for src, want := range map[string]string{
		`"a\fb"`:      "a\fb",
		`"a\vb"`:      "a\vb",
		`"a\bb"`:      "a\bb",
		`"a\0b"`:      "a�b",
		`"a\u0000b"`:  "a�b",
		`"a\x01b"`:    "a�b",
		"`a\\u0002b`": "a�b",
		`"a\qb"`:      "aqb",
	} {
		ts := lex(src, 10)
		if len(ts) != 1 || ts[0].k != kStr || ts[0].v != want {
			t.Errorf("%s: %+v, want %q", src, ts, want)
		}
	}
	if ts := lex("\"a\x00b\"", 10); len(ts) != 1 || strings.Contains(ts[0].v, unknown) {
		t.Errorf("a NUL written in a string: %q", ts[0].v)
	}
}

// TestResolve_FragmentsHoldNoMarks checks that what evaluation writes for
// what it cannot - the page's host, an unknown value - never reaches
// Fragments.
func TestResolve_FragmentsHoldNoMarks(t *testing.T) {
	for _, src := range []string{
		`a.js: const p=location.protocol==="https:"?"wss://":"ws://";new WebSocket(p+location.host+"/ws/chat")`,
		`a.js: const s=new WebSocket((location.protocol=="https:"?"wss":"ws")+"://"+window.location.host+"/socket")`,
	} {
		_, res := run(t, src)
		for _, f := range res.Fragments {
			if strings.ContainsFunc(f, func(r rune) bool { return r < 0x20 }) {
				t.Errorf("%s: fragment %q", src, f)
			}
		}
		if !slices.Contains(res.Fragments, "/ws/chat") && !slices.Contains(res.Fragments, "/socket") {
			t.Errorf("%s: fragments %q", src, res.Fragments)
		}
	}
}

// TestResolve_NotRequests leaves out what a request never sends: a value
// no statement uses, and a link to part of a document.
func TestResolve_NotRequests(t *testing.T) {
	for _, c := range []struct {
		name    string
		scripts []string
		want    []string
	}{
		{"a value no statement uses", []string{"a.js: var S=`application/x-tss-framed`;`${S}`;"}, nil},
		{"a documentation link", []string{"a.js: var it=\"https://github.com/o/r\";function f(r){r.url=it+`#cannot-parse-style-attribute`;throw r}"}, nil},
		{"a page's section", []string{"a.js: const B=\"/docs\";location.href=B+\"/guide#install\""}, nil},
		{"a request with a fragment is still sent", []string{"a.js: const B=\"/api\";fetch(B+\"/items/list#top\")"}, []string{"GET /api/items/list"}},
		{"a value returned is used", []string{"a.js: const B=\"/api\";export const f=()=>`${B}/users/list`"}, []string{"/api/users/list"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, c.scripts...); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_FragmentLinks drops a link to part of a document only where
// the code writes it to a member - an error's link to its documentation -
// keeping the base it starts with a base; a URL with a fragment that is
// sent, or kept in a list that is, stays a route.
func TestResolve_FragmentLinks(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []string
		fragment  string // a literal that must stay a fragment, not a path of its own
	}{
		{"a fragment URL sent", `const B="/api";const u=B+"/items/list#top";fetch(u)`, []string{"GET /api/items/list"}, "/api"},
		{"a fragment URL kept in a list that is sent", `const B="https://api.example.com";const E=[B+"/v1/users",B+"/v1/orders#recent"]; E.forEach(e=>fetch(e))`, []string{"https://api.example.com/v1/orders", "https://api.example.com/v1/users"}, ""},
		{"a documentation link written to an error", `const it="https://github.com/syntax-tree/hast-util-to-jsx-runtime";function f(r){r.url=it+"#cannot-parse-style-attribute";throw r}`, nil, "https://github.com/syntax-tree/hast-util-to-jsx-runtime"},
		{"a link built and kept", "const B=\"/api\";const u=`${B}/users/${id}#comments`;g(u)", []string{"/api/users/{x}"}, "/api"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, res := run(t, "a.js: "+c.src)
			if !slices.Equal(got, c.want) || c.fragment != "" && !slices.Contains(res.Fragments, c.fragment) {
				t.Errorf("got %q, want %q; fragments %q", got, c.want, res.Fragments)
			}
		})
	}
}
