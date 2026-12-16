// Package literal extracts literal route paths from a script: strings
// that start with a slash and look like a route, excluding static assets
// and system file paths.
package literal

import (
	"regexp"
	"strings"
)

var (
	path = regexp.MustCompile("[\"'`](/[A-Za-z0-9_\\-.~%/{}:$@!*+,;=?&#]{1,200})[\"'`]")
	// hosted is a URL whose host is written but whose port, or a part
	// after a dot, is filled in at run time - http://localhost:${port}/api/x
	// - whose path is written whole. A host filled in whole names another
	// service altogether.
	hosted  = regexp.MustCompile("`https?://[A-Za-z0-9.-]*[A-Za-z0-9-][.:]\\$\\{[^}]*\\}[A-Za-z0-9.:-]*(/[A-Za-z0-9_\\-.~%/{}:$@!*+,;=?&#]{1,200})`")
	static  = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|svg|ico|webp|avif|bmp|css|map|woff2?|ttf|otf|eot|mp4|webm|mp3|wav|pdf|js|mjs)$`)
	route   = regexp.MustCompile(`^(/[A-Za-z0-9_.~-]*[A-Za-z]{2}[A-Za-z0-9_.~-]*|/\{x\}|/[A-Za-z0-9_.~-]+)+/?$`)
	notPath = regexp.MustCompile(`(^|/)\.\.?(/|$)|^/(proc|etc|usr|dev|sys|bin|sbin|lib|lib64|opt|root)(/|$)`)
	filled  = regexp.MustCompile(`\$\{[^}]*\}`)
	// named matches the placeholder segments generated clients and
	// routers write, such as {petId}, {{id}} and :id.
	named   = regexp.MustCompile(`^(\{\{?[A-Za-z_][\w-]*\}?\}|:[A-Za-z_]\w*)$`)
	letters = regexp.MustCompile(`[A-Za-z]{2}`) // a route contains a word
)

// Paths returns the literal route paths in src, deduplicated, in source
// order. Template substitutions ${...} and placeholders written {name},
// :name or {{name}} become {x}.
func Paths(src string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range append(path.FindAllStringSubmatch(src, -1), hosted.FindAllStringSubmatch(src, -1)...) {
		p, _, _ := strings.Cut(filled.ReplaceAllString(m[1], "{x}"), "?")
		p, _, _ = strings.Cut(p, "#")
		p = placeholders(p)
		if len(p) < 2 || strings.HasPrefix(p, "//") || static.MatchString(p) || !route.MatchString(p) || !letters.MatchString(strings.ReplaceAll(p, "{x}", "")) || notPath.MatchString(p) || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// placeholders replaces each placeholder segment with {x}.
func placeholders(p string) string {
	if !strings.ContainsAny(p, "{:") {
		return p
	}
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if named.MatchString(seg) {
			segs[i] = "{x}"
		}
	}
	return strings.Join(segs, "/")
}
