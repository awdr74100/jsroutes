package jsroutes

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestResolve_Linear runs inputs that were once quadratic in linear time.
func TestResolve_Linear(t *testing.T) {
	rep, seq := strings.Repeat, func(n int, f func(i int) string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(f(i))
		}
		return b.String()
	}
	wrappers := func(calls string) string {
		var b strings.Builder
		b.WriteString(`const B="/api";function g0(p){return fetch(B+p)}`)
		for l := 1; l < 5; l++ {
			fmt.Fprintf(&b, "function g%d(p){", l)
			for k := range 10 {
				fmt.Fprintf(&b, `g%d(p+"/s%d");`, l-1, k)
			}
			b.WriteString("}")
		}
		return b.String() + calls
	}
	// nested names: each a value made of the one before, used reps times,
	// in a function read per call - once with an unknown base, once through
	// a wrapper that fills it for two calls
	nested := func(depth, reps int, each func(prev string) string, filled bool) string {
		var b strings.Builder
		b.WriteString(`const B="/api";`)
		if filled {
			b.WriteString(`function q(a,x){const v0=x;`)
		} else {
			b.WriteString(`function q(a){const v0=h();`)
		}
		for i := 1; i <= depth; i++ {
			prev := fmt.Sprintf("v%d", i-1)
			parts := make([]string, reps)
			for k := range parts {
				parts[k] = each(prev)
			}
			fmt.Fprintf(&b, "const v%d=%s;", i, strings.Join(parts, "+\"/\"+"))
		}
		fmt.Fprintf(&b, "return fetch(B+a+v%d)}", depth)
		if filled {
			b.WriteString(`function w(p){return q(p,h())}w("/users/list");w("/tags/list");`)
		} else {
			b.WriteString(`q("/users/list");`)
		}
		return b.String()
	}
	perfs := injectedPerfs()
	for _, c := range append([]struct {
		name, src string
		mb        uint64 // allocation limit in MB, where allocation is the cost
	}{
		// a name of a function read per call was read again at each use: a
		// name used ten times in the next, thirty-two deep, is 10^32 reads
		{"names in templates used again and again", nested(32, 10, func(p string) string { return "`${" + p + "}`" }, false), 0},
		{"names joined used again and again", nested(32, 10, func(p string) string { return p }, false), 0},
		{"names in choices used again and again", nested(32, 10, func(p string) string { return "(c?" + p + ":" + p + ")" }, false), 0},
		{"names used again and again through a wrapper", nested(32, 10, func(p string) string { return "`${" + p + "}`" }, true), 0},
		{"names in objects and calls used again and again", nested(32, 10, func(p string) string { return "String(({k:" + p + "}).k)" }, true), 0},
		{"nested functions", rep("function f(a){", 20000) + rep("}", 20000), 0},
		// a value inside what a filled request sends - a branch of a choice
		// in a name its address reads - reading names that each read the
		// one before, many times over
		{"names read through names in a filled request", `const B="/api";function q(a){const v0=h();` +
			seq(59, func(i int) string {
				return fmt.Sprintf("const v%d=h(%s);", i+1, strings.TrimSuffix(rep(fmt.Sprintf("v%d,", i), 80), ","))
			}) + "const r=a.startsWith(\"/\")?a:`/${v59}`,c=`${B}${r}`;return fetch(c)}q(\"/tags\")", 0},
		{"nested functions sending", `const B="/api";` + rep("function f(a){fetch(B+a);", 2000) + rep("}", 2000), 0},
		{"nested arrows", rep("(a)=>", 40000) + "1", 0},
		{"nested classes", rep("class A{m(){", 20000) + rep("}}", 20000), 0},
		{"a name used deep inside", `const B="/api";` + rep("function f(a){", 2000) + rep(`fetch(B+"/x");`, 100) + rep("}", 2000), 0},
		{"nested destructuring", rep("[", 40000) + "a" + rep("]=1", 40000), 0},
		{"one object of many addresses", "$.ajax({" + seq(20000, func(i int) string { return fmt.Sprintf(`url:"/r%d",`, i) }) + "})", 0},
		{"nested request options", rep(`fetch("/a/b",{`, 20000) + rep("}", 20000), 0},
		{"wrappers called with many arguments", wrappers(seq(400, func(i int) string { return fmt.Sprintf(`g4("/x%d");`, i) })), 0},
		{"a long string used many times", `const B="/` + rep("a", 1<<20) + `";` + rep(`fetch(B+"/x");`, 1000), 100},
		{"a long address sent many times", `const B="/` + rep("a", 1<<20) + `";` + rep(`fetch(B);`, 1000), 0},
		{"a long template used many times", "function F(){const B=`${\"/" + rep("a", 1<<20) + "\"}/v`;" + rep(`fetch(B+"/x");`, 1000) + "}", 0},
		{"opening parentheses", rep("(", 1<<20), 0},
		{"nested groups", "x=" + rep("(a+", 300000) + "a" + rep(")", 300000), 0},
		{"request objects in one argument", "f(0," + rep(`r({url:"/a"})+`, 64000) + "0)", 0},
		{"request objects in a chain of conditions", "f(e=>a" + rep(`&&r({url:"/a"})`, 64000) + ")", 0},
		{"request objects in a later argument", `fetch("/x",` + rep(`g({path:"/a",method:"post"}),`, 40000) + "0)", 0},
		// a wrapper's options defaulted (o = o || {}), each parameter
		// reassigned, called many times: what the body does to each
		// parameter is read once, not once per call
		{"parameters reassigned, many calls", "function w(" + strings.TrimSuffix(seq(400, func(i int) string { return fmt.Sprintf("p%d,", i) }), ",") + "){" +
			seq(4000, func(i int) string { return fmt.Sprintf("var v%d=q+%d;", i, i) }) + "fetch('/api/x/'+p0,p1);" +
			seq(400, func(i int) string { return fmt.Sprintf("p%d=p%d||{};", i, i) }) + seq(400, func(i int) string { return fmt.Sprintf("p%d.method=\"POST\";", i) }) + "}" +
			seq(400, func(i int) string { return fmt.Sprintf("w('/a%d',{method:'PUT'});", i) }), 0},
		// clients of the scripts' own: many instances of one class, a
		// method chain through this, compiled classes, and helpers whose
		// calls nest - each read once for what it is given
		{"many instances of a client class", `class R{constructor(t){this.b=t}request(m,u){return fetch(this.b+u,{method:m})}get(u){return this.request("GET",u)}}` +
			seq(2000, func(i int) string {
				return fmt.Sprintf(`const i%d=new R("https://h%d.test");i%d.get("/users/list");`, i, i, i)
			}), 0},
		{"a long chain of methods through this", "class R{constructor(t){this.b=t}m0(u){return fetch(this.b+u)}" +
			seq(3000, func(i int) string { return fmt.Sprintf(`m%d(u){return this.m%d(u+"/s")}`, i+1, i) }) + `}const r=new R("/api");r.m3000("/x");`, 0},
		{"many compiled classes", seq(4000, func(i int) string {
			return fmt.Sprintf(`var S%d=function(){function t(h){this.http=h,this.url="/api/e%d"}return t.prototype.get=function(){return this.http.get(this.url)},t}();`, i, i)
		}), 0},
		// functions whose return passes calls to themselves as arguments -
		// a type checker's recursive walk: each call read as deep as its
		// caller, a function read while it is being read unknown
		{"functions returning calls to themselves", `const B="/api";function j(a,b){return a+b}` +
			seq(300, func(i int) string {
				return fmt.Sprintf(`function r%d(e){return e.k?j(r%d(e.a),r%d(e.b)):r%d(e.c)}`, i, i, i, (i+1)%300)
			}) + `fetch(B+"/x"+r0(q));`, 0},
		// a method chosen by ternaries nested without end, written in the
		// request's options and in a wrapper's
		{"ternaries choosing a method", `fetch("/api/users/list",{method:` + strings.Repeat(`c?"GET":`, 20000) + `"POST"});` +
			`function w(u,m){return fetch(u,{method:m})}w("/api/orders/list",` + strings.Repeat(`c?"PUT":`, 20000) + `"PATCH")`, 0},
		{"mutually recursive helpers", `const B="/api";` +
			seq(300, func(i int) string {
				return fmt.Sprintf(`function m%d(e){return m%d(e)+m%d(e+"/s")}`, i, (i+1)%300, (i+7)%300)
			}) + `fetch(B+m0("/x"));`, 0},
		{"helpers calling helpers", `const h0=(a,...t)=>[a,...t].join("/");` +
			seq(3000, func(i int) string { return fmt.Sprintf(`const h%d=(a,b)=>h%d(a,b,b);`, i+1, i) }) + `axios.get(h3000("/api",id));`, 0},
		// fields written through aliases of this in callbacks, constructors
		// given many arguments, and instances reached past a member: each
		// pass over the file is made once
		{"fields written through aliases of this", `var A=(function(){function A(){` +
			seq(3000, func(i int) string { return fmt.Sprintf(`this.f%d="/api/f%d";`, i, i) }) + `}` +
			seq(3000, func(i int) string {
				return fmt.Sprintf(`A.prototype.m%d=function(){var _this=this;load().then(function(c){_this.f%d=c.u});return axios.get(this.f%d+"/x")};`, i, i, i)
			}) + `return A}())`, 0},
		{"a constructor given many arguments", "class C{constructor(" + strings.TrimSuffix(seq(2000, func(i int) string { return fmt.Sprintf("p%d,", i) }), ",") + "){" +
			seq(2000, func(i int) string { return fmt.Sprintf("this.f%d=axios.create({baseURL:p%d});", i, i) }) + "}" +
			seq(2000, func(i int) string { return fmt.Sprintf(`m%d(u){return this.f%d.get(u)}`, i, i) }) + "}" +
			"const c=new C(" + strings.TrimSuffix(seq(2000, func(i int) string { return fmt.Sprintf(`"/b%d",`, i) }), ",") + ");" +
			seq(2000, func(i int) string { return fmt.Sprintf(`c.m%d("/users/list");`, i) }), 0},
		{"instances reached past a member", `class R{constructor(t){this.b=t}get(u){return fetch(this.b+u)}}` +
			seq(3000, func(i int) string {
				return fmt.Sprintf(`const i%d=new R("https://h%d.test");i%d.x.y=1;i%d.get("/users/list");`, i, i, i, i)
			}), 0},
		// a class with an injected client, made many times - by functions
		// only a framework calls, or with a global client: what the client
		// is, read once for the class, not once for each read of its field
		{"an injected client's class made by many handed-in functions", "class S{constructor(h){this.h=h}" +
			seq(4000, func(i int) string { return fmt.Sprintf(`m%d(){return this.h.get("/m%d")}`, i, i) }) + "}" +
			seq(4000, func(i int) string { return fmt.Sprintf(`function install%d(app,http){return new S(http)}`, i) }), 0},
		{"an injected client's class made many times with a global client", "class S{constructor(h){this.h=h}" +
			seq(8000, func(i int) string { return fmt.Sprintf(`m%d(){return this.h.get("/m%d")}`, i, i) }) + "}" +
			seq(8000, func(i int) string { return fmt.Sprintf(`const s%d=new S(http);`, i) }), 0},
		// a call nested in a call's argument, again and again: each level
		// reads its argument's operators, stepping over the brackets inside
		{"calls nested in their arguments", `function f(a){return "/p"+a}fetch(` + rep("f(", 40000) + `"/x"` + rep(")", 40000) + ")", 0},
		// one options object read many times and made into many clients:
		// what could change its base is read once for the binding
		{"options made into many clients", `const o={baseURL:"/api/v1",timeout:1};` + rep(`log(o.timeout);`, 8000) +
			seq(8000, func(i int) string { return fmt.Sprintf(`const c%d=axios.create(o);c%d.get("/u%d/list");`, i, i, i) }), 0},
		// a function handed on many times over to the one before it, a
		// fan nested deep: each parameter read once, not once per path
		{"functions handing each other on, fanned out", `class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}function F0(p){return new S(p)}` +
			seq(2000, func(i int) string {
				return fmt.Sprintf("function F%d(q){%s}", i+1, rep(fmt.Sprintf("reg(F%d,q);", i), 10))
			}) + "reg(F2000,1);", 0},
		// the same, the instance kept, so that each parameter is followed:
		// as many paths as 10^10, read once each
		{"functions handing each other on to a kept instance", `class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}function F0(p){const box={};box.s=new S(p);box.s.list()}` +
			seq(10, func(i int) string {
				return fmt.Sprintf("function F%d(q){%s}", i+1, rep(fmt.Sprintf("reg(F%d,q);", i), 10))
			}) + "reg(F10,1);", 0},
		// many classes, each made with clients of its own: each class's
		// name read once
		{"many injected classes", seq(4000, func(i int) string {
			return fmt.Sprintf(`class S%d{constructor(h){this.h=h}m(){return this.h.get("/c%d/x")}}new S%d(axios.create({baseURL:"/a%d"}));`, i, i, i, i)
		}), 0},
		// arrows curried thousands deep: a parameter is a binding, looked
		// up nowhere
		{"curried arrows", "const B=\"/api\";const g=" + seq(20000, func(i int) string { return fmt.Sprintf("a%d=>", i) }) + "fetch(B+\"/y\"+a0);", 0},
		// 40000 took 0.65 s here and over 1.5 s on a busy CI runner; at
		// 20000 a linear read has room to spare, and one that grows with the
		// square of the chain still takes minutes
		{"defaults calling each other", `const B="/api";` + seq(20000, func(i int) string { return fmt.Sprintf("function g%d(p=g%d()){return fetch(B+p)}", i, i+1) }), 0},
	}, linearRows(perfs)...) {
		t.Run(c.name, func(t *testing.T) {
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			start := time.Now()
			Resolve(t.Context(), []Script{{URL: site + "a.js", Source: c.src}}, nil)
			d := time.Since(start)
			runtime.ReadMemStats(&m1)
			if mb := (m1.TotalAlloc - m0.TotalAlloc) >> 20; c.mb > 0 && mb > c.mb {
				t.Errorf("%d KB read with %d MB", len(c.src)>>10, mb)
			}
			if !raceOn && d > 1500*time.Millisecond {
				t.Errorf("%d KB read in %v", len(c.src)>>10, d)
			}
		})
	}
}

