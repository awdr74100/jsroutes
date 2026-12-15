package jsroutes

import (
	"fmt"
	"strings"
	"testing"
)

// bundle writes a minified webpack-style bundle of n modules: an API
// client shared through the module table, services that call it, a fetch
// wrapper, and filler code of the kind libraries contribute.
func bundle(n int) string {
	var b strings.Builder
	b.WriteString(`(self.webpackChunk=self.webpackChunk||[]).push([[1],{`)
	b.WriteString(`1(e,t,r){"use strict";const n=r(2).A.create({baseURL:"/api/v1"});r.d(t,["A",0,n])},`)
	b.WriteString(`3(e,t,r){"use strict";const o="/api/v2";async function a(e,{method:t="GET",body:r}={}){return(await fetch(o+e,{method:t,body:r&&JSON.stringify(r)})).json()}r.d(t,{a:()=>a})},`)
	for i := range n {
		fmt.Fprintf(&b, `%d(e,t,r){"use strict";var n=r(1),o=r(3);`, 10+i)
		fmt.Fprintf(&b, `const s=e=>n.A.get(`+"`/items%d/${e}`"+`),c=(e,t)=>n.A.post("/items%d",{name:e,size:t}),`, i, i)
		fmt.Fprintf(&b, `u=e=>(0,o.a)("/orders%d/"+e,{method:"DELETE"});`, i)
		fmt.Fprintf(&b, `function l(e){for(var t=0,r=e.length;t<r;t++)if(e[t]===%d)return t;return-1}`, i)
		b.WriteString(`r.d(t,{s:()=>s,c:()=>c,u:()=>u,l:()=>l})},`)
	}
	b.WriteString(`}]);`)
	return b.String()
}

// BenchmarkResolve measures reading a bundle of 500 modules, about the
// size of a mid-sized single-page app.
func BenchmarkResolve(b *testing.B) {
	src := bundle(500)
	scripts := []Script{{URL: "https://app.example.com/main.js", Source: src}}
	if n := len(Resolve(b.Context(), scripts, nil).Routes); n < 3*500 {
		b.Fatalf("%d routes: the bundle is not read as meant", n)
	}
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		Resolve(b.Context(), scripts, nil)
	}
}

// BenchmarkReadLoads measures finding the scripts a bundle loads.
func BenchmarkReadLoads(b *testing.B) {
	src := bundle(500)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		ReadLoads(src)
	}
}
