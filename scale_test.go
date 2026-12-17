package jsroutes

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// seqN joins f(0) ... f(n-1).
func seqN(n int, f func(i int) string) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(f(i))
	}
	return b.String()
}

const scaleClient = "const api=axios.create({baseURL:'/api'});"

// scaleInputs are every input built to grow some part of the reader - many
// uses, instances, classes, members, fields, nested scopes, calls - by n.
var scaleInputs = map[string]func(n int) string{
	"blocked-classes": func(n int) string {
		// classes of one name, each in its own block and made there
		return seqN(n, func(i int) string {
			return fmt.Sprintf("{class S{constructor(h){this.h=h}l(){return this.h.get('/i%d')}}const a=axios.create({baseURL:'/a'});new S(a).l()}", i)
		})
	},
	"runtime-bases": func(n int) string {
		// bases read at run time in every form, each sent often: a global, a
		// template, a client, and the same requests with a base known
		return "const a=axios.create({baseURL:window.X}),k=axios.create({baseURL:'/api'});" + seqN(n, func(i int) string {
			return fmt.Sprintf("fetch(window.B+'/x%d/'+id);fetch(`${cfg.u}/y%d/${id}`);a.get('/z%d');k.get('/z%d');a.post(window.C+'/w%d');", i, i, i, i, i)
		})
	},
	"prefixed-urls": func(n int) string {
		// one function that puts a base in front of an object's url - on
		// the object, on a copy, in a nested function - with a body as long
		// as the input and called as often: its body is read once per key,
		// not once per call
		body := seqN(n, func(j int) string { return fmt.Sprintf("x%d=e.url+%d;const c%d={...e};", j, j, j) })
		return "function Y(e){" + body + "const a={...e};a.url=K+a.url;(function(x){x.path=K+x.path})(a);return fetch(K+a.url,{method:a.method})}" +
			seqN(n, func(j int) string {
				return fmt.Sprintf("Y({url:'/u%d',method:'POST'});Y({path:`/p%d`,method:'PUT'});", j, j)
			})
	},
	"forwarding-clients": func(n int) string {
		// factories whose verbs forward their own, each client made once
		// and called often, and request interceptors as long as the input
		// on one of them: each factory and each handler is read once
		hdr := "const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});"
		body := seqN(n, func(j int) string { return fmt.Sprintf("let r%d=e;r%d=new Request(r%d,{headers:h});", j, j+1, j) })
		big := "const B=(e={})=>{" + seqN(n, func(j int) string { return fmt.Sprintf("let v%d=e.x%d;", j, j) }) + "return{get:c('GET'),post:c('POST')}};"
		return hdr + big + seqN(n, func(i int) string {
			return fmt.Sprintf("const E%d=(e={})=>{return{get:c('GET'),post:c('POST'),put:c('PUT')}};const D%d=E%d(T({}));const F%d=B(T({}));", i, i, i, i) +
				seqN(4, func(j int) string {
					return fmt.Sprintf("(o?.client??D%d).get({url:'/items%d/list%d',...o});D%d.post({url:'/tasks%d/done%d'});", i, i, j, i, i, j)
				})
		}) + "D0.interceptors.request.use((e,t)=>{" + body + fmt.Sprintf("return r%d});", n)
	},
	"partial-ends": func(n int) string {
		// routes of many segments, and partial routes the end of each
		segs := seqN(40, func(j int) string { return fmt.Sprintf("/s%d", j) })
		return seqN(n, func(i int) string {
			return fmt.Sprintf("fetch('/api/r%d%s');fetch(window.B+'/r%d%s');", i, segs, i, segs[len(segs)/2:])
		})
	},
	"partial-long-ends": func(n int) string {
		// routes as long as a route may be, each with a slash in every few
		// bytes, beside a partial route: each end is looked up, never copied
		segs := seqN(800, func(j int) string { return "/s" + strconv.Itoa(j%10) })
		return seqN(n, func(i int) string {
			return fmt.Sprintf("fetch('/r%d%s');", i, segs) + "fetch(window.B+'/q/w');"
		})
	},
	"made-clients": func(n int) string {
		// a client a function makes, from options of many keys, sent through often
		return "function mk(){return axios.create({" + seqN(n, func(i int) string { return fmt.Sprintf("k%d:%d,", i, i) }) + "timeout:1})}const c=mk();" +
			seqN(n, func(i int) string { return fmt.Sprintf("c.get('/x%d');", i) })
	},
	"accessor-options": func(n int) string {
		return "const c=axios.create({" + seqN(n, func(i int) string { return fmt.Sprintf("get k%d(){return %d},", i, i) }) + "baseURL:'/api'});" +
			seqN(n, func(i int) string { return fmt.Sprintf("c.get('/x%d');", i) })
	},
	"pattern-writes": func(n int) string {
		return "const o={baseURL:'/api'};" + seqN(n, func(i int) string { return fmt.Sprintf("[o.k%d]=[%d];({a:o.j%d}=v);", i, i, i) }) +
			"const c=axios.create(o);" + seqN(n, func(i int) string { return fmt.Sprintf("c.get('/x%d');", i) })
	},
	"uses-heavy": func(n int) string {
		return "const api=axios.create({baseURL:'/api'});class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(5000, func(i int) string { return "new S(api).l();" }) + seqN(n, func(i int) string { return "api.get('/x');" })
	},
	"new-call-fan": func(n int) string {
		return "const api=axios.create({baseURL:'/api'});class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string { return "new S(api).l();" })
	},
	"fanin-classes": func(n int) string {
		return "const api=axios.create({baseURL:'/api'});" + seqN(n, func(i int) string {
			return fmt.Sprintf("class C%d{constructor(h){this.h=h}l(){return this.h.get('/i%d')}}new C%d(api);", i, i, i)
		})
	},
	"rebound-instance": func(n int) string {
		return "const api=axios.create({baseURL:'/api'});class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}let s;" + seqN(n, func(i int) string { return "s=new S(api);s.l();" })
	},
	"many-fields": func(n int) string {
		ps := seqN(n, func(i int) string { return fmt.Sprintf("a%d,", i) })
		as := seqN(n, func(i int) string { return fmt.Sprintf("this.a%d=a%d;", i, i) })
		ms := seqN(n, func(i int) string { return fmt.Sprintf("m%d(){return this.a%d.get('/x%d')}", i, i, i) })
		args := seqN(n, func(i int) string { return "api," })
		return "const api=axios.create({baseURL:'/api'});class S{constructor(" + ps + "){" + as + "}" + ms + "}new S(" + args + ");"
	},
	"stored-members": func(n int) string {
		return "const api=axios.create({baseURL:'/api'});" + seqN(n, func(i int) string {
			return fmt.Sprintf("class C%d{constructor(h){this.h=h}l(){return this.h.get('/i%d')}}app.$c%d=new C%d(api);app.$c%d.l();", i, i, i, i, i)
		})
	},
	"static-calls": func(n int) string {
		return "const api=axios.create({baseURL:'/api'});class S{constructor(h){this.h=h}static k(){}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string { return "S.k();new S(api).l();" })
	},
	"param-chain": func(n int) string {
		return "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string {
			return fmt.Sprintf("function F%d(p){new S(p);app.use(F%d,p)}", i, i+1)
		}) + fmt.Sprintf("function F%d(p){new S(p)}", n)
	},
	"param-fan": func(n int) string {
		return "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string {
			return fmt.Sprintf("function F%d(p){new S(p);reg(F%d,p);reg(F%d,p)}", i, (i+1)%n, (i*7+3)%n)
		})
	},
	"global-uses": func(n int) string {
		return "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}window.s=new S(axios.create({baseURL:'/api'}));" + seqN(n, func(i int) string { return fmt.Sprintf("s.l();x%d=1;window.y%d=2;", i, i) })
	},

	"rebound-methods": func(n int) string {
		ms := seqN(n, func(i int) string { return fmt.Sprintf("m%d(){return this.h.get('/x%d')}", i, i) })
		return scaleClient + "class S{constructor(h){this.h=h}" + ms + "}let s;" + seqN(n, func(i int) string { return fmt.Sprintf("s=new S(api);s.m%d();", i) })
	},
	"many-args": func(n int) string {
		ps := seqN(n, func(i int) string { return fmt.Sprintf("a%d,", i) })
		as := seqN(n, func(i int) string { return fmt.Sprintf("this.a%d=a%d;", i, i) })
		args := seqN(n, func(i int) string { return "api," })
		return scaleClient + "class S{constructor(" + ps + "){" + as + "}m(){return this.a0.get('/x')}}new S(" + args + ");"
	},
	"many-args-x": func(n int) string {
		// client handed to another class many times in one call: xKeeps per arg
		ps := seqN(n, func(i int) string { return fmt.Sprintf("a%d,", i) })
		as := seqN(n, func(i int) string { return fmt.Sprintf("this.a%d=a%d;", i, i) })
		args := seqN(n, func(i int) string { return "api," })
		return scaleClient + "class S{constructor(h){this.h=h}m(){return this.h.get('/x')}}new S(api);class X{constructor(" + ps + "){" + as + "}}new X(" + args + ");"
	},
	"nested-classes": func(n int) string {
		var b strings.Builder
		b.WriteString(scaleClient)
		for i := range n {
			fmt.Fprintf(&b, "class C%d{constructor(h){this.h=h}m(){return this.h.get('/x%d')}n(){new C%d(api);", i, i, i)
		}
		for range n {
			b.WriteString("}}")
		}
		return b.String()
	},
	"nested-fns-classes": func(n int) string {
		var b strings.Builder
		b.WriteString(scaleClient)
		for i := range n {
			fmt.Fprintf(&b, "function f%d(){class C%d{constructor(h){this.h=h}m(){return this.h.get('/x%d')}}new C%d(api);", i, i, i, i)
		}
		for range n {
			b.WriteString("}")
		}
		return b.String()
	},
	"class-this-uses": func(n int) string {
		body := seqN(n, func(i int) string { return fmt.Sprintf("this.h.get('/x%d');this.k%d=1;", i, i) })
		return scaleClient + seqN(20, func(c int) string {
			return fmt.Sprintf("class S%d{constructor(h){this.h=h}m(){%s}}new S%d(api);", c, body, c)
		})
	},
	"x-chain": func(n int) string {
		// client handed from class to class
		return scaleClient + seqN(n, func(i int) string {
			return fmt.Sprintf("class C%d{constructor(h){this.h=h}m(){return this.h.get('/x%d')}}const c%d=new C%d(api);c%d.m();", i, i, i, i, i)
		}) + seqN(n, func(i int) string { return "api.get('/y');" })
	},
	"escaped-this": func(n int) string {
		body := seqN(n, func(i int) string { return "this.\\u0068.get('/x');" })
		return scaleClient + "class S{constructor(h){this.h=h}m(){" + body + "}}new S(api);"
	},
	"members-stored": func(n int) string {
		return scaleClient + "class S{constructor(h){this.h=h}m(){return this.h.get('/x')}}" + seqN(n, func(i int) string {
			return fmt.Sprintf("let s%d=new S(api);o.p%d=s%d;o.p%d.m();", i, i, i, i)
		})
	},
	"many-files-like": func(n int) string {
		return scaleClient + seqN(n, func(i int) string {
			return fmt.Sprintf("class C%d{constructor(h){this.h=h}m(){return this.h.get('/x%d')}}let v%d;v%d=new C%d(api);v%d.m();window.g%d=1;", i, i, i, i, i, i, i)
		})
	},
	"curried-arrows": func(n int) string {
		return "const B='/api';const g=" + seqN(n*4, func(i int) string { return fmt.Sprintf("a%d=>", i) }) + "fetch(B+'/y'+a0);"
	},
	"nested-calls": func(n int) string {
		return `function f(a){return "/p"+a}fetch(` + strings.Repeat("f(", n*4) + `"/x"` + strings.Repeat(")", n*4) + ")"
	},
	"handed-fan": func(n int) string {
		return "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}function F0(p){const box={};box.s=new S(p);box.s.l()}" +
			seqN(n, func(i int) string { return fmt.Sprintf("function F%d(q){reg(F%d,q);reg(F%d,q);}", i+1, i, i) }) + fmt.Sprintf("reg(F%d,1);", n)
	},
	"defaults-chain": func(n int) string {
		return "const B='/api';" + seqN(n, func(i int) string { return fmt.Sprintf("function g%d(p=g%d()){return fetch(B+p)}", i, i+1) })
	},
}