// TestResolve_Deadline holds Resolve to its context: inputs that take long
// to read - or took long once - return soon after a short deadline, with
// what was found by then.
func TestResolve_Deadline(t *testing.T) {
	if raceOn {
		t.Skip("timing")
	}
	seq := func(n int, f func(i int) string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(f(i))
		}
		return b.String()
	}
	ns := func(n int) []Script {
		var out []Script
		for i := range n {
			out = append(out, Script{URL: fmt.Sprintf("%sn%d.js", site, i), Source: fmt.Sprintf("import * as a from './n%d.js';import * as b from './n%d.js';import * as c from './n%d.js';export {a,b,c};export const v='/v'", i+1, i+1, i+1)})
		}
		return append(out, Script{URL: fmt.Sprintf("%sn%d.js", site, n), Source: "export const v='/api'"},
			Script{URL: site + "main.js", Source: "import * as root from './n0.js';window.x=root;fetch(root.v+'/z')"})
	}
	one := func(src string) []Script { return []Script{{URL: site + "a.js", Source: src}} }
	deadlined := []struct {
		name    string
		scripts []Script
	}{
		{"a fan of functions handing each other on", one(`class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}function F0(p){const box={};box.s=new S(p);box.s.list()}` +
			seq(10, func(i int) string {
				return fmt.Sprintf("function F%d(q){%s}", i+1, strings.Repeat(fmt.Sprintf("reg(F%d,q);", i), 10))
			}) + "reg(F10,1);")},
		{"namespaces re-exported three ways", ns(16)},
		{"defaults calling each other through their arguments", one(seq(20000, func(i int) string {
			if i == 0 {
				return "function r0(a,b){return a+b}"
			}
			return fmt.Sprintf("function r%d(a,b=r%d(a,a)){return r%d(b,r%d(a,b))}", i, i-1, i-1, i-1)
		}) + "fetch(r19999('/api'))")},
		{"functions defaulting to each other", one(seq(20000, func(i int) string {
			return fmt.Sprintf("function m%d(p,q=m%d(p)){return m%d(p+'/a',q)}", i, (i+1)%20000, (i+1)%20000)
		}) + "fetch(m0('/api'))")},
		{"curried arrows", one("const B='/api';const g=" + seq(40000, func(i int) string { return fmt.Sprintf("a%d=>", i) }) + "fetch(B+'/y'+a0);")},
		{"classes of one name in fifty thousand blocks", one(strings.Repeat("{class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}new S(api).l()}", 50000))},
		{"a made client of many options sent through often", one("function mk(){return axios.create({" + seq(50000, func(i int) string { return fmt.Sprintf("k%d:1,", i) }) + "baseURL:'/a'})}const c=mk();" +
			strings.Repeat("c.get('/x');", 50000))},
		{"calls nested in their arguments", one(`function f(a){return "/p"+a}fetch(` + strings.Repeat("f(", 80000) + `"/x"` + strings.Repeat(")", 80000) + ")")},
	}
	for _, c := range injectedPerfs() {
		deadlined = append(deadlined, struct {
			name    string
			scripts []Script
		}{c.name, one(c.src)})
	}
	for _, c := range deadlined {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			start := time.Now()
			Resolve(ctx, c.scripts, nil)
			if d := time.Since(start); d > time.Second {
				t.Errorf("returned %v after a deadline of 100ms", d)
			}
		})
	}
}

