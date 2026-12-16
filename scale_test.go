package jsroutes

import (
	"context"
	"fmt"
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

// TestResolve_Scales holds every input of scaleInputs to growing as its
// size does, on any machine: eight times the input may take at most
// twelve times as long - eight is linear, sixty-four quadratic - and with
// a deadline of 100 ms the larger returns within twice that. The smaller
// is grown until it takes 5 ms, the best of five runs, so that a coarse
// clock or a busy runner does not decide. Each is read
// as a classic script and as a module, whose top-level names are its own
// and so are followed further.
func TestResolve_Scales(t *testing.T) {
	if raceOn || testing.Short() {
		t.Skip("timing")
	}
	timed := func(src string, d time.Duration) time.Duration {
		best := time.Duration(1 << 62)
		for range 5 {
			ctx, cancel := context.WithTimeout(t.Context(), d)
			start := time.Now()
			Resolve(ctx, []Script{{URL: site + "a.js", Source: src}}, nil)
			best = min(best, time.Since(start))
			cancel()
		}
		return best
	}
	for name, g := range scaleInputs {
		for _, form := range []string{"", "export{};"} {
			t.Run(fmt.Sprintf("%s %q", name, form), func(t *testing.T) {
				// a base long enough to measure on a coarse or busy clock
				n := 250
				t1 := timed(form+g(n), time.Minute)
				for t1 < 5*time.Millisecond && n < 2000 {
					n *= 2
					t1 = timed(form+g(n), time.Minute)
				}
				large := form + g(8*n)
				t8 := timed(large, time.Minute)
				// below 20 ms what is measured is mostly what any read costs
				if t8 > 20*time.Millisecond && t8 > 12*t1 {
					t.Errorf("%v at n, %v at 8n: %.1f times as long", t1, t8, float64(t8)/float64(t1))
				}
				if d := timed(large, 100*time.Millisecond); d > 200*time.Millisecond {
					t.Errorf("returned %v after a deadline of 100ms", d)
				}
			})
		}
	}
}
