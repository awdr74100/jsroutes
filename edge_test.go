package jsroutes

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestResolve_EdgeCases pins edge cases: rebinding, scopes, fragments.
func TestResolve_EdgeCases(t *testing.T) {
	cases := []struct {
		name    string
		scripts []string
		want    []string
	}{
		// a member path that escapes or is aliased
		{"a member given to Object.assign", []string{`a.js: const c={a:{b:"/api"}};Object.assign(c.a,{b:"/v2"});fetch(c.a.b+"/x/y")`}, nil},
		{"a member bound to another name", []string{`a.js: const c={a:{b:"/api"}};const d=c.a;d.b="/v2";fetch(c.a.b+"/x/y")`}, nil},
		{"an imported member given away", []string{`a.js: export const c={a:{b:"/api"}};`, `b.js: import{c}from"./a.js";Object.assign(c.a,{b:"/v2"});fetch(c.a.b+"/users")`}, nil},
		{"an export bound to a member, changed by an importer", []string{`a.js: const o={inner:{b:"/api"}};export const c=o.inner;fetch(o.inner.b+"/x/y")`, `b.js: import{c}from"./a.js";c.b="/v2"`}, nil},
		{"a member read and not given away", []string{`a.js: const c={a:{b:"/api"}};g(c.a.b);fetch(c.a.b+"/x/y")`}, []string{"GET /api/x/y"}},
		{"an object compared", []string{`a.js: const c={b:"/api"};if(c!==null)fetch(c.b+"/x/y")`}, []string{"GET /api/x/y"}},
		{"an imported object's string given away", []string{`a.js: export const c={b:"/api"};`, `b.js: import{c}from"./a.js";g(c.b);fetch(c.b+"/users")`}, []string{"GET /api/users"}},
		{"an object's array given away", []string{`a.js: const c={b:"/api",l:[]};c.l.push(1);g(c.l);fetch(c.b+"/x/y")`}, []string{"GET /api/x/y"}},
		// a namespace that escapes
		{"a namespace given away", []string{`a.js: export const c={b:"/api"};`, `b.js: import*as n from"./a.js";setup(n);fetch(n.c.b+"/users")`}, nil},
		{"a namespace's object given away", []string{`a.js: export const c={b:"/api"};`, `b.js: import*as n from"./a.js";setup(n.c);fetch(n.c.b+"/users")`}, nil},
		{"a namespace's string given away", []string{`a.js: export const B="/api";`, `b.js: import*as n from"./a.js";setup(n.B);fetch(n.B+"/users")`}, []string{"GET /api/users"}},
		// re-exported by an import and an export
		{"a re-export changed", []string{`a.js: export const c={b:"/api"};fetch(c.b+"/x/y")`, `m.js: import{c}from"./a.js";export{c}`, `b.js: import{c}from"./m.js";c.b="/v2"`}, nil},
		{"a re-export given away", []string{`a.js: export const c={b:"/api"};fetch(c.b+"/x/y")`, `m.js: import{c}from"./a.js";export{c}`, `b.js: import{c}from"./m.js";setup(c)`}, nil},
		{"a re-export read", []string{`a.js: export const c={b:"/api"};`, `m.js: import{c}from"./a.js";export{c}`, `b.js: import{c}from"./m.js";fetch(c.b+"/x/y")`}, []string{"GET /api/x/y"}},
		// a method that writes this
		{"a method writes this", []string{`a.js: const c={b:"/api",set(v){this.b=v}};c.set("/v2");fetch(c.b+"/x/y")`}, nil},
		{"a method as a property writes this", []string{`a.js: const c={b:"/api",set:function(v){this.b=v}};c.set("/v2");fetch(c.b+"/x/y")`}, nil},
		// a class field evaluated where it is written
		{"a field from a constructor's parameter", []string{`a.js: const h="/xy";class S{constructor(h){this.b=h+"/api"}go(){return this.c.get(this.b+"/items")}}`}, nil},
		{"a field from a constructor's local", []string{`a.js: class S{constructor(){const h=q();this.b=h+"/api"}go(){const h="/xy";return this.c.get(this.b+"/items")}}`}, nil},
		{"a field initialiser's own scope", []string{`a.js: const h="/ab";class S{b=h+"/api";go(){const h="/xy";return this.c.get(this.b+"/items")}}`}, []string{"GET /ab/api/items"}},
		// every function binds its parameters
		{"a generator's parameter", []string{`a.js: const B="/api";const g=function*(B){yield fetch(B+"/x/y")}`}, nil},
		{"an async generator's parameter", []string{`a.js: const B="/api";const g=async function*(B){yield fetch(B+"/x/y")}`}, nil},
		{"a generator method's parameter", []string{`a.js: const B="/api";const o={*g(B){yield fetch(B+"/x/y")}}`}, nil},
		{"a string-keyed method's parameter", []string{`a.js: const B="/api";const o={"req"(B){return fetch(B+"/x/y")}}`}, nil},
		{"a computed method's parameter", []string{`a.js: const B="/api";const o={[k](B){return fetch(B+"/x/y")}}`}, nil},
		// a client name bound by a pattern
		{"a client named in an array pattern", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: const f=([axios])=>axios.get("users/list")`}, nil},
		{"a client named in a nested pattern", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: function f({a:{axios}}){return axios.get("users/list")}`}, nil},
		{"a client named in a default pattern", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: function f({axios}={}){return axios.get("users/list")}`}, nil},
		{"a client named by a rest parameter", []string{`a.js: axios.defaults.baseURL="/api/";`, `b.js: function f(...axios){return axios.get("users/list")}`}, nil},
		// a webpack id shared by two builds
		{"a client of a webpack id two builds share", []string{`a.js: x({10:(e,t,n)=>{n.d(t,{A:()=>h});const h=axios.create({baseURL:"/one"})}})`, `b.js: x({10:(e,t,n)=>{n.d(t,{A:()=>h});const h=axios.create({baseURL:"/two"})},20:(e,t,n)=>{var o=n(10);o.A.get("/users/list")}})`}, nil},
		{"a client re-exported through a webpack id two builds share", []string{`a.js: x({30:(e,t,n)=>{n.d(t,{A:()=>h});const h=axios.create({baseURL:"/one"})}})`, `b.js: x({10:(e,t,n)=>{n.d(t,{A:()=>o.A});var o=n(30)}})`, `c.js: x({10:(e,t,n)=>{n.d(t,{A:()=>h});const h={}},20:(e,t,n)=>{var o=n(10);o.A.get("/users/list")}})`}, nil},
		{"a webpack require bound twice", []string{`a.js: x({1:(e,t,n)=>{n.d(t,{A:()=>r});const r="/one"},2:(e,t,n)=>{n.d(t,{A:()=>r});const r="/two"},3:(e,t,n)=>{var o=n(1);if(c)o=n(2);fetch(o.A+"/users")}})`}, nil},
		{"a webpack export changed in another module", []string{`a.js: x({1:(e,t,n)=>{n.d(t,{A:()=>r});var r={b:"/api"}},2:(e,t,n)=>{var o=n(1);o.A.b="/v2"},3:(e,t,n)=>{var o=n(1);fetch(o.A.b+"/users")}})`}, nil},
		// minor
		{"a name in parentheses alone", []string{`a.js: const B="/api/users";if(x)y=(B)`}, nil},
		{"a client a constructor sets on this", []string{`a.js: class S{constructor(){this.h=axios.create({baseURL:"/api"})}go(){return this.h.get("/users/list")}}`}, []string{"GET /api/users/list"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := run(t, c.scripts...); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestResolve_MethodDeterministic picks the same method every run.
func TestResolve_MethodDeterministic(t *testing.T) {
	for _, c := range []struct {
		src  string
		want string
	}{
		{`a.js: const B="/api";function req({path:p},{method:m}){return fetch(B+p,{method:m})}req({path:"/tags",method:"GET"},{method:"POST"})`, "POST /api/tags"},
		{`a.js: const B="/api";function req({path:p}){return send({url:B+p})}req({path:"/tags",method:"PUT"})`, "PUT /api/tags"},
		// two objects setting two methods set none
		{`a.js: const B="/api";function req({path:p},{x:y}){return send({url:B+p})}req({path:"/tags",method:"GET"},{x:1,method:"POST"})`, "/api/tags"},
	} {
		for range 30 {
			if got, _ := run(t, c.src); !slices.Equal(got, []string{c.want}) {
				t.Fatalf("%s: got %q, want %q", c.src, got, c.want)
			}
		}
	}
}

// TestResolve_EdgeFragments keeps a base used alone elsewhere as a route.
func TestResolve_EdgeFragments(t *testing.T) {
	for _, c := range []struct {
		scripts []string
		not     string
	}{
		{[]string{`a.js: const h=axios.create({baseURL:"/api/v3"});h.get("https://other.example/v1/items")`}, "/api/v3"},
		{[]string{`a.js: const h=axios.create({baseURL:"/api/v3"});h.get("../v1/items")`}, "/api/v3"},
		{[]string{`a.js: const U="/api/users";useSWR(U);fetch(U+"/"+id)`}, "/api/users"},
	} {
		if _, res := run(t, c.scripts...); slices.Contains(res.Fragments, c.not) {
			t.Errorf("%q: %q is a fragment: %q", c.scripts, c.not, res.Fragments)
		}
	}
}

// TestResolve_Bounds keeps superlinear work within its bounds.
func TestResolve_Bounds(t *testing.T) {
	var fan strings.Builder
	fan.WriteString(`const B="/api";function g0(p){return fetch(B+p)}`)
	for l := 1; l <= 4; l++ {
		fmt.Fprintf(&fan, "function g%d(p){", l)
		for k := range 60 {
			fmt.Fprintf(&fan, "g%d(p+\"/s%d\");", l-1, k)
		}
		fan.WriteString("}")
	}
	fan.WriteString(`g4("/x")`)
	for name, src := range map[string]string{
		"assignments in a chain":           strings.Repeat("a=", 200000) + "1;",
		"a long array after a declaration": "var x=[" + strings.Repeat("a,", 1000000) + "a]",
		"calls that fan out":               fan.String(),
	} {
		limit := 5 * time.Second
		if raceOn {
			limit = time.Minute // the race detector slows it several times; a hang still shows
		}
		start := time.Now()
		res := Resolve(t.Context(), []Script{{URL: site + "a.js", Source: src}}, nil)
		if d := time.Since(start); d > limit {
			t.Errorf("%s: %v", name, d)
		}
		if name == "calls that fan out" && len(res.Routes) == 0 {
			t.Error("calls that fan out: none followed at all")
		}
	}
}

// TestResolve_StopsInsideAScript stops mid-script when ctx ends.
func TestResolve_StopsInsideAScript(t *testing.T) {
	src := strings.Repeat("var a=b+c;", 400000)
	start := time.Now()
	Resolve(t.Context(), []Script{{URL: site + "a.js", Source: src}}, nil)
	whole := time.Since(start)
	ctx, cancel := context.WithTimeout(t.Context(), whole/20)
	defer cancel()
	start = time.Now()
	Resolve(ctx, []Script{{URL: site + "a.js", Source: src}}, nil)
	if d := time.Since(start); d > whole*6/10 {
		t.Errorf("took %v of the %v the whole script takes, after its context ended", d, whole)
	}
}

// TestResolve_ReadStops drops a script still being read when ctx ends.
func TestResolve_ReadStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if f := read(ctx, Script{URL: site + "a.js", Source: `const B="/api";fetch(B+"/x/y")`}, Relative); f != nil {
		t.Error("a script read after its context ended")
	}
}