// injectedPerfs are inputs of one client given to many instances, many
// classes, many members, or to a class of many fields: what each name,
// class and instance allows is read once.
func injectedPerfs() []struct{ name, src string } {
	seq := func(n int, f func(i int) string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(f(i))
		}
		return b.String()
	}
	// modules, so that their top-level names are their own
	clientOf := func(body string) string { return "export{};const api=axios.create({baseURL:'/api'});" + body }
	cls := "class S{constructor(h){this.h=h}static k(){}l(){return this.h.get('/i')}}"
	return []struct{ name, src string }{
		{"one client used fifty thousand times", clientOf(cls + strings.Repeat("new S(api).l();", 5000) + strings.Repeat("api.get('/x');", 50000))},
		{"one client given to thirty thousand instances", clientOf(cls + strings.Repeat("new S(api).l();", 32000))},
		{"one client given to many classes", clientOf(seq(8000, func(i int) string {
			return fmt.Sprintf("class C%d{constructor(h){this.h=h}l(){return this.h.get('/i%d')}}new C%d(api);", i, i, i)
		}))},
		{"instances stored as many members", clientOf("const box={};" + seq(8000, func(i int) string {
			return fmt.Sprintf("class C%d{constructor(h){this.h=h}l(){return this.h.get('/i%d')}}box.$c%d=new C%d(api);box.$c%d.l();", i, i, i, i, i)
		}))},
		{"static calls beside instances", clientOf(cls + strings.Repeat("S.k();new S(api).l();", 8000))},
		{"a class of many injected fields", clientOf("class S{constructor(" + seq(4000, func(i int) string { return fmt.Sprintf("a%d,", i) }) + "){" +
			seq(4000, func(i int) string { return fmt.Sprintf("this.a%d=a%d;", i, i) }) + "}" +
			seq(4000, func(i int) string { return fmt.Sprintf("m%d(){return this.a%d.get('/x%d')}", i, i, i) }) + "}new S(" + strings.Repeat("api,", 4000) + ");")},
	}
}

