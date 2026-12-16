package jsroutes

import (
	"slices"
	"testing"
)

// TestReadLoads covers each loading form bundlers write, and look-alikes.
func TestReadLoads(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		files  []string
		chunks []string // chunk files the runtime names for the ids the script requests
	}{
		// webpack 5: one name per chunk; ids requested elsewhere in the script
		{
			"webpack 5, the id alone",
			`n.u=e=>"static/js/"+e+".7db48f2d.chunk.js",n.miniCssF=e=>"static/css/"+e+".css";n.e(742).then(n.bind(n,742))`,
			nil,
			[]string{"static/js/742.7db48f2d.chunk.js"},
		},
		{
			"webpack 5, a map of hashes",
			`r.u=e=>"static/js/"+e+"."+{214:"8f3a1c",587:"c2d9e0"}[e]+".chunk.js"`,
			nil,
			[]string{"static/js/214.8f3a1c.chunk.js", "static/js/587.c2d9e0.chunk.js"},
		},
		{
			"webpack 5 as a function",
			`r.u=function(e){return"static/chunks/"+(({179:"main"})[e]||e)+"."+{12:"a1b2",179:"c3d4"}[e]+".js"},r.p="/_next/"`,
			nil,
			[]string{"static/chunks/main.c3d4.js", "static/chunks/12.a1b2.js"},
		},
		{
			"webpack 4, named chunks and the public path",
			`a.p="/";function s(e){return a.p+"static/js/"+({3:"admin"}[e]||e)+"."+{3:"7a9e2d3c",4:"0c4b1e8f"}[e]+".chunk.js"}`,
			nil,
			[]string{"/static/js/admin.7a9e2d3c.chunk.js", "/static/js/4.0c4b1e8f.chunk.js"},
		},
		{
			"a chunk missing from the hash map is not named",
			`r.u=e=>"js/"+({1:"a",2:"b"}[e]||e)+"."+{1:"x"}[e]+".js"`,
			nil,
			[]string{"js/a.x.js"},
		},
		// files named directly
		{
			"dynamic imports",
			`import("./chunk-3CyVWL1v.js");import("/assets/About-1a2b.js")`,
			[]string{"./chunk-3CyVWL1v.js", "/assets/About-1a2b.js"},
			nil,
		},
		{
			"a dynamic import in backquotes",
			"var SN=()=>L(null,null,function*(){return(yield import(`./about.component-HWmrgSem.js`)).AboutComponent})",
			[]string{"./about.component-HWmrgSem.js"},
			nil,
		},
		{"a template with something to fill is no file", "import(`./locale/${l}.js`)", nil, nil},
		{
			"Vite's preload map",
			`const __vite__mapDeps=(i,m=__vite__mapDeps,d=(m.f||(m.f=["assets/Admin-abc.js","assets/vendor-def.js","assets/style-0.css"])))=>i.map(i=>d[i]);`,
			[]string{"assets/Admin-abc.js", "assets/vendor-def.js"},
			nil,
		},
		{
			"a build manifest with escaped slashes",
			`self.__BUILD_MANIFEST={"/":["static/chunks/pages/index-1a01.js"],"/article/[pid]":["static/chunks/pages/article/[pid]-3597.js"]}`,
			[]string{"static/chunks/pages/index-1a01.js", "static/chunks/pages/article/[pid]-3597.js"},
			nil,
		},
		{
			"a flight payload: JSON inside a string",
			`self.__next_f.push([1,"5:I[4321,[\"static/chunks/431-abc.js\",\"static/chunks/app/admin/page-def.js\"],\"default\"]\n"])`,
			[]string{"static/chunks/431-abc.js", "static/chunks/app/admin/page-def.js"},
			nil,
		},
		{
			"a route manifest",
			`window.__reactRouterManifest={"entry":{"module":"/assets/entry.client-abc.js","imports":["/assets/chunk-x.js"]},"routes":{"routes/admin":{"module":"/assets/admin-def.js"}}}`,
			[]string{"/assets/entry.client-abc.js", "/assets/chunk-x.js", "/assets/admin-def.js"},
			nil,
		},
		{"a whole URL", `s.src="https://cdn.example.com/lib/x.min.js?v=3"`, []string{"https://cdn.example.com/lib/x.min.js?v=3"}, nil},
		// look-alikes
		{"a map of the modules a require may name", `var a={"./af":4223,"./af.js":4223,"./ar-dz.js":9112};function o(e){return n(r(e))}`, nil, nil},
		{"a name with nothing before its extension", `x="/public/build/.js";y=".js"`, nil, nil},
		{"an installed package's source", `//# x\nconst s="/node_modules/.vite/deps/react.js",t="node_modules/lib/a.mjs"`, nil, nil},
		{
			"a script built from a name, not by the runtime",
			`function load(lang){return"/lang/"+lang+".js"};n.e(5)`, nil, nil,
		},
		{"the pieces of a concatenation", `x="/a/"+b+".js"`, nil, nil},
		{"prose naming a file", `msg="Load app.js before main.js"`, nil, nil},
		{"a stylesheet's runtime", `n.miniCssF=e=>"static/css/"+e+"."+{1:"a"}[e]+".css"`, nil, nil},
		{"a map that is not of strings", `r.u=e=>"js/"+{1:x}[e]+".js"`, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := ReadLoads(c.src)
			if !slices.Equal(l.Files, c.files) {
				t.Errorf("files %q, want %q", l.Files, c.files)
			}
			if got := append(l.Listed(), l.Chunks(l.IDs)...); !slices.Equal(dedup(got), c.chunks) {
				t.Errorf("chunks %q, want %q", got, c.chunks)
			}
		})
	}
}

