package jsroutes

import (
	"regexp"
	"strings"
)

// A bundler's runtime names the files of chunks it loads on demand with
// an expression of the chunk id, such as "static/js/" + id + "." +
// {214: "8f3a1c", 587: "c2d9e0"}[id] + ".chunk.js", sometimes with a map
// from ids to names in front: ({214: "admin"}[id] || id). Every chunk's
// name is in those maps and nowhere else in the bundle.

// maxChunks limits the names and ids read from one script.
const maxChunks = 10000

// Loads describes the scripts a page loads after a given script: the
// files it names directly, the chunks it requests from the bundler
// runtime by id, and, if it is the runtime, how the runtime names a
// chunk's file.
type Loads struct {
	// Files are the script files the script names: every string, or JSON
	// inside a string, that is the path or URL of a .js or .mjs file,
	// except an object's key, a part of a concatenation, a hidden file and
	// a file under node_modules. A path without a leading slash or a scheme
	// may be relative to the script or to the site's bundle directory.
	Files []string
	// IDs are the chunk ids the script requests from the runtime: r.e(214).
	IDs []string
	// Imports are the module specifiers the script imports, as written:
	// import "x", import ... from "x", export ... from "x" and import("x").
	// A bare one ("api", "lodash/fp") loads what the page's import map
	// says it does.
	Imports []string

	namers [][]piece
	public map[string]string
}

// ReadLoads reads the scripts a script loads from its source.
func ReadLoads(source string) Loads {
	f := newFile("", lex(source, MaxTokens))
	l := Loads{public: publicPaths(f)}
	files, ids, imports := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, t := range f.ts {
		if spec, ok := importSpec(f, i); ok && !imports[spec] && len(l.Imports) < maxChunks {
			imports[spec] = true
			l.Imports = append(l.Imports, spec)
		}
		switch {
		case t.k == kStr && !f.at(i-1).p("+") && !f.at(i+1).p("+") && !f.at(i+1).p(":"):
			// an object key names no file to fetch: a bundle's map of the
			// modules require may load ({"./af.js": 4223}) lists what the
			// bundle holds
			for _, name := range scriptNames(t.v) {
				if !files[name] && len(l.Files) < maxChunks {
					files[name] = true
					l.Files = append(l.Files, name)
				}
			}
		case t.k == kStr && isScriptName(t.v) && f.at(i-1).p("+") && !f.at(i+1).p("+"):
			if c, start := chainBack(f, i); namer(f, c, start) && len(l.namers) < 64 {
				l.namers = append(l.namers, c)
			}
		case t.id("e") && f.at(i-1).p(".") && f.at(i-2).k == kID && f.at(i+1).p("(") && f.at(i+3).p(")"):
			if a := f.at(i + 2); (a.k == kNum || a.k == kStr) && !ids[a.v] && len(l.IDs) < maxChunks {
				ids[a.v] = true
				l.IDs = append(l.IDs, a.v)
			}
		}
	}
	return l
}

// importSpec reports the specifier the import at i names: the string after
// from in import and export, after import itself, or as import()'s first
// argument. A property named from or import is no import.
func importSpec(f *file, i int) (string, bool) {
	t := f.ts[i]
	if t.k != kStr || t.v == "" {
		return "", false
	}
	prev := f.at(i - 1)
	switch {
	case prev.id("from") && !f.at(i-2).p(".") && !f.at(i-2).p("?."):
	case prev.id("import") && !f.at(i-2).p("."):
	case prev.p("(") && f.at(i-2).id("import") && !f.at(i-3).p(".") && (f.at(i+1).p(")") || f.at(i+1).p(",")):
	default:
		return "", false
	}
	return t.v, true
}

// Listed returns the files of the chunks the runtime's id maps list,
// named as the runtime names them. A chunk no map lists is named only
// when a script requests it: see Chunks. A name starts with the
// runtime's public path when the runtime sets it to a string, and is
// otherwise relative to it.
func (l Loads) Listed() []string { return l.names(nil, true) }

// Chunks returns the file names the runtime gives the chunks of ids,
// which other scripts request, written as Listed writes them. Each call
// returns only the names for the ids it is given, so a caller that finds
// ids incrementally can ask once for each.
func (l Loads) Chunks(ids []string) []string { return l.names(ids, false) }