// linearRows gives inputs as rows of TestResolve_Linear.
func linearRows(in []struct{ name, src string }) []struct {
	name, src string
	mb        uint64
} {
	out := make([]struct {
		name, src string
		mb        uint64
	}, len(in))
	for i, c := range in {
		out[i].name, out[i].src = c.name, c.src
	}
	return out
}

// TestResolve_Cycles leaves cyclic names unknown, whatever the read order.
func TestResolve_Cycles(t *testing.T) {
	for _, src := range []string{
		`b="/api"+b;fetch(b+"/x/y")`,
		`const B="/xa"+C;const C="/ya"+B;fetch(B+"/za");fetch(C+"/zb")`,
		`const B="/xa"+C;const C="/ya"+B;function g(p=B,q=C){fetch(p+"/za");fetch(q+"/zb")}g()`,
		`const B="/xa"+C;const C="/ya"+B;function g({p=B,q=C}){fetch(p+"/za");fetch(q+"/zb")}g({})`,
	} {
		for range 20 {
			if res := Resolve(t.Context(), []Script{{URL: site + "a.js", Source: src}}, nil); len(res.Routes) != 0 || len(res.Fragments) != 0 {
				t.Fatalf("%s: %+v %q", src, res.Routes, res.Fragments)
			}
		}
	}
	// a name that uses a name from a cycle keeps what it knows
	got, _ := run(t, `a.js: const B="/xa"+C;const C="/ya"+B;const D="/api/v1";fetch(D+"/users/"+B)`)
	if !slices.Equal(got, []string{"GET /api/v1/users/{x}"}) {
		t.Errorf("got %q", got)
	}
}

