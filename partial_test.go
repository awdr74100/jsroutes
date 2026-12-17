package jsroutes

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// partials returns res.Partial as METHOD PATH, sorted.
func partials(res Result) []string {
	var got []string
	for _, r := range res.Partial {
		got = append(got, r.Method+" "+r.Path)
	}
	slices.Sort(got)
	return got
}

// TestResolve_Partial pairs each way a base read at run time is put in
// front of a path with the near miss its guard refuses.
func TestResolve_Partial(t *testing.T) {
	cases := []struct {
		name    string
		scripts []string
		routes  []string // Result.Routes
		partial []string // Result.Partial
	}{
		// a base read at run time, joined to a path where the request is sent
		{"a global and a path", []string{`a.js: fetch(window.API_URL+"/tasks/"+id,{method:"DELETE"})`}, nil, []string{"DELETE /tasks/{x}"}},
		{"a template", []string{"a.js: fetch(`${cfg.url}/message?limit=${n}`)"}, nil, []string{"GET /message"}},
		{"a base ending in a slash and a relative path", []string{`a.js: const b=document.querySelector("base").href;fetch(b+"api/account/login",{method:"POST"})`}, nil, []string{"POST /api/account/login"}},
		{"a base made of a value read at run time and a word", []string{"a.js: var t=x||\"/\";var i={apiUrl:`${t}api/`};fetch(i.apiUrl+\"users/me\")"}, nil, []string{"GET /api/users/me"}},
		{"through a name", []string{`a.js: const u=window.X+"/users/me";fetch(u)`}, nil, []string{"GET /users/me"}},
		{"through a function returning base and path", []string{`a.js: function u(p){return window.S.apiRoot+p}fetch(u("/series/"+id))`}, nil, []string{"GET /series/{x}"}},
		{"a service's field whose calls return observables", []string{`a.js: class S{constructor(h){this.http=h;this.baseUrl=env.apiUrl}get(){return this.http.get(this.baseUrl+"account/refresh")}all(){return this.http.get(this.baseUrl+"account/all").pipe(m)}}`}, nil, nil}, // an observable says nothing of HTTP
		{"a service given the same injection as one returning observables", []string{`a.js: class A{constructor(){this.http=E(H)}l(){return this.http.get("/a/list").pipe(m)}}class S{constructor(){this.http=E(H);this.b=env.api}get(){return this.http.get(this.b+"account/refresh")}}`}, []string{"GET /a/list"}, nil},
		{"a translation service that returns observables", []string{`a.js: class T{constructor(){this.translate=E(TranslateService)}t(){this.translate.get(this.ns+"/errors/required").subscribe(x=>this.m=x)}}`}, nil, nil},
		{"a class made in a function, given what another class is", []string{`a.js: class A{constructor(){this.s=E(H)}l(){return this.s.get("/accounts/list").pipe(m)}}function mk(E,H){return class B{constructor(){this.s=E(H)}g(){return this.s.get(window.X+"/cart/items")}}}`}, []string{"GET /accounts/list"}, nil},
		{"a service given another call's value", []string{`a.js: class A{constructor(){this.http=E(H)}l(){return this.http.get("/a/list").pipe(m)}}class S{constructor(){this.http=E(C);this.b=env.api}get(){return this.http.get(this.b+"account/refresh")}}`}, []string{"GET /a/list"}, nil},
		{"a service given a parameter another service's is named", []string{`a.js: class A{constructor(h){this.http=h}l(){return this.http.get("/a/list").pipe(m)}}class S{constructor(h){this.http=h;this.b=env.api}get(){return this.http.get(this.b+"account/refresh")}}`}, []string{"GET /a/list"}, nil},
		{"a service given a member of its parameter another service's is named", []string{`a.js: class A{constructor(o){this.http=o.h()}l(){return this.http.get("/a/list").pipe(m)}}class S{constructor(o){this.http=o.h();this.b=env.api}get(){return this.http.get(this.b+"account/refresh")}}`}, []string{"GET /a/list"}, nil},
		{"a service given a value no call makes", []string{`a.js: class A{constructor(){this.http=api.c}l(){return this.http.get("/a/list").pipe(m)}}class S{constructor(){this.http=api.c;this.b=env.api}get(){return this.http.get(this.b+"account/refresh")}}`}, []string{"GET /a/list"}, nil},
		{"a wrapper whose request a store sends", []string{"a.js: function del(id){return store.delete(`${cfg.u}/app/${id}`)}del(5);del(6)"}, nil, nil},
		{"a wrapper whose request fetch sends", []string{"a.js: function del(id){return fetch(`${cfg.u}/app/${id}`,{method:\"DELETE\"})}del(5);del(6)"}, nil, []string{"DELETE /app/{x}"}},
		{"a library's global", []string{`a.js: axios.delete(window.X+"/users/"+id);$.post(cfg.u+"/forms/send",d)`}, nil, []string{"DELETE /users/{x}", "POST /forms/send"}},
		// near misses: a verb method of something not known to send
		{"a service's field not known to be a client", []string{`a.js: class S{constructor(h){this.http=h;this.baseUrl=env.apiUrl}get(){return this.http.get(this.baseUrl+"account/refresh")}}`}, nil, nil},
		{"a cache", []string{"a.js: const lru=new LRU(9);lru.get(`${userId}/avatar/small`)"}, nil, nil},
		{"a form, a translation, a store", []string{"a.js: form.get(`${prefix}/fields/name`);translate.get(lang+\"/menu/items\");store.delete(ns+\"/cart/items\");cache.put(k+\"/users/me\",v)"}, nil, nil},
		{"a library's name bound to something else", []string{`a.js: const axios=makeStore();axios.get(window.X+"/users/me")`}, nil, nil},
		{"a field whose calls return values", []string{`a.js: class S{constructor(c){this.c=c}get(){return this.c.get(k+"/users/me").value}}`}, nil, nil},
		{"the page's origin made a URL", []string{`a.js: const s=new URL(window.location.href).origin;fetch(s+"/api/users/me")`}, []string{"GET /api/users/me"}, nil},
		{"another URL's origin", []string{`a.js: const s=new URL(x.href).origin;fetch(s+"/api/users/me")`}, nil, []string{"GET /api/users/me"}},
		{"a host and two slashes", []string{`a.js: const p="/v1";fetch(proto+"//"+host+p+"/users")`}, nil, []string{"GET /v1/users"}},
		// near misses: no base, or more than a base unknown
		{"a word alone after a value", []string{`a.js: fetch(x+"tasks");m.get(n+"Span")`}, nil, nil},
		{"a word alone after a value in a template", []string{"a.js: fetch(`${x}tasks`);fetch(`${x}px/a`)"}, nil, []string{"GET /px/a"}},
		{"an encoded value in front", []string{`a.js: fetch(encodeURIComponent(x)+"/users/me")`}, nil, nil},
		{"a value of two unknowns and a path", []string{"a.js: fetch(`${a+b+\"/users/me\"}`)"}, nil, nil},
		{"an encoded value in front in a template", []string{"a.js: fetch(`${encodeURIComponent(x)}/users/me`)"}, nil, nil},
		{"two slashes after a value", []string{`a.js: fetch(x+"//cdn.test/a/b")`}, nil, nil},
		{"a value, a slash and a value", []string{`a.js: fetch(x+"/"+y)`}, nil, nil},
		{"a full URL after a value", []string{`a.js: fetch(x+"https://a.test/users/me")`}, nil, nil},
		{"a method not known", []string{`a.js: const r=new XMLHttpRequest;r.open(m,window.X+"/users/me")`}, nil, nil},
		{"not sent", []string{`a.js: const u=window.X+"/users/me";log(u)`}, nil, nil},
		{"a value with a base read at run time in its query", []string{`a.js: const cb=window.X+"/auth/callback";fetch("/api/login?redirect_uri="+cb)`}, []string{"GET /api/login"}, nil},
		{"a template with one in its query", []string{"a.js: const cb=`${cfg.origin}/oauth/callback`;fetch(`/api/oauth/start?redirect=${cb}`)"}, []string{"GET /api/oauth/start"}, nil},
		{"one in front and one in the query", []string{`a.js: const cb=window.Y+"/cb";fetch(window.X+"/auth/login?next="+cb,{method:"POST"})`}, nil, []string{"POST /auth/login"}},
		{"a value in the middle", []string{`a.js: fetch("/api/"+x+"/users")`}, []string{"GET /api/{x}/users"}, nil},
		{"the same request with its base read", []string{`a.js: const B="/api";fetch(B+"/users/me");fetch(window.X+"/users/me")`}, []string{"GET /api/users/me"}, nil},
		{"the same path with another method", []string{`a.js: const B="/api";fetch(B+"/users/me");fetch(window.X+"/users/me",{method:"DELETE"})`}, []string{"GET /api/users/me"}, []string{"DELETE /users/me"}},
		// a client whose base is read at run time
		{"a client made with it", []string{`a.js: const a=axios.create({baseURL:getRootPath()});a.get("/users/me");a.post("/tasks",d)`}, nil, []string{"GET /users/me", "POST /tasks"}},
		{"a client's defaults", []string{`a.js: axios.defaults.baseURL=window.B;axios.delete("/users/"+id)`}, nil, []string{"DELETE /users/{x}"}},
		{"a request's own options", []string{`a.js: axios.get("/users/me",{baseURL:cfg.u})`}, nil, []string{"GET /users/me"}},
		{"a client made and used at once", []string{`a.js: axios.create({baseURL:cfg.u}).post("/items/all")`}, nil, []string{"POST /items/all"}},
		{"a client made from one", []string{`a.js: const a=axios.create({baseURL:cfg.u});a.create({timeout:1}).get("/users/me")`}, nil, []string{"GET /users/me"}},
		{"an interceptor that adds a header", []string{`a.js: const a=axios.create({baseURL:cfg.u});a.interceptors.request.use(c=>{c.headers.X=1;return c});a.get("/users/me")`}, nil, []string{"GET /users/me"}},
		{"a client with a base, sent to a value read at run time", []string{`a.js: const a=axios.create({baseURL:"/api"});a.get(window.X+"/users/me")`}, nil, []string{"GET /users/me"}},
		{"a full URL through it", []string{`a.js: const a=axios.create({baseURL:cfg.u});a.get("https://b.test/users/me")`}, []string{"GET https://b.test/users/me"}, nil},
		// near misses: what follows the base is not known either
		{"an interceptor that rewrites the url", []string{`a.js: const a=axios.create({baseURL:cfg.u});a.interceptors.request.use(c=>(c.url=sign(c.url),c));a.get("/users/me")`}, nil, nil},
		{"an interceptor that sets the base", []string{`a.js: const a=axios.create({baseURL:"/api"});a.interceptors.request.use(c=>{c.baseURL=window.X;return c});a.get("/users/me")`}, nil, nil},
		{"an interceptor that sets the method", []string{`a.js: const a=axios.create({baseURL:cfg.u});a.interceptors.request.use(c=>(c.method="post",c));a.get("/users/me")`}, nil, nil},
		{"a client made from one an interceptor rewrites", []string{`a.js: const a=axios.create({baseURL:cfg.u});a.interceptors.request.use(c=>(c.url=sign(c.url),c));a.create({timeout:1}).get("/users/me")`}, nil, nil},
		{"an interceptor not written out", []string{`a.js: function sg(c){c.url="/v9"+c.url;return c}const a=axios.create({baseURL:window.X});a.interceptors.request.use(sg);a.get("/users/list")`}, nil, nil},
		{"an async interceptor", []string{`a.js: const a=axios.create({baseURL:window.X});a.interceptors.request.use(async c=>{await t();return{...c,url:"/x"+c.url}});a.get("/users/list")`}, nil, nil},
		{"an interceptor that sets a base the code shows", []string{`a.js: const a=axios.create({baseURL:window.X});a.interceptors.request.use(c=>Object.assign(c,{baseURL:"/v2"}));a.get("/users/list")`}, nil, nil},
		{"a field's interceptor", []string{`a.js: class C{constructor(){this.i=axios.create({baseURL:window.X}),this.i.interceptors.request.use(c=>{c.headers.X=1;return c})}get(){return this.i.get("/users/list")}}new C().get()`}, nil, nil},
		{"requests rewritten in a way not read", []string{`a.js: class I{intercept(req,next){return next.handle(req.clone({url:sign(req.url)}))}}class S{constructor(h){this.http=h;this.c=axios.create({baseURL:window.X})}get(){return this.c.get("/users/list")}}`}, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, res := run(t, c.scripts...)
			if !slices.Equal(got, c.routes) {
				t.Errorf("routes: got %q, want %q", got, c.routes)
			}
			if p := partials(res); !slices.Equal(p, c.partial) {
				t.Errorf("partial: got %q, want %q", p, c.partial)
			}
			for _, r := range res.Routes {
				if strings.Contains(r.Path, runtimeBase) || strings.Contains(r.Path, "{base}") {
					t.Errorf("a base read at run time in Routes: %q", r.Path)
				}
			}
		})
	}
}

