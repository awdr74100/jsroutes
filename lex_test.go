package jsroutes

import (
	"slices"
	"testing"
)

// TestLex_TemplateExpressions checks that a template's expression is read
// to its end past what holds a quote or a backquote without starting a
// string: a regular expression, a comment, and that division is still
// division.
func TestLex_TemplateExpressions(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"a.js: fetch(`/api/${s.replace(/\"/g,\"\")}/items`)", "GET /api/{x}/items"},
		{"a.js: const h=`<a title=\"${t.replace(/\"/g,\"&quot;\")}\">`;fetch(\"/api/real/one\")", "GET /api/real/one"},
		{"a.js: const h=`${t.replace(/`/g,\"\")}`;fetch(\"/api/real/two\")", "GET /api/real/two"},
		{"a.js: const h=`${a /* \" */}`;fetch(\"/api/real/three\")", "GET /api/real/three"},
		{"a.js: const h=`${a // \"\n}`;fetch(\"/api/real/four\")", "GET /api/real/four"},
		{"a.js: fetch(`/api/${n/2}/items/${m}`)", "GET /api/{x}/items/{x}"},
		{"a.js: fetch(`/api/${typeof /\"/}/items`)", "GET /api/{x}/items"},
		{"a.js: fetch(`/api/${(a)/2}/items`);fetch(\"/api/real/five\")", "GET /api/real/five"},
		{"a.js: fetch(`/api/${(a)/2}/items`);fetch(\"/api/real/five\")", "GET /api/{x}/items"},
		{"a.js: fetch(`/api/${a /* c */ / 2}/items`);fetch(\"/api/real/six\")", "GET /api/{x}/items"},
		{"a.js: var d=`/api/p/${i++/2}`;fetch(\"/api/real/seven\")", "GET /api/real/seven"},
		{"a.js: var b=c--/2;fetch(\"/api/real/eight\")", "GET /api/real/eight"},
		{"a.js: var b=c++/2/d;fetch(\"/api/real/nine\")", "GET /api/real/nine"},
		{"a.js: var r=x+ +/\"/.test(s);fetch(\"/api/real/ten\")", "GET /api/real/ten"},
	} {
		if got, _ := run(t, c.src); !slices.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.src, got, c.want)
		}
	}
}
