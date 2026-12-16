package jsroutes

import (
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
	for _, c := range []struct {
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
		// 40000 took 0.65 s here and over 1.5 s on a busy CI runner; at
		// 20000 a linear read has room to spare, and one that grows with the
		// square of the chain still takes minutes
		{"defaults calling each other", `const B="/api";` + seq(20000, func(i int) string { return fmt.Sprintf("function g%d(p=g%d()){return fetch(B+p)}", i, i+1) }), 0},
	} {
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
