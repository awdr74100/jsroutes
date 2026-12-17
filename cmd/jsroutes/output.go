package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/awdr74100/jsroutes"
	"github.com/awdr74100/jsroutes/internal/fetch"
	"github.com/awdr74100/jsroutes/internal/literal"
)

// record is one route, written as one line of output.
type record struct {
	URL    string   `json:"url"`
	Method string   `json:"method,omitempty"`
	Kind   string   `json:"kind"`   // built, partial or literal
	Source string   `json:"source"` // script the route was found in
	Page   string   `json:"page,omitempty"`
	Query  []string `json:"query,omitempty"` // query parameter names
	Body   []string `json:"body,omitempty"`  // body field names
}

// report returns the routes the scripts build and, when literals is set,
// their literal paths, minus literals that are only fragments of a built
// route.
func report(ctx context.Context, scripts []jsroutes.Script, base *url.URL, page string, literals bool, imports *fetch.ImportMap) []record {
	// a module the page's import map names is the file it maps to
	resolve := func(from, spec string) string {
		if addr, ok := imports.Resolve(spec, from); ok {
			return addr
		}
		return jsroutes.Relative(from, spec)
	}
	res := jsroutes.Resolve(ctx, scripts, resolve)
	var out []record
	for _, r := range res.Routes {
		out = append(out, record{URL: address(base, r.Path), Method: r.Method, Kind: "built", Source: r.From, Page: page, Query: r.Query, Body: r.Body})
	}
	for _, r := range res.Partial {
		// behind a base read at run time: no address to resolve against
		out = append(out, record{URL: partialMark + r.Path, Method: r.Method, Kind: "partial", Source: r.From, Page: page, Query: r.Query, Body: r.Body})
	}
	if !literals {
		return out
	}
	fragments := map[string]bool{}
	for _, f := range res.Fragments {
		fragments[f] = true
	}
	for _, s := range scripts {
		for _, p := range literal.Paths(s.Source) {
			if !fragments[p] {
				out = append(out, record{URL: address(base, p), Kind: "literal", Source: s.URL, Page: page})
			}
		}
	}
	return out
}

// partialMark stands for the base of a partial route, which the code reads
// only at run time.
const partialMark = "{base}"

// address resolves p against base. With no base, p is returned as is.
func address(base *url.URL, p string) string {
	if base == nil {
		return p
	}
	u, err := base.Parse(strings.ReplaceAll(p, "{x}", "%7Bx%7D"))
	if err != nil {
		return p
	}
	return strings.ReplaceAll(u.String(), "%7Bx%7D", "{x}")
}

// writer writes each route once across all pages: a URL once per
// method, and a URL without a method only if it was not already written
// with one. It keeps the first write error.
type writer struct {
	w     *bufio.Writer
	jsonl bool
	seen  map[string]bool
	err   error
}

func (o *writer) flush() {
	if o.err == nil {
		o.err = o.w.Flush()
	}
}

func (o *writer) emit(r record) {
	if o.err != nil || o.seen[r.Method+" "+r.URL] || r.Method == "" && o.seen["url "+r.URL] {
		return
	}
	o.seen[r.Method+" "+r.URL], o.seen["url "+r.URL] = true, true
	if !o.jsonl {
		_, o.err = fmt.Fprintln(o.w, strings.TrimSpace(r.Method+" "+printable(r.URL)))
		return
	}
	enc := json.NewEncoder(o.w)
	enc.SetEscapeHTML(false) // keep & in URLs readable
	o.err = enc.Encode(r)
}

// printable percent-encodes control characters, line separators and
// invalid UTF-8 in s, so a script cannot forge an output line or move the
// terminal cursor.
func printable(s string) string {
	ok := func(r rune) bool {
		return r >= 0x20 && r != 0x7f && (r < 0x80 || r >= 0xa0) && r != 0x2028 && r != 0x2029 && r != utf8.RuneError &&
			!unicode.Is(unicode.Bidi_Control, r) // marks that reorder a line on screen
	}
	if !strings.ContainsFunc(s, func(r rune) bool { return !ok(r) }) {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if ok(r) {
			b.WriteRune(r)
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		for _, c := range []byte(s[i : i+size]) {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
