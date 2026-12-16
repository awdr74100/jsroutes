package fetch

import (
	"net/url"
	"strings"
	"testing"
)

// TestImportMap_Resolve holds resolution to the HTML standard's rules:
// scopes by the importer's URL, longest first; exact keys before keys
// ending in "/"; URL-like specifiers resolved against the importer; the
// first entry for a key kept when maps are merged.
func TestImportMap_Resolve(t *testing.T) {
	base, _ := url.Parse("https://app.test/sub/page")
	m := &ImportMap{}
	m.add(`{"imports": {
		"api": "/assets/api-1.js",
		"lib/": "/vendor/lib/",
		"lib/special": "/special.js",
		"/assets/old.js": "/assets/new.js",
		"rel": "./rel.js",
		"bare-address": "not-a-url",
		"slash/": "/no-slash.js",
		"js": "javascript:alert(1)"
	}, "scopes": {
		"/admin/": {"api": "/assets/admin-api.js"},
		"/admin/deep/": {"api": "/assets/deep-api.js"}
	}}`, base)
	m.add(`{"imports": {"api": "/assets/second.js", "later": "/later.js"}}`, base)
	m.add(`not json`, base)
	for _, c := range []struct{ spec, from, want string }{
		{"api", "https://app.test/main.js", "https://app.test/assets/api-1.js"},
		{"api", "https://app.test/admin/x.js", "https://app.test/assets/admin-api.js"},
		{"api", "https://app.test/admin/deep/x.js#frag", "https://app.test/assets/deep-api.js"},
		{"lib/fp", "https://app.test/main.js", "https://app.test/vendor/lib/fp"},
		{"lib/special", "https://app.test/main.js", "https://app.test/special.js"},
		{"./old.js", "https://app.test/assets/main.js", "https://app.test/assets/new.js"},
		{"rel", "https://app.test/main.js", "https://app.test/sub/rel.js"},
		{"later", "https://app.test/main.js", "https://app.test/later.js"},
		{"bare-address", "https://app.test/main.js", ""},
		{"slash/x", "https://app.test/main.js", ""},
		{"js", "https://app.test/main.js", ""},
		{"unmapped", "https://app.test/main.js", ""},
	} {
		got, ok := m.Resolve(c.spec, c.from)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("Resolve(%q, %q) = %q, %v; want %q", c.spec, c.from, got, ok, c.want)
		}
	}
	var none *ImportMap
	if _, ok := none.Resolve("api", "https://app.test/"); ok {
		t.Error("a page with no import map mapped a specifier")
	}
}

// TestImportMap_Bounded keeps at most maxMapEntries entries.
func TestImportMap_Bounded(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"imports":{`)
	for i := range maxMapEntries + 50 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"m` + strings.Repeat("x", i%7) + itoa(i) + `":"/m.js"`)
	}
	b.WriteString(`}}`)
	base, _ := url.Parse("https://app.test/")
	m := &ImportMap{}
	m.add(b.String(), base)
	if m.size() > maxMapEntries {
		t.Errorf("%d entries kept", m.size())
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for ; i > 0; i /= 10 {
		d = append([]byte{byte('0' + i%10)}, d...)
	}
	return string(d)
}

// TestPage_ImportMap fetches what a module imports through the page's
// import map, written for the browser or for its polyfill, and ignores a
// map that names a file, which browsers do not load.
func TestPage_ImportMap(t *testing.T) {
	s := serve(t, map[string]string{
		"/": `<script type="importmap-shim">{"imports":{"app":"/assets/app-1.js","api":"/assets/api-2.js"}}</script>` +
			`<script type="importmap" src="/map.json"></script>` +
			`<script type="module-shim">import "app"</script>`,
		"/assets/app-1.js": `import { c } from "api"; c.get("/x")`,
		"/assets/api-2.js": `export const c = axios.create({ baseURL: "/api" })`,
		"/map.json":        `{"imports":{"never":"/never.js"}}`,
	}, false)
	p := fetchPage(t, options(), s.URL+"/")
	got := names(p, s.URL)
	for _, want := range []string{"/assets/app-1.js", "/assets/api-2.js"} {
		if !strings.Contains(strings.Join(got, " "), want) {
			t.Errorf("%s not fetched: %q", want, got)
		}
	}
	if a, ok := p.Imports.Resolve("api", s.URL+"/assets/app-1.js"); !ok || a != s.URL+"/assets/api-2.js" {
		t.Errorf("the page's map: %q, %v", a, ok)
	}
	if _, ok := p.Imports.Resolve("never", s.URL+"/"); ok {
		t.Error("a map given by src was read")
	}
}

// TestPage_ImportMapModules fetches every module the import map names,
// imported or not, as a loader may import any of them by its key; and
// never tries a bare import as a path.
func TestPage_ImportMapModules(t *testing.T) {
	s := serve(t, map[string]string{
		"/": `<script type="importmap">{"imports":{"application":"/assets/app-1.js","controllers/hello":"/assets/hello-2.js",` +
			`"@rails/request.js":"/assets/request-3.js","lib/":"/assets/lib/"}}</script><script type="module">import "application"</script>`,
		"/assets/app-1.js":     `import { post } from "@rails/request.js"; load("controllers")`,
		"/assets/hello-2.js":   `fetch("/api/hello/world")`,
		"/assets/request-3.js": `export const post = () => 1`,
	}, false)
	p := fetchPage(t, options(), s.URL+"/")
	got := strings.Join(names(p, s.URL), " ")
	for _, want := range []string{"/assets/app-1.js", "/assets/hello-2.js", "/assets/request-3.js"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s not fetched: %s", want, got)
		}
	}
	for _, path := range s.paths() {
		if strings.Contains(path, "@rails") {
			t.Errorf("a bare import was tried as a path: %s", path)
		}
	}
}
