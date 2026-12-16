package fetch

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// ImportMap is what a page's import maps say a module specifier loads:
// <script type="importmap"> (or importmap-shim, for the polyfill), merged
// in page order with the first entry for a specifier kept, as browsers
// merge them. It is resolved as the HTML standard resolves a specifier:
// the scope whose prefix the importing script's URL starts with, longest
// first, then the top-level imports; an exact key, then the longest key
// ending in "/" the specifier starts with.
type ImportMap struct {
	imports map[string]string
	scopes  []scope // longest prefix first
}

type scope struct {
	prefix  string
	imports map[string]string
}

// maxMapEntries bounds the entries kept from a page's import maps.
const maxMapEntries = 10000

// add merges an import map's JSON into m. Keys and addresses that look
// like URLs are resolved against base; an address that is not a URL, or
// a map that is not JSON, is skipped, as a browser skips it.
func (m *ImportMap) add(text string, base *url.URL) {
	var raw struct {
		Imports map[string]string            `json:"imports"`
		Scopes  map[string]map[string]string `json:"scopes"`
	}
	if json.Unmarshal([]byte(text), &raw) != nil {
		return
	}
	if m.imports == nil {
		m.imports = map[string]string{}
	}
	m.merge(m.imports, raw.Imports, base)
	for prefix, imports := range raw.Scopes {
		p, ok := asURL(prefix, base)
		if !ok {
			continue
		}
		i := slices.IndexFunc(m.scopes, func(s scope) bool { return s.prefix == p })
		if i < 0 {
			m.scopes = append(m.scopes, scope{prefix: p, imports: map[string]string{}})
			i = len(m.scopes) - 1
		}
		m.merge(m.scopes[i].imports, imports, base)
	}
	sort.SliceStable(m.scopes, func(i, j int) bool { return len(m.scopes[i].prefix) > len(m.scopes[j].prefix) })
}

func (m *ImportMap) merge(into, from map[string]string, base *url.URL) {
	keys := make([]string, 0, len(from))
	for k := range from {
		keys = append(keys, k)
	}
	sort.Strings(keys) // the same entries kept whatever order JSON gave
	for _, k := range keys {
		if m.size() >= maxMapEntries {
			return
		}
		key := normalizeKey(k, base)
		addr, ok := asURL(from[k], base)
		if key == "" || !ok || strings.HasSuffix(key, "/") && !strings.HasSuffix(addr, "/") {
			continue
		}
		if _, seen := into[key]; !seen {
			into[key] = addr
		}
	}
}

func (m *ImportMap) size() int {
	n := len(m.imports)
	for _, s := range m.scopes {
		n += len(s.imports)
	}
	return n
}

// addresses returns the files the map names, each once: the addresses of
// its exact keys, top level first, in key order. A key ending in "/" maps
// a directory, which names no file.
func (m *ImportMap) addresses() []string {
	var out []string
	seen := map[string]bool{}
	add := func(imports map[string]string) {
		keys := make([]string, 0, len(imports))
		for k := range imports {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if a := imports[k]; !strings.HasSuffix(k, "/") && !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	add(m.imports)
	for _, s := range m.scopes {
		add(s.imports)
	}
	return out
}

// Resolve returns the URL spec loads when imported by the script at
// referrer, if the import map maps it.
func (m *ImportMap) Resolve(spec, referrer string) (string, bool) {
	if m == nil || len(m.imports)+len(m.scopes) == 0 {
		return "", false
	}
	ref, err := url.Parse(referrer)
	if err != nil {
		return "", false
	}
	ref.Fragment = ""
	key := spec
	if urlLike(spec) {
		u, err := ref.Parse(spec)
		if err != nil {
			return "", false
		}
		key = u.String()
	}
	at := ref.String()
	for _, s := range m.scopes {
		if strings.HasPrefix(at, s.prefix) {
			if addr, ok := match(s.imports, key); ok {
				return addr, true
			}
		}
	}
	return match(m.imports, key)
}

// match finds key in imports: exactly, or under the longest key ending in
// "/" that it starts with, the rest appended to that key's address.
func match(imports map[string]string, key string) (string, bool) {
	if addr, ok := imports[key]; ok {
		return addr, true
	}
	best := ""
	for k := range imports {
		if strings.HasSuffix(k, "/") && strings.HasPrefix(key, k) && len(k) > len(best) {
			best = k
		}
	}
	if best == "" {
		return "", false
	}
	return imports[best] + key[len(best):], true
}

// urlLike reports whether a specifier is a URL or a path, which resolve
// against the importer, rather than a bare name.
func urlLike(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || hasScheme.MatchString(s)
}

var hasScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

func normalizeKey(k string, base *url.URL) string {
	if k == "" {
		return ""
	}
	if urlLike(k) {
		u, ok := asURL(k, base)
		if !ok {
			return ""
		}
		return u
	}
	return k
}

// asURL resolves a URL-like string against base, without its fragment.
func asURL(s string, base *url.URL) (string, bool) {
	if !urlLike(s) {
		return "", false
	}
	u, err := base.Parse(s)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}
	u.Fragment = ""
	return u.String(), true
}