// TestResolve_BudgetKeepsWhatCameFirst leaves work past the budget unread.
func TestResolve_BudgetKeepsWhatCameFirst(t *testing.T) {
	src := `const B="/api";function w(p){return fetch(B+p)}w("/first");` +
		strings.Repeat("function f(a){", 3000) + strings.Repeat("}", 3000)
	got, _ := run(t, "a.js: "+src)
	if !slices.Contains(got, "GET /api/first") {
		t.Errorf("got %q", got)
	}
}

// TestResolve_FieldsOfTheirOwnClass keeps nested classes' fields apart.
func TestResolve_FieldsOfTheirOwnClass(t *testing.T) {
	got, _ := run(t, `a.js: class A{b="/api";m(){class C{n(){this.b=q()}};return this.h.get(this.b+"/users")}}`)
	if !slices.Equal(got, []string{"GET /api/users"}) {
		t.Errorf("got %q", got)
	}
}

// TestResolve_SelfCallsEnd reads functions that call themselves - through
// their own arguments, each other, an object's method, or instances made of
// each other's fields - and finishes, printing nothing it does not know. A
// stack that grew without bound killed the process on a real bundle.
func TestResolve_SelfCallsEnd(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"a call to itself as an argument", `function lf(a,b){return a+b}function lh(e){return e.k?lf(lh(e.o),lh(e.i)):e}fetch("/api/x"+lh(q))`, nil},
		{"two functions calling each other", `function f(e){return g(e)}function g(e){return f(e)}fetch("/api"+f(1))`, nil},
		{"a method calling itself", `const o={m(e){return this.m(e)+"/x"}};fetch("/api"+o.m(1))`, nil},
		{"instances made of each other's fields", `class C{constructor(e){this.b=e}get(u){return fetch(this.b+u)}}const a=new C(b.b+"/x");const b=new C(a.b+"/y");a.get("/users/list");b.get("/orders/list")`, nil},
		{"an instance made of its own field", `class C{constructor(e){this.b=e}get(u){return fetch(this.b+u)}}const a=new C(a.b);a.get("/users/list")`, nil},
		{"a constructor that makes another of itself", `class C{constructor(e){this.b=e;this.c=new C(this.b)}get(u){return fetch(this.b+u)}}const a=new C("/api");a.get("/users/list")`, []string{"GET /api/users/list"}},
		{"a helper that does not call itself", `function lf(a,b){return a+"/"+b}function lh(e){return lf("/api",e)}fetch(lh("users"))`, []string{"GET /api/users"}},
		// a call among a function's own arguments is another call, read
		// before the function is
		{"a function called in its own arguments", `function join(a,b){return a+"/"+b}fetch(join(join("/api","v1"),"users"))`, []string{"GET /api/v1/users"}},
		{"an arrow called in its own argument", `const u=p=>"/api/v2"+p;fetch(u(u("/items")))`, []string{"GET /api/v2/api/v2/items"}},
		{"a function with a default called in its own arguments", `function path(seg,rest=""){return "/api/"+seg+rest}fetch(path("orders",path("lines")))`, []string{"GET /api/orders/api/lines"}},
		{"functions called in each other's arguments", "function url(p){return `/api/${p}`}function item(id){return url(`items/${id}`)}fetch(url(item(3)+\"/x\"))", []string{"GET /api/api/items/{x}/x"}},
		{"a function called in its own argument, its value read", `function enc(s){return s}fetch("/api/search/"+enc(enc("q")))`, []string{"GET /api/search/q"}},
		{"a default that calls its own function", `function f(a=f()){return "/api"+a}fetch(f())`, nil},
	} {
		got, _ := run(t, "a.js: "+c.src)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestResolve_HandedOnCycles reads functions that hand themselves, or each
// other in a ring, on beside the client they are given - registered,
// scheduled, or a plugin installing itself - and finishes, printing no
// route without the base the client may have. A ring of these overflowed
// the stack, which ends the process.
func TestResolve_HandedOnCycles(t *testing.T) {
	shapes := []string{"reg(%s,p)", "setTimeout(%s,5,p)", "on(\"x\",%s,p)", "reg(%s,{http:p})", "app.use({install:%s},p)"}
	for _, shape := range shapes {
		for n := 1; n <= 4; n++ {
			for step := range n {
				var b strings.Builder
				b.WriteString(`class S{constructor(h){this.h=h}list(){return this.h.get("/items/all")}}`)
				for i := range n {
					fmt.Fprintf(&b, "function f%d(p){%s;return new S(p)}", i, fmt.Sprintf(shape, fmt.Sprintf("f%d", (i+step)%n)))
				}
				if got, _ := run(t, "a.js: "+b.String()); got != nil {
					t.Errorf("%s: got %q", b.String(), got)
				}
			}
		}
	}
}

// TestResolve_UnknownJoinedInFront: a base read where the code cannot see
// it, joined in front of a path, is the path's base - unknown, so the route
// is left out; a known one is joined; a parameter in front is a part of the
// path a call fills.
func TestResolve_UnknownJoinedInFront(t *testing.T) {
	join := "const r=(...e)=>[``,...e].join(`/`).replace(/\\/+/g,`/`);"
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"read from the page", join + "const a=document.querySelector(`meta`)?.content;const p=(e,t=a)=>r(t,e);fetch(p(`api/admin/feedback`))", nil},
		{"known", join + "const a=`base`;const p=(e,t=a)=>r(t,e);fetch(p(`api/admin/feedback`))", []string{"GET /base/api/admin/feedback"}},
		{"a parameter in front", join + "const p=(n,e)=>r(n,e);function load(t){return fetch(p(t,`items/list`))}load(x)", nil},
		// a value written in front of a path - a locale, a tenant - is part
		// of the path, and is not a base joined in front
		{"an unknown first segment written as a path", "const l=navigator.language;fetch(`/${l}/api/users`);fetch(\"/\"+l+\"/api/items\");fetch(`/${tenant}/settings`);fetch(`/${getTenant()}/api/projects`)", []string{"GET /{x}/api/items", "GET /{x}/api/projects", "GET /{x}/api/users", "GET /{x}/settings"}},
		{"an unknown first segment after the page's origin", "const l=navigator.language;fetch(`${location.origin}/${l}/api/menu`)", []string{"GET /{x}/api/menu"}},
	} {
		got, _ := run(t, "a.js: "+c.src)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestResolver_NestingBound holds the bound every recursive evaluator
// shares: what enters leaves, so a full read ends where it began, and at
// the bound nothing more is evaluated - a value is unknown rather than a
// stack grown past its limit, which would end the process.
func TestResolver_NestingBound(t *testing.T) {
	f := newFile("a.js", lex(`"/api/users/list"`, MaxTokens))
	r := &resolver{ctx: t.Context(), memo: map[memoKey][]string{}, busy: map[memoKey]bool{}}
	if v := r.expression(f.top, f, 0, len(f.ts), 0, 0); !slices.Equal(v, []string{"/api/users/list"}) {
		t.Fatalf("below the bound: %q", v)
	}
	if r.nest != 0 {
		t.Errorf("%d evaluations still counted after one ended", r.nest)
	}
	r.nest = maxNesting
	if v := r.expression(f.top, f, 0, len(f.ts), 0, 0); v != nil {
		t.Errorf("at the bound: %q", v)
	}
}

// TestRead_PassesStopLate holds each pass that reads a file whole to the
// deadline: once it has passed, a pass stops within a few thousand tokens,
// so that a script of megabytes is let go in time, not read to its end.
func TestRead_PassesStopLate(t *testing.T) {
	src := strings.Repeat("class C{m(){function g(){let x=1}}}{let y;}", 2000)
	f := newFile("a.js", lex(src, MaxTokens))
	asked := 0
	f.late = func() bool { asked++; return true }
	if mods := modulesOf(f); len(mods) != 0 {
		t.Errorf("modulesOf read on: %d modules", len(mods))
	}
	scopesOf(f, nil)
	if len(f.scopes) > 4096 {
		t.Errorf("scopesOf read on: %d scopes", len(f.scopes))
	}
	if cls := classesOf(f); cls != nil {
		t.Errorf("classesOf read on: %d classes", len(cls))
	}
	if asked < 4 {
		t.Errorf("the deadline was asked %d times", asked)
	}
	f.late = nil
	scopesOf(f, nil)
	if len(f.scopes) < 6000 {
		t.Errorf("with no deadline, %d scopes", len(f.scopes))
	}
}
