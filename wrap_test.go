package jsroutes

import (
	"slices"
	"testing"
)

// TestResolve_SpreadOptions follows the caller's method through a wrapper
// that spreads its options into the request's - the shape of a Nuxt
// $fetch wrapper - and keeps a parameter's value from being a route of
// its own once the wrapper's calls built routes of it.
func TestResolve_SpreadOptions(t *testing.T) {
	const wrapper = "w.js: const $=\"https://api.example.io/api\";export function q(a,s){const r=a.startsWith(\"/\")?a:`/${a}`,c=`${$}${r}`;return $fetch(c,{...s,async onRequest(e){}})}"
	for _, c := range []struct {
		name    string
		scripts []string
		want    []string
	}{
		{
			"the method the caller passes",
			[]string{wrapper, "a.js: import {q} from \"./w.js\";q(`/articles/${x}/comments`,{method:\"POST\",body:{}})"},
			[]string{"POST https://api.example.io/api/articles/{x}/comments"},
		},
		{
			"a choice of methods sends each",
			[]string{wrapper, "a.js: import {q} from \"./w.js\";q(`/profiles/${r}/follow`,{method:e?\"DELETE\":\"POST\"})"},
			[]string{"DELETE https://api.example.io/api/profiles/{x}/follow", "POST https://api.example.io/api/profiles/{x}/follow"},
		},
		{
			"options with no method",
			[]string{wrapper, "a.js: import {q} from \"./w.js\";q(u?\"/articles/feed\":\"/articles\",{query:d})"},
			[]string{"GET https://api.example.io/api/articles", "GET https://api.example.io/api/articles/feed"},
		},
		{
			"no options",
			[]string{wrapper, "a.js: import {q} from \"./w.js\";q(\"/tags\")"},
			[]string{"GET https://api.example.io/api/tags"},
		},
		{
			"a method written after the spread wins",
			[]string{"a.js: function q(a,s){return fetch(\"/api\"+a,{...s,method:\"PUT\"})}q(\"/users/me\",{method:\"POST\"})"},
			[]string{"PUT /api/users/me"},
		},
		{
			"options of unknown content",
			[]string{"a.js: function q(a,s){return fetch(\"/api\"+a,{...s})}q(\"/users/me\",o)"},
			[]string{"/api/users/me"},
		},
		{
			"a value of the parameters is no route of its own",
			[]string{"a.js: const B=\"/api\";function q(a){const c=`${B}/${a}`;return fetch(c)}q(\"tags\")"},
			[]string{"GET /api/tags"},
		},
		{
			"a value of no parameter is still one",
			[]string{"a.js: const B=\"/api\";function q(a){const k=`${B}/static/list`;fetch(B+\"/\"+a);return k}q(\"tags\");export {q}"},
			[]string{"/api/static/list", "GET /api/tags"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, c.scripts...); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_GroupedRequestKeepsItsBase keeps a request inside a group -
// (await fetch(base + path)).json() in a SvelteKit build - read as itself,
// so that its base stays a fragment and is not printed as a path.
func TestResolve_GroupedRequestKeepsItsBase(t *testing.T) {
	got, res := run(t, "a.js: var g=`/api/skbase`;async function _({method:e,path:t,data:n}){let r={method:e,headers:{}};return (await fetch(`${g}/${t}`,r)).json()}var v=e=>_({method:`GET`,path:e});v(`articles`)")
	if !slices.Equal(got, []string{"GET /api/skbase/articles"}) || !slices.Contains(res.Fragments, "/api/skbase") {
		t.Errorf("got %q, fragments %q", got, res.Fragments)
	}
}

// TestResolve_SpreadOptionsInOrder reads a spread options object member by
// member, as the request sees it: the last that sets the method is sent;
// a method written in shorthand is its name's value; an unknown part
// leaves the method unknown until a later part sets it; a choice of two
// objects gives what each would; undefined, null or void 0 sends GET.
func TestResolve_SpreadOptionsInOrder(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"a shorthand method after the spread", `const B="/api";function req(method,u,s){return fetch(B+u,{...s,method})} req("POST","/users/list"); req("DELETE","/tags/list",{headers:{}})`, []string{"DELETE /api/tags/list", "POST /api/users/list"}},
		{"a shorthand local method after the spread", `const B="/api";function req(u,s){const method="PATCH";return fetch(B+u,{...s,method})} req("/users/list",{method:"POST"})`, []string{"PATCH /api/users/list"}},
		{"a shorthand method before the spread", `const B="/api";function req(u,s,method="PUT"){return fetch(B+u,{method,...s})} req("/users/list")`, []string{"PUT /api/users/list"}},
		{"a method before the spread, options unknown", `function q(a,s){return fetch("/api"+a,{method:"POST",...s})} const o={method:"GET"}; q("/users/c",o)`, []string{"/api/users/c"}},
		{"a method before the spread, options of a global", `function q(a,s){return fetch("/api"+a,{method:"POST",...s})} q("/users/c",o)`, []string{"/api/users/c"}},
		{"a method before the spread, options setting none", `function q(a,s){return fetch("/api"+a,{method:"POST",...s})} q("/users/c",{headers:{}})`, []string{"POST /api/users/c"}},
		{"a method before the spread, options setting one", `function q(a,s){return fetch("/api"+a,{method:"POST",...s})} q("/users/c",{method:"PUT"})`, []string{"PUT /api/users/c"}},
		{"a known object spread before", `const D={method:"POST"}; function q(a,s){return fetch("/api"+a,{...D,...s})} q("/users/me",{headers:{}})`, []string{"POST /api/users/me"}},
		{"a known object spread after", `const O={method:"DELETE"}; function q(a,s){return fetch("/api"+a,{...s,...O})} q("/users/me",{method:"POST"})`, []string{"DELETE /api/users/me"}},
		{"a known object setting no method", `const O={cache:"no-store"}; function q(a,s){return fetch("/api"+a,{...s,...O})} q("/users/me",{method:"POST"})`, []string{"POST /api/users/me"}},
		{"a choice of two objects", `function r(a,n){return fetch("/api"+a,{...n,...(n&&n.json?{method:"POST"}:{})})} r("/users/list",{json:1})`, []string{"GET /api/users/list", "POST /api/users/list"}},
		{"a choice after an unknown spread", `function r(a,n){return fetch("/api"+a,{...n,...X,...(c?{method:"POST"}:{})})} r("/users/list",{})`, []string{"/api/users/list"}},
		{"an unknown spread after", `function q(a,s){return fetch("/api"+a,{...s,...X})} q("/users/me",{method:"POST"})`, []string{"/api/users/me"}},
		{"a method written after an unknown spread", `function q(a,s){return fetch("/api"+a,{...s,...X,method:"PATCH"})} q("/users/me",{method:"POST"})`, []string{"PATCH /api/users/me"}},
		{"a method or undefined", `function req(a,s){return fetch("/api"+a,{...s,headers:{}})} req("/a/list",{method:c?"PUT":undefined})`, []string{"GET /api/a/list", "PUT /api/a/list"}},
		{"a method or null", `function req(a,s){return fetch("/api"+a,{...s,headers:{}})} req("/a/list",{method:c?"PUT":null})`, []string{"GET /api/a/list", "PUT /api/a/list"}},
		{"a method or void 0", `function req(a,s){return fetch("/api"+a,{...s,headers:{}})} req("/a/list",{method:c?"PUT":void 0})`, []string{"GET /api/a/list", "PUT /api/a/list"}},
		{"a method or an unknown value", `function req(a,s){return fetch("/api"+a,{...s,headers:{}})} req("/a/list",{method:c?"PUT":m})`, []string{"/api/a/list"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, "a.js: "+c.src); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_WhatAFilledRequestSends treats as a piece of a wrapper's
// routes only what its request sends - its address and the names that
// reads - and keeps a URL it builds beside the request, returned or opened,
// as it would be anywhere; and takes a body that destructures an object's
// url as the function reading it.
func TestResolve_WhatAFilledRequestSends(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"a URL returned beside the request", "const B=\"/api\";function api(path,id){fetch(B+path); const u=`${B}/users/${id}/avatar`; return u} api(\"/tags\",1)", []string{"/api/users/{x}/avatar", "GET /api/tags"}},
		{"a URL opened beside the request", "const B=\"/api\";function q(a,id){const c=`${B}${a}`;window.open(`${B}/export/${id}`);return fetch(c)} q(\"/tags\",3)", []string{"/api/export/{x}", "GET /api/tags"}},
		{"a value the request reads through two names", "const B=\"/api\";function q(a){const r=a.startsWith(\"/\")?a:`/${a}`,c=`${B}${r}`;return fetch(c)} q(\"/tags\")", []string{"GET /api/tags"}},
		{"an object's url destructured in the body", `const B="/api";function f(cfg){const {url:u,method:m}=cfg;return fetch(B+u,{method:m})} f({url:"/users/list",method:"POST"})`, []string{"POST /api/users/list"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, "a.js: "+c.src); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_PrefixedURL leaves out an object's url handed to a function
// that puts a base in front of it before it sends it - on the object, on
// a copy, in a function nested in it - rather than print the url without
// the base; and keeps it where the function sends the url as it was given
// or only adds to its end.
func TestResolve_PrefixedURL(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"written on the object", `const K="/api/v3";function Y(e){const t=new XMLHttpRequest;e.url=K+e.url;t.open(e.method,e.url);t.send()} Y({url:"/series/import",method:"POST"})`, nil},
		{"written on a copy", `const K="/api/v3";function Y(e){const a={...e};a.url=K+a.url;return fetch(a.url,{method:a.method})} Y({url:"/series/import",method:"POST"})`, nil},
		{"written by a nested function", `const K="/api/v3";function Y(e){const a={...e};(function(x){x.url=K+x.url})(a);return $.ajax(a)} Y({url:"/series/import",method:"POST"})`, nil},
		{"a base read at run time", "const K=window.R.apiRoot;function Y(e){const a={...e};(function(x){x.url=K+x.url})(a);return $.ajax({xhr:1,...a})} Y({url:`/series/${id}`,method:\"PUT\"})", nil},
		{"written as a template", "const K=\"/api/v3\";function Y(e){e.url=`${K}${e.url}`;return fetch(e.url,{method:e.method})} Y({url:\"/series/import\",method:\"POST\"})", nil},
		{"text in front, in a template", "function Y(e){e.url=`/api/v3${e.url}`;return fetch(e.url,{method:e.method})} Y({url:\"/series/import\",method:\"POST\"})", nil},
		{"a path written", `const K="/api/v3";function Y(o){o.path=K+o.path;return fetch(o.path,{method:o.method})} Y({path:"/series/import",method:"PUT"})`, nil},
		{"a path written on a copy", `const K="/api/v3";function Y(o){const a={...o};a.path=K+a.path;return fetch(a.path,{method:a.method})} Y({path:"/series/import",method:"PUT"})`, nil},
		{"a nested function called at once with the copy", `const K="/api/v3";function Y(e){const a={...e};(function(x){x.url=K+x.url}(a));return $.ajax(a)} Y({url:"/series/import",method:"POST"})`, nil},
		{"a nested function called at once reads it with a base", `const K="/api/v3";function Y(e){return (function(x){return fetch(K+x.url,{method:x.method})})(e)} Y({url:"/series/import",method:"POST"})`, nil},
		{"a copy read with a base in front", `const K="/api/v3";function Y(e){const a={...e};return fetch(K+a.url,{method:a.method})} Y({url:"/series/import",method:"POST"})`, nil},
		// near misses: the url is sent as it was given, or only added to
		{"a copy sent as it was", `function Y(e){const a={...e};return fetch(a.url,{method:a.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"a copy added to", `function Y(e){const a={...e};return fetch(a.url+"?v=1",{method:a.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"appended", `function Y(e){e.url=e.url+"?v=1";return fetch(e.url,{method:e.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"appended with +=", `function Y(e){e.url+="?v=1";return fetch(e.url,{method:e.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"appended in a template", "function Y(e){e.url=`${e.url}?v=1`;return fetch(e.url,{method:e.method})} Y({url:\"/series/import\",method:\"POST\"})", []string{"POST /series/import"}},
		{"another member written", `const K="/api/v3";function Y(o){o.path=K+o.path;return fetch(o.url,{method:o.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"another object written", `const K="/api/v3";function Y(e){const b={url:"/x"};b.url=K+b.url;return fetch(e.url,{method:e.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"a copy of something else read with a base", `const K="/api/v3",d={url:"/d"};function Y(e){const a={...d};fetch(K+a.url);return $.ajax(e)} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"a nested function's own parameter written", `const K="/api/v3";function Y(e){(function(e){e.url=K+e.url})(o);return fetch(e.url,{method:e.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"a member of another object written", `const K="/api/v3",o={e:{}};function Y(e){o.e.url=K+e.url;return fetch(e.url,{method:e.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"another function puts a base in front", `const K="/api/v3";function Z(o){o.url=K+o.url;return fetch(o.url)} function Y(e){const a={...e};return fetch(a.url,{method:a.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"a local object written, the object not sent", `const K="/api";function Y(e){const b={url:"/local"};b.url=K+b.url;log(b)} Y({url:"/items/search",method:"POST"})`, []string{"POST /items/search"}},
		{"a copy of another parameter written", `const K="/api";function Y(e,o){const c={...o};c.url=K+c.url;log(c,e)} Y({url:"/items/search",method:"POST"},q)`, []string{"POST /items/search"}},
		{"a module-level object written", `const K="/api",m={url:"/m"};function Y(e){m.url=K+m.url;log(e)} Y({url:"/items/search",method:"POST"})`, []string{"POST /items/search"}},
		{"a nested function's own local written", `const K="/api";function Y(e){(function(){const b={url:"/n"};b.url=K+b.url;log(b)})();log(e)} Y({url:"/items/search",method:"POST"})`, []string{"POST /items/search"}},
		{"a nested function called with something else", `const K="/api";function Y(e){(function(x){x.url=K+x.url})(z);log(e)} Y({url:"/items/search",method:"POST"})`, []string{"POST /items/search"}},
		{"a function the scripts do not define", `foo({url:"/series/import",method:"POST"})`, []string{"POST /series/import"}},
		{"the parameter read with its base", `const K="/api/v3";function Y(e){return fetch(K+e.url,{method:e.method})} Y({url:"/series/import",method:"POST"})`, []string{"POST /api/v3/series/import"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, "a.js: "+c.src); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