// TestLoads_ChunksAskedElsewhere names chunks other scripts request, once.
func TestLoads_ChunksAskedElsewhere(t *testing.T) {
	runtime := ReadLoads(`n.u=e=>"static/js/"+e+".7db48f2d.chunk.js"`)
	asked := ReadLoads(`Promise.all([n.e(12),n.e(30)]).then(n.bind(n,99));n.e(12)`)
	if !slices.Equal(asked.IDs, []string{"12", "30"}) {
		t.Fatalf("ids %q", asked.IDs)
	}
	want := []string{"static/js/12.7db48f2d.chunk.js", "static/js/30.7db48f2d.chunk.js"}
	if got := runtime.Chunks(append(asked.IDs, "12")); !slices.Equal(got, want) {
		t.Errorf("chunks %q, want %q", got, want)
	}
	if got := ReadLoads(`r.u=e=>"js/"+e+"."+{1:"a"}[e]+".js"`).Chunks([]string{"2"}); len(got) != 0 {
		t.Errorf("an id the map lacks named %q", got)
	}
	if got := ReadLoads(`r.u=e=>"js/"+e+"."+{1:"a"}[e]+".js"`).Chunks(nil); len(got) != 0 {
		t.Errorf("no ids asked for named %q", got)
	}
	if !runtime.Runtime() || asked.Runtime() {
		t.Error("which script is the runtime")
	}
}

func dedup(s []string) []string {
	var out []string
	for _, v := range s {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// TestReadLoads_Imports lists what a module imports, bare names included,
// and nothing that only looks like an import.
func TestReadLoads_Imports(t *testing.T) {
	src := `import "application";import { a } from "api";import * as b from "./b.js";export { c } from "lib/c";` +
		`const d = import("chunks/d");import("./e.js", { with: { type: "json" } });` +
		`x.from("not");o.import("not2");const p = { from: "not3" };y.import("not4");import()`
	got := ReadLoads(src).Imports
	want := []string{"application", "api", "./b.js", "lib/c", "chunks/d", "./e.js"}
	if !slices.Equal(got, want) {
		t.Errorf("Imports = %q, want %q", got, want)
	}
}