// TestResolve_PartialLiterals: a path written whole in a route behind a
// base read at run time is still a path of its own, not a fragment.
func TestResolve_PartialLiterals(t *testing.T) {
	_, res := run(t, `a.js: fetch(window.API_URL+"/tasks/list",{method:"DELETE"})`)
	if slices.Contains(res.Fragments, "/tasks/list") {
		t.Errorf("fragments %q hold the path of a partial route", res.Fragments)
	}
}

// TestShape_Partial holds what follows a base read at run time to a path
// on the origin.
func TestShape_Partial(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{runtimeBase + "/users/me", runtimeBase + "/users/me"},
		{runtimeBase + "api/users", runtimeBase + "/api/users"},
		{runtimeBase + "//cdn.test/a/b", ""},            // a host
		{runtimeBase + "/", ""},                         // no path
		{runtimeBase + "/" + unknown, ""},               // nothing known
		{"/api" + runtimeBase + "/users", "/{x}/users"}, // after something: an unknown part
		{runtimeBase + "/users/" + runtimeBase + "/me", runtimeBase + "/users/{x}/me"},
		{runtimeBase + pageHost + "/users", ""},  // the page's host after it
		{runtimeBase + "https://a.test/b/c", ""}, // a full URL after it
	} {
		if got := shape(c.in); got != c.want {
			t.Errorf("shape(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestKnown_CopiesNoEnd: the ends of long routes are looked up in place,
// so checking a partial route against them allocates nothing per end.
func TestKnown_CopiesNoEnd(t *testing.T) {
	var routes []Route
	for i := range 200 {
		routes = append(routes, Route{Path: "/r" + strings.Repeat("/s", 1000) + strings.Repeat("x", i), Method: "GET"})
	}
	partial := []Route{{Path: "/q/w", Method: "GET"}, {Path: "/s/s", Method: "GET"}}
	var got []Route
	if n := testing.AllocsPerRun(5, func() { got = known(partial, routes) }); n > 20 {
		t.Errorf("%v allocations for 200 routes of 1000 ends", n)
	}
	if len(got) != 1 || got[0].Path != "/q/w" {
		t.Errorf("kept %v", got)
	}
}

// TestResolve_PartialCap: routes behind a base read at run time have a
// limit of their own, so a flood of them leaves the routes whose base is
// known.
func TestResolve_PartialCap(t *testing.T) {
	var b strings.Builder
	for i := range MaxRoutes + 10 {
		fmt.Fprintf(&b, "fetch(window.B+'/item%d/list');", i)
	}
	b.WriteString("fetch('/api/real/list');")
	res := Resolve(t.Context(), []Script{{URL: site + "a.js", Source: b.String()}}, nil)
	if len(res.Routes) != 1 || res.Routes[0].Path != "/api/real/list" {
		t.Errorf("routes %v", res.Routes)
	}
	if len(res.Partial) != MaxRoutes {
		t.Errorf("%d partial routes, want %d", len(res.Partial), MaxRoutes)
	}
}