// scaleModules are inputs written as modules already, read in that form
// alone: the sixth review's, and the forms the allowlist trusts, grown.
var scaleModules = map[string]func(n int) string{
	"icpt-many": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h;" + seqN(n, func(i int) string {
			return fmt.Sprintf("this.h.interceptors.request.use(c=>{c.headers.X%d=1;return c});", i)
		}) + "}l(){return this.h.get('/i')}}new S(api).l();"
	},
	"icpt-named": func(n int) string {
		return "export{};" + scaleClient + seqN(n, func(i int) string {
			return fmt.Sprintf("api.interceptors.request.use(c=>{c.headers.X%d=1;return c});", i)
		}) + "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}new S(api).l();"
	},
	"icpt-nested": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h;" + seqN(n, func(i int) string { return fmt.Sprintf("this.h.interceptors.request.use(c%d=>{c%d.headers.a=1;", i, i) }) +
			seqN(n, func(i int) string { return fmt.Sprintf("return c%d});", n-1-i) }) + "}l(){return this.h.get('/i')}}new S(api).l();"
	},
	"icpt-named-nested": func(n int) string {
		return "export{};" + scaleClient + seqN(n, func(i int) string { return fmt.Sprintf("api.interceptors.request.use(c%d=>{c%d.headers.a=1;", i, i) }) +
			seqN(n, func(i int) string { return fmt.Sprintf("return c%d});", n-1-i) }) + "api.get('/i');"
	},
	"forwarding-shared-factory": func(n int) string {
		// one factory as long as the input, making as many clients
		return "const s=async t=>fetch(t.url,t),c=e=>t=>s({...t,method:e});const B=(e={})=>{" +
			seqN(n, func(j int) string { return fmt.Sprintf("let v%d=e.x%d;", j, j) }) + "return{get:c('GET'),post:c('POST')}};" +
			seqN(n, func(i int) string { return fmt.Sprintf("const F%d=B(T({}));", i) })
	},
	"icpt-request-nested": func(n int) string {
		// handlers given a request to send, each nested in the last: each
		// is read up to the next, not whole
		return "export{};" + scaleClient + strings.Repeat("api.interceptors.request.use((r,o)=>{r.headers.a=1;", n) +
			strings.Repeat("return r});", n) + "api.get('/i');"
	},
	"icpt-body": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h;this.h.interceptors.request.use(c=>{" + strings.Repeat("c.headers.a=c.url;", n) + "return c})}l(){return this.h.get('/i')}}new S(api).l();"
	},
	"hooked-fields": func(n int) string {
		return "export{};class S{constructor(" + seqN(n, func(i int) string { return fmt.Sprintf("h%d,", i) }) + "){" +
			seqN(n, func(i int) string {
				return fmt.Sprintf("this.h%d=h%d;this.h%d.interceptors.response.use(r=>r);this.h%d.defaults.x=1;", i, i, i, i)
			}) + "}l(){return this.h0.get('/i')}}"
	},
	"deep-writes": func(n int) string {
		return "export{};class S{constructor(h){this.h=h;" + seqN(n, func(i int) string { return fmt.Sprintf("this.h.defaults.a%d.b[k]=1;", i) }) + "}l(){return this.h.get('/i')}}"
	},
	"containers": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string { return fmt.Sprintf("const b%d={};b%d.s%d=new S(api);b%d.s%d.l();", i, i, i, i, i) })
	},
	"this-containers": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string {
			return fmt.Sprintf("class H%d{constructor(){this.s%d=new S(api)}r(){this.s%d.l()}}new H%d().r();", i, i, i, i)
		})
	},
	"many-ifaces": func(n int) string {
		return "export{};" + scaleClient + seqN(n, func(i int) string {
			return fmt.Sprintf("class S%d{constructor(h){this.h=h;this.h.interceptors.response.use(r=>r)}l(){return this.h.get('/i%d')}}new S%d(api).l();", i, i, i)
		})
	},
	"class-nested-fns": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h}l(){" + strings.Repeat("function f(){", n) + strings.Repeat("this.z=1;", n) + strings.Repeat("}", n) + "return this.h.get('/i')}}new S(api).l();"
	},
	"nested-holders": func(n int) string {
		return "export{};" + scaleClient + "class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string { return fmt.Sprintf("class H%d{m(){", i) }) +
			"this.s=new S(api);this.s.l();" + strings.Repeat("}}", n)
	},
	"installed-many": func(n int) string {
		return "export{};class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}const p={install(e,{http:a}){" +
			seqN(n, func(i int) string { return fmt.Sprintf("e.prototype.$s%d=new S(a);", i) }) + "}};function f(){" + seqN(n, func(i int) string { return fmt.Sprintf("this.$s%d.l();", i) }) + "}"
	},
	"installed-names": func(n int) string {
		return "export{};class S{constructor(h){this.h=h}l(){return this.h.get('/i')}}" + seqN(n, func(i int) string { return fmt.Sprintf("let s%d;", i) }) +
			"const p={install(e,{http:a}){" + seqN(n, func(i int) string { return fmt.Sprintf("s%d=new S(a),e.prototype.$s%d=s%d;", i, i, i) }) + "}};function f(){" +
			seqN(n, func(i int) string { return fmt.Sprintf("s%d.l();this.$s%d.l();", i, i) }) + "}"
	},
	"installed-classes": func(n int) string {
		return "export{};" + seqN(n, func(i int) string {
			return fmt.Sprintf("class S%d{constructor(h){this.h=h}l(){return this.h.get('/i%d')}}const p%d={install(e,{http:a}){e.prototype.$s%d=new S%d(a)}};", i, i, i, i, i)
		}) + "function f(){" + seqN(n, func(i int) string { return fmt.Sprintf("this.$s%d.l();", i) }) + "}"
	},
}

// TestResolve_Scales holds every input of scaleInputs to growing as its
// size does, on any machine: eight times the input may take at most 24
// times as long - eight is linear, sixty-four quadratic - and with a
// deadline of 100 ms an input of up to a megabyte returns within twice
// that, the least of three runs. Each size is
// timed as the least of three runs, each after a collection, the first
// size after a warm-up, and n is grown until that least time is 50 ms, so
// that a coarse clock, a collection or a busy runner does not decide.
func TestResolve_Scales(t *testing.T) {
	if raceOn || testing.Short() {
		t.Skip("timing")
	}
	run := func(src string, d time.Duration) time.Duration {
		runtime.GC()
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		start := time.Now()
		Resolve(ctx, []Script{{URL: site + "a.js", Source: src}}, nil)
		return time.Since(start)
	}
	least := func(src string, warm bool) time.Duration {
		if warm {
			run(src, time.Minute)
		}
		best := time.Duration(1 << 62)
		for range 3 {
			best = min(best, run(src, time.Minute))
		}
		return best
	}
	type input struct {
		name string
		g    func(int) string
		form string
	}
	var inputs []input
	for name, g := range scaleInputs {
		inputs = append(inputs, input{name, g, ""}, input{name, g, "export{};"})
	}
	for name, g := range scaleModules {
		inputs = append(inputs, input{name, g, ""})
	}
	for _, in := range inputs {
		t.Run(fmt.Sprintf("%s %q", in.name, in.form), func(t *testing.T) {
			n := 250
			t1 := least(in.form+in.g(n), true)
			for t1 < 50*time.Millisecond && n < 16000 {
				n *= 2
				t1 = least(in.form+in.g(n), true)
			}
			large := in.form + in.g(8*n)
			t8 := least(large, false) // the runs at n warmed the same paths
			t.Logf("n=%d %v, 8n %v: %.1f times", n, t1, t8, float64(t8)/float64(t1))
			if t8 > 24*t1 {
				t.Errorf("%v at n=%d, %v at 8n: %.1f times as long", t1, n, t8, float64(t8)/float64(t1))
			}
			// the deadline on an input of a megabyte at most: on more, what
			// is measured is the collector freeing what was read
			m := 8 * n
			for m > n && len(in.form+in.g(m)) > 1<<20 {
				m /= 2
			}
			src := in.form + in.g(m)
			d := time.Duration(1 << 62)
			for range 3 {
				d = min(d, run(src, 100*time.Millisecond))
			}
			if d > 200*time.Millisecond {
				t.Errorf("returned %v after a deadline of 100ms, at n=%d", d, m)
			}
		})
	}
}
