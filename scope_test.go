package jsroutes

import (
	"slices"
	"testing"
)

// TestResolve_Destructuring reads a name destructured from an object bound
// once, and keeps the object known for its other readers - the shape an
// Angular SSR build gives environment settings.
func TestResolve_Destructuring(t *testing.T) {
	const env = `env.js: export const r={host:"https://h.example",remoteApiHost:"https://api.example.io",nested:{a:"/x"}};`
	for _, c := range []struct {
		name    string
		scripts []string
		want    []string
	}{
		{
			"a parameter's pattern with a default binds the function's own names",
			[]string{"a.js: var n=(a,...t)=>[a,...t].join(`/`);var r=`/api/labels`;class C{find(t){return axios.get(n(r,t))}retrieve({signal:n,...i}={}){return axios.get(r,{signal:n})}};const g=({signal:n}={})=>1;function h({signal:n,...i}={}){}"},
			[]string{"GET /api/labels", "GET /api/labels/{x}"},
		},
		{
			"a pattern assigned in a block is a write",
			[]string{"a.js: var n=\"/api\";if(x){({n}={n:\"/other\"})}fetch(n+\"/users/list\")"},
			nil,
		},
		{
			"a member destructured",
			[]string{"a.js: var Yu={remoteApiHost:\"https://api.example.io\"};var S=class{constructor(t){this.http=t}get(t){let{remoteApiHost:e}=Yu;return this.http.get(`${e}/api/articles/${t}`)}};"},
			[]string{"GET https://api.example.io/api/articles/{x}"},
		},
		{
			"destructuring leaves the object known to others",
			[]string{"a.js: var Yu={remoteApiHost:\"https://api.example.io\"};var P=class{constructor(t){this.http=t}find(t){return this.http.get(`${Yu.remoteApiHost}/api/profiles/${t}`)}};var A=class{constructor(t){this.http=t}del(t){let{remoteApiHost:e}=Yu;return this.http.delete(`${e}/api/articles/${t}`)}};"},
			[]string{"DELETE https://api.example.io/api/articles/{x}", "GET https://api.example.io/api/profiles/{x}"},
		},
		{
			"an imported object destructured",
			[]string{env, "b.js: import {r} from \"./env.js\";export class U{constructor(h){this.http=h}add(t){const {remoteApiHost:e, host}=r;return this.http.post(`${e}/api/users/${t}`)}}"},
			[]string{"POST https://api.example.io/api/users/{x}"},
		},
		{
			"a shorthand member",
			[]string{"a.js: const c={base:\"/api\"};function f(){const {base}=c;return fetch(base+\"/tags/list\")}"},
			[]string{"GET /api/tags/list"},
		},
		{
			"from a member path",
			[]string{"a.js: const c={api:{base:\"/api\"}};function f(){const {base:b}=c.api;return fetch(b+\"/tags/list\")}"},
			[]string{"GET /api/tags/list"},
		},
		// what is not known stays unknown
		{"a destructured name written again", []string{"a.js: const c={base:\"/api\"};function f(){let {base:b}=c;b=g();return fetch(b+\"/tags/list\")}"}, nil},
		{"a rest element gives the object away", []string{"a.js: const c={o:{base:\"/api\"}};const {...all}=c;all.o.base=g();function f(){return fetch(c.o.base+\"/tags/list\")}"}, nil},
		{"a nested object destructured may be changed", []string{"a.js: const c={o:{base:\"/api\"}};const {o}=c;o.base=g();function f(){return fetch(c.o.base+\"/tags/list\")}"}, nil},
		{"a nested pattern may hand out an inner object", []string{"a.js: const c={o:{i:{base:\"/api\"}}};const {o:{i}}=c;i.base=g();function f(){return fetch(c.o.i.base+\"/tags/list\")}"}, nil},
		{"a default is not the member", []string{"a.js: const c={};function f(){const {base:b=\"/v1\"}=c;return fetch(b+\"/tags/list\")}"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, c.scripts...); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_DestructuredInABlock reads a destructured var's source where
// its pattern is, though the var is hoisted out of the block.
func TestResolve_DestructuredInABlock(t *testing.T) {
	got, _ := run(t, `a.js: const obj={a:"https://wrong.example.com"}; function g(){ {const obj={a:"https://right.example.com"}; var {a:e}=obj;} return fetch(e+"/users/list") }`)
	if !slices.Equal(got, []string{"GET https://right.example.com/users/list"}) {
		t.Errorf("got %q", got)
	}
}
