package fetch

import (
	"context"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// document holds the script-related parts of a page's HTML: external
// scripts, inline code and the base URL.
type document struct {
	base    *url.URL
	srcs    []string // script URLs, as written
	inlines []string // inline script code
	maps    []string // import maps, as written
	forms   []form   // forms, as written
}

// form is a form's action and method as written in the page.
type form struct{ action, method string }

// maxForms bounds the forms read from one page.
const maxForms = 256

// readHTML extracts a page's scripts as a browser's parser would find
// them, in linear time. It stops early when ctx ends.
func readHTML(ctx context.Context, body string, at *url.URL) document {
	d := document{base: at}
	z := html.NewTokenizer(strings.NewReader(body))
	code := false    // inside a script element whose text is code
	mapText := false // inside an import map
	for n := 0; ; n++ {
		if n%1024 == 0 && ctx.Err() != nil {
			return d
		}
		switch z.Next() {
		case html.ErrorToken:
			return d // EOF or unparseable input
		case html.TextToken:
			switch s := string(z.Text()); {
			case strings.TrimSpace(s) == "":
			case code:
				d.inlines = append(d.inlines, s)
			case mapText && len(d.maps) < maxMaps:
				d.maps = append(d.maps, s)
			}
		case html.EndTagToken:
			code, mapText = false, false
		case html.StartTagToken, html.SelfClosingTagToken:
			code, mapText = d.tag(z, at)
		case html.CommentToken, html.DoctypeToken:
		}
	}
}

// maxMaps bounds the import maps read from a page.
const maxMaps = 16

// tag records the script or base an element's start tag references. It
// reports whether the element's text is script code, or an import map.
func (d *document) tag(z *html.Tokenizer, at *url.URL) (code, importMap bool) {
	name, hasAttr := z.TagName()
	attrs := map[string]string{}
	for hasAttr {
		var k, v []byte
		k, v, hasAttr = z.TagAttr()
		if _, dup := attrs[string(k)]; !dup {
			attrs[string(k)] = string(v)
		}
	}
	switch string(name) {
	case "script":
		if typ := strings.ToLower(strings.TrimSpace(attrs["type"])); typ == "importmap" || typ == "importmap-shim" {
			return false, attrs["src"] == "" // an import map is written in the page
		}
		if !isCode(attrs["type"]) {
			return false, false
		}
		if src := strings.TrimSpace(attrs["src"]); src != "" {
			d.srcs = append(d.srcs, src)
			return false, false
		}
		return true, false
	case "link":
		if href := strings.TrimSpace(attrs["href"]); href != "" && loadsScript(attrs) {
			d.srcs = append(d.srcs, href)
		}
	case "form":
		if len(d.forms) < maxForms {
			d.forms = append(d.forms, form{strings.TrimSpace(attrs["action"]), strings.TrimSpace(attrs["method"])})
		}
	case "base":
		if href := strings.TrimSpace(attrs["href"]); href != "" && d.base == at {
			if b, err := at.Parse(href); err == nil {
				d.base = b
			}
		}
	}
	return false, false
}

// isCode reports whether a script type is one a browser executes.
func isCode(typ string) bool {
	typ = strings.ToLower(strings.TrimSpace(typ))
	// module-shim is a module the import map polyfill runs
	return typ == "" || typ == "module" || typ == "module-shim" || strings.Contains(typ, "javascript") || strings.Contains(typ, "ecmascript")
}

// loadsScript reports whether a link element loads a script: a
// modulepreload, or a preload or prefetch with as="script".
func loadsScript(attrs map[string]string) bool {
	rel := " " + strings.ToLower(attrs["rel"]) + " "
	return strings.Contains(rel, " modulepreload ") ||
		(strings.Contains(rel, " preload ") || strings.Contains(rel, " prefetch ")) && strings.EqualFold(attrs["as"], "script")
}

// formsScript writes the page's forms as markup in a string, which the
// resolver reads as it reads forms a script renders: each action resolved
// against the page's base, as a browser submits it. A form with no action
// submits to the page itself.
func formsScript(forms []form, base, page *url.URL) string {
	var b strings.Builder
	for _, f := range forms {
		from := base
		if f.action == "" {
			from = page // no action: the page itself, whatever the base
		}
		u, err := from.Parse(f.action)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" {
			continue // javascript:, mailto: and the like submit nowhere
		}
		u.User, u.Fragment = nil, ""
		method := "get"
		if m := strings.ToLower(f.method); m == "post" || m == "dialog" {
			method = m
		}
		if method == "dialog" {
			continue // closes a dialog, sends nothing
		}
		b.WriteString(`<form method="` + method + `" action="` + markupSafe.Replace(u.String()) + `"></form>`)
	}
	if b.Len() == 0 {
		return ""
	}
	return "document.body.innerHTML=`" + b.String() + "`;"
}

// markupSafe percent-encodes what would end the string or the attribute
// the address is written in.
var markupSafe = strings.NewReplacer("`", "%60", "\\", "%5C", "$", "%24", `"`, "%22", "<", "%3C", ">", "%3E")