func (l Loads) names(ids []string, listed bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range l.namers {
		for _, name := range expand(c, l.public, ids, listed) {
			if !seen[name] && len(out) < maxChunks {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// Runtime reports whether the script names chunk files by id.
func (l Loads) Runtime() bool { return len(l.namers) > 0 }

var (
	scriptName   = regexp.MustCompile(`^(?:https?://[A-Za-z0-9.\-:\[\]]+)?/?[A-Za-z0-9_\-.~@%+\[\]/]{0,300}\.m?js(?:\?[^"'\s]{0,200})?$`)
	quotedScript = regexp.MustCompile(`["']((?:https?://[A-Za-z0-9.\-:\[\]]+)?/?[A-Za-z0-9_\-.~@%+\[\]/]{1,300}\.m?js)["']`)
)

// scriptNames returns the script files a string is, or names as JSON
// inside it.
func scriptNames(s string) []string {
	if scriptName.MatchString(s) {
		if !servedFile(s) {
			return nil
		}
		return []string{s}
	}
	if !strings.Contains(s, ".js") || !strings.ContainsAny(s, "\"'") {
		return nil
	}
	var out []string
	for _, m := range quotedScript.FindAllStringSubmatch(s, maxChunks) {
		if servedFile(m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// servedFile reports whether a script name is one a site serves: it has
// a name before its extension and is not a source path of an installed
// package.
func servedFile(s string) bool {
	s, _, _ = strings.Cut(s, "?")
	base := s[strings.LastIndex(s, "/")+1:]
	return !strings.HasPrefix(base, ".") && !strings.Contains(s, "node_modules/")
}

func isScriptName(s string) bool {
	s, _, _ = strings.Cut(s, "?")
	return strings.HasSuffix(s, ".js") || strings.HasSuffix(s, ".mjs")
}

// namer reports whether a chain names a chunk by id: it reads an id map,
// or it is the value returned by the runtime's chunk file name function
// (X.u = e => ..., X.u = function(e){return ...}), which reads only the
// id. A string, a name and ".js" elsewhere can be any script's.
func namer(f *file, c []piece, start int) bool {
	ids := false
	for _, p := range c {
		if p.kind == 'm' {
			return true
		}
		ids = ids || p.kind == 'i'
	}
	return ids && namesChunks(f, start)
}

// namesChunks reports whether the expression at start is the value X.u's
// function returns.
func namesChunks(f *file, start int) bool {
	j := start - 1
	switch {
	case f.at(j).p("=>"):
		j--
		if f.at(j).p(")") {
			j = int(f.pair[j])
			if j < 0 {
				return false
			}
		}
		j--
	case f.at(j).id("return") && f.at(j-1).p("{") && f.at(j-2).p(")"):
		open := int(f.pair[j-2])
		if open < 0 || !f.at(open-1).id("function") {
			return false
		}
		j = open - 2
	default:
		return false
	}
	return f.at(j).p("=") && f.at(j-1).id("u") && f.at(j-2).p(".")
}

// publicPaths returns the public paths a runtime sets to a string:
// r.p = "/x/".
func publicPaths(f *file) map[string]string {
	out := map[string]string{}
	for i := 2; i+2 < len(f.ts); i++ {
		if f.ts[i].id("p") && f.ts[i-1].p(".") && f.ts[i-2].k == kID && f.ts[i+1].p("=") && f.ts[i+2].k == kStr && !f.at(i+3).p("+") {
			out[f.ts[i-2].v] = f.ts[i+2].v
		}
	}
	return out
}

// piece is one operand of a runtime's chunk name expression.
type piece struct {
	kind     byte   // 's' string, 'i' the id, 'p' the public path, 'm' a map
	s        string // a string, or the public path's object
	m        []pair // a map's entries, in order
	byKey    map[string]string
	idx      string // the name a map is indexed with
	fallback string // the map's fallback: m[id] || fallback
}

type pair struct{ k, v string }

// chainBack reads the concatenation that ends at the string at end, back
// to its start. It returns its pieces in order and its start, or nil if
// any piece is of a kind no runtime writes.
func chainBack(f *file, end int) ([]piece, int) {
	var rev []piece
	start := end
	for j := end; len(rev) < 32; {
		p, s := pieceAt(f, j)
		if s < 0 {
			return nil, -1
		}
		rev = append(rev, p)
		start = s
		if !f.at(s - 1).p("+") {
			break
		}
		j = s - 2
	}
	out := make([]piece, len(rev))
	for i, p := range rev {
		out[len(rev)-1-i] = p
	}
	return out, start
}

// pieceAt reads the operand that ends at j and returns it with its start,
// or -1 if no runtime writes such an operand.
func pieceAt(f *file, j int) (piece, int) {
	t := f.at(j)
	switch {
	case t.k == kStr:
		return piece{kind: 's', s: t.v}, j
	case t.k == kID && f.at(j-1).p(".") && f.at(j-2).k == kID:
		if t.v != "p" {
			return piece{}, -1
		}
		return piece{kind: 'p', s: f.at(j - 2).v}, j - 2
	case t.k == kID && !beforeRegex[t.v]:
		return piece{kind: 'i', s: t.v}, j
	case t.p("]"):
		return lookupAt(f, j)
	case t.p(")"):
		// (m[id] || id), with the map itself optionally in parentheses
		open := int(f.pair[j])
		if open < 0 || j-open < 4 || f.at(j-1).k != kID || !f.at(j-2).p("||") {
			return piece{}, -1
		}
		p, start := lookupAt(f, j-3)
		if start != open+1 {
			return piece{}, -1
		}
		p.fallback = f.at(j - 1).v
		return p, open
	}
	return piece{}, -1
}

// lookupAt reads {k: v, ...}[id] or ({...})[id] ending at j.
func lookupAt(f *file, j int) (piece, int) {
	open := int(f.pair[j])
	if !f.at(j).p("]") || open < 0 || open != j-2 || f.at(j-1).k != kID {
		return piece{}, -1
	}
	shut := open - 1
	wrapped := f.at(shut).p(")")
	if wrapped {
		shut--
	}
	if !f.at(shut).p("}") || f.pair[shut] < 0 {
		return piece{}, -1
	}
	lo := int(f.pair[shut])
	m, ok := mapAt(f, lo, shut)
	if !ok {
		return piece{}, -1
	}
	start := lo
	if wrapped {
		if !f.at(lo - 1).p("(") {
			return piece{}, -1
		}
		start = lo - 1
	}
	byKey := make(map[string]string, len(m))
	for _, e := range m {
		if _, dup := byKey[e.k]; !dup {
			byKey[e.k] = e.v // the first wins, as in the linear lookup
		}
	}
	return piece{kind: 'm', m: m, byKey: byKey, idx: f.at(j - 1).v}, start
}

// mapAt reads an object mapping keys (numbers, strings or names) to
// strings, between the braces at lo and hi.
func mapAt(f *file, lo, hi int) ([]pair, bool) {
	var out []pair
	for i := lo + 1; i < hi; i += 4 {
		k, colon, v := f.at(i), f.at(i+1), f.at(i+2)
		if k.k != kNum && k.k != kStr && k.k != kID || !colon.p(":") || v.k != kStr || len(out) >= maxChunks {
			return nil, false
		}
		out = append(out, pair{k.v, v.v})
		if next := f.at(i + 3); !next.p(",") && i+3 != hi {
			return nil, false
		}
	}
	return out, len(out) > 0
}

// expand returns the name a chain gives each chunk: those in extra, which
// are requested elsewhere, and, if listed, those its maps list.
func expand(chain []piece, public map[string]string, extra []string, listed bool) []string {
	var ids []string
	seen := map[string]bool{}
	for _, id := range extra {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, p := range chain {
		if p.kind != 'm' || !listed {
			continue
		}
		for _, e := range p.m {
			if !seen[e.k] {
				seen[e.k] = true
				ids = append(ids, e.k)
			}
		}
	}
	var out []string
	for _, id := range ids {
		if name, ok := nameFor(chain, public, id); ok {
			out = append(out, name)
		}
	}
	return out
}

// nameFor returns the name a chain gives chunk id, as the runtime builds
// it: the id where the chain reads the id, a map entry, or its fallback.
func nameFor(chain []piece, public map[string]string, id string) (string, bool) {
	var b strings.Builder
	idName := ""
	for i, p := range chain {
		switch p.kind {
		case 's':
			b.WriteString(p.s)
		case 'p':
			if i != 0 {
				return "", false
			}
			b.WriteString(public[p.s]) // "" if unknown: the name is relative to it
		case 'i':
			if idName != "" && p.s != idName {
				return "", false
			}
			idName = p.s
			b.WriteString(id)
		case 'm':
			if idName != "" && p.idx != idName {
				return "", false
			}
			idName = p.idx
			v, ok := p.byKey[id]
			switch {
			case ok:
				b.WriteString(v)
			case p.fallback == p.idx:
				b.WriteString(id)
			default:
				return "", false // the runtime would write "undefined"
			}
		}
	}
	name := b.String()
	return name, name != "" && !strings.Contains(name, "//")
}
