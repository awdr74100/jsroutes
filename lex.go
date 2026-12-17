package jsroutes

import (
	"encoding/binary"
	"strings"
	"unicode"
	"unicode/utf8"
)

// kind is a token's type.
type kind uint8

const (
	kStr kind = iota // a string: v is its value with escapes decoded
	kTpl             // a template: see parts
	kID              // an identifier or a keyword
	kNum             // a number
	kRe              // a regular expression
	kP               // punctuation: v
)

// tok is one token of a script. A template keeps its parts encoded in v
// (see encodeParts): a field of their own would make every token larger,
// and few tokens are templates.
type tok struct {
	k kind
	v string
}

// parts returns a template token's parts.
func (t tok) parts() []part {
	if t.k != kTpl {
		return nil
	}
	var out []part
	for s := t.v; len(s) > 0; {
		expr := s[0] == 1
		n, w := uvarint(s[1:])
		if w <= 0 || len(s)-1-w < n {
			break // not written by encodeParts
		}
		start := 1 + w
		out = append(out, part{expr: expr, s: s[start : start+n]})
		s = s[start+n:]
	}
	return out
}

// uvarint reads a varint at the start of s, as [binary.Uvarint] reads one
// from bytes, and its width; a width of 0 says there is none, or one
// longer than any string.
func uvarint(s string) (int, int) {
	x := 0
	for i := 0; i < len(s) && i < 5; i++ { // 5 bytes hold 35 bits: any length of a string here
		c := s[i]
		x |= int(c&0x7f) << (7 * i)
		if c < 0x80 {
			return x, i + 1
		}
	}
	return 0, 0
}

// encodeParts writes parts as one string: for each, a byte saying whether
// it is an expression, its length as a varint, and its text.
func encodeParts(parts []part) string {
	var b strings.Builder
	var n [binary.MaxVarintLen64]byte
	for _, p := range parts {
		if p.expr {
			b.WriteByte(1)
		} else {
			b.WriteByte(0)
		}
		b.Write(n[:binary.PutUvarint(n[:], uint64(len(p.s)))])
		b.WriteString(p.s)
	}
	return b.String()
}

// part is a piece of a template: literal text, or the source of a ${}
// expression.
type part struct {
	expr bool
	s    string
}

func (t tok) is(k kind, v string) bool { return t.k == k && t.v == v }
func (t tok) p(v string) bool          { return t.k == kP && t.v == v }
func (t tok) id(v string) bool         { return t.k == kID && t.v == v }

// puncts are the multi-character punctuators, longest first, so the first
// match is the right one.
var puncts = []string{
	">>>=", "...", "===", "!==", "**=", "<<=", ">>=", ">>>", "&&=", "||=", "??=",
	"?.", "==", "!=", "<=", ">=", "=>", "++", "--", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=",
	"&&", "||", "??", "**", "<<", ">>",
}

// beforeRegex are the keywords after which a slash starts a regular
// expression rather than a division.
var beforeRegex = map[string]bool{
	"return": true, "typeof": true, "case": true, "do": true, "else": true, "in": true, "of": true, "new": true,
	"delete": true, "void": true, "throw": true, "instanceof": true, "yield": true, "await": true,
}

// lex splits a script into at most limit tokens. It never fails:
// unreadable input is skipped, an unclosed string ends at its line, and an
// unclosed template or comment ends at the end of the script. Each byte is
// read a bounded number of times, whatever the input.
func lex(src string, limit int) []tok {
	return lexUntil(src, limit, nil)
}

// lexUntil is lex, stopping early where stop, asked every few thousand
// tokens, says to: a script of megabytes is read within a deadline.
func lexUntil(src string, limit int, stop func() bool) []tok {
	// real bundles average about one token per three bytes; growing from
	// empty would copy the slice some twenty times on a large bundle
	out := make([]tok, 0, min(len(src)/3+16, limit))
	i, n := 0, len(src)
	for i < n && len(out) < limit {
		if stop != nil && len(out)&4095 == 4095 && stop() {
			return out
		}
		if j, skip := skipped(src, i); skip {
			if j < 0 {
				return out
			}
			i = j
			continue
		}
		t, j := next(src, i, out)
		if j <= i {
			j = i + 1
		}
		if t.k != kNone {
			out = append(out, t)
		}
		i = j
	}
	return out
}

// kNone marks a byte that produces no token.
const kNone kind = 255

// skipped reports whether i starts whitespace or a comment, and where it
// ends: -1 if it runs to the end of the script.
func skipped(src string, i int) (int, bool) {
	switch c := src[i]; {
	case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v':
		return i + 1, true
	case strings.HasPrefix(src[i:], "//") || strings.HasPrefix(src[i:], "<!--") || i == 0 && strings.HasPrefix(src, "#!"):
		j := strings.IndexByte(src[i:], '\n')
		if j < 0 {
			return -1, true
		}
		return i + j, true
	case strings.HasPrefix(src[i:], "/*"):
		j := strings.Index(src[i+2:], "*/")
		if j < 0 {
			return -1, true
		}
		return i + j + 4, true
	}
	return i, false
}

// next reads the token at i, given the tokens before it, and returns where
// it ends.
func next(src string, i int, out []tok) (tok, int) {
	c := src[i]
	switch {
	case c == '"' || c == '\'':
		s, j := quoted(src, i+1, c)
		return tok{k: kStr, v: s}, j
	case c == '`':
		parts, j := template(src, i+1, 0)
		if len(parts) == 1 && !parts[0].expr {
			// no substitutions: a string in backquotes, as minifiers write every
			// string
			return tok{k: kStr, v: parts[0].s}, j
		}
		if len(parts) == 0 {
			return tok{k: kStr}, j
		}
		return tok{k: kTpl, v: encodeParts(parts)}, j
	case c == '/' && regexMayStart(out):
		return tok{k: kRe}, regexEnd(src, i+1)
	}
	r, size := utf8.DecodeRuneInString(src[i:])
	if c == '#' && i+1 < len(src) {
		// a private name, #base: one name, read like this.base
		if r2, _ := utf8.DecodeRuneInString(src[i+1:]); identStart(r2) {
			r, size = r2, 1+utf8.RuneLen(r2)
		}
	}
	switch {
	case identStart(r):
		j := i + size
		for j < len(src) {
			r, size := utf8.DecodeRuneInString(src[j:])
			if !identPart(r) {
				break
			}
			j += size
		}
		return tok{k: kID, v: src[i:j]}, j
	case r >= utf8.RuneSelf:
		return tok{k: kNone}, i + size // non-ASCII space or mark: no token
	case c >= '0' && c <= '9':
		j := i + 1
		for j < len(src) && (isWord(src[j]) || src[j] == '.') {
			j++
		}
		return tok{k: kNum, v: src[i:j]}, j
	}
	for _, q := range puncts {
		if strings.HasPrefix(src[i:], q) {
			return tok{k: kP, v: q}, i + len(q)
		}
	}
	return tok{k: kP, v: src[i : i+1]}, i + 1
}

// quoted reads a string starting just past its quote. It returns the value,
// with each escape decoded where it stands for a character, and the end.
func quoted(src string, i int, q byte) (string, int) {
	var b strings.Builder
	n := len(src)
	start := i
	plain := true
	for i < n && src[i] != q && src[i] != '\n' {
		if src[i] == '\\' && i+1 < n {
			if plain {
				b.WriteString(src[start:i])
				plain = false
			}
			i++
			i = unescape(&b, src, i)
			continue
		}
		if !plain {
			b.WriteByte(src[i])
		}
		i++
	}
	if plain {
		return unmarked(src[start:i]), i + 1
	}
	return unmarked(b.String()), i + 1
}

// unmark replaces the bytes this package uses to mark unknown values (see
// unknown) with U+FFFD, so a script's own such characters are never taken
// for a mark.
func unmark(r rune) rune {
	if r <= 3 {
		return utf8.RuneError
	}
	return r
}

func unmarked(s string) string {
	if !strings.ContainsAny(s, "\x00\x01\x02\x03") {
		return s
	}
	return strings.Map(unmark, s)
}

// unescape writes the character the escape at i stands for, and returns
// where the escape ends.
func unescape(b *strings.Builder, src string, i int) int {
	switch c := src[i]; c {
	case 'n':
		b.WriteByte('\n')
	case 't':
		b.WriteByte('\t')
	case 'r':
		b.WriteByte('\r')
	case 'f':
		b.WriteByte('\f')
	case 'v':
		b.WriteByte('\v')
	case 'b':
		b.WriteByte('\b')
	case '0':
		b.WriteRune(utf8.RuneError) // NUL or a legacy octal escape: never part of an address
	case 'u', 'x':
		if r, j, ok := hexEscape(src, i); ok {
			b.WriteRune(r) // a decoded mark byte is unmarked with the rest of the string
			return j
		}
		b.WriteByte(c)
	case '\n':
	default:
		b.WriteByte(c)
	}
	return i + 1
}

// hexEscape decodes \xHH, \uHHHH or \u{H...} starting at the letter at i.
func hexEscape(src string, i int) (rune, int, bool) {
	digits := 2
	j := i + 1
	if src[i] == 'u' {
		digits = 4
		if j < len(src) && src[j] == '{' {
			k := strings.IndexByte(src[j:], '}')
			if k < 2 || k > 7 {
				return 0, 0, false
			}
			r, ok := hexValue(src[j+1 : j+k])
			return r, j + k + 1, ok && utf8.ValidRune(r)
		}
	}
	if j+digits > len(src) {
		return 0, 0, false
	}
	r, ok := hexValue(src[j : j+digits])
	return r, j + digits, ok
}

func hexValue(s string) (rune, bool) {
	var r rune
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			r = r*16 + rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r*16 + rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r*16 + rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// maxNest limits how deep nested templates are parsed. Beyond it, a
// template is skipped to its next backtick: scripts can nest templates
// without limit, and one recursive call per level would overflow the
// stack.
const maxNest = 32

// template reads a template starting just past its backtick, returning its
// parts and its end. Expression sources are kept and parsed only when
// their value is needed.
func template(src string, i, depth int) ([]part, int) {
	var parts []part
	var b strings.Builder
	n := len(src)
	for i < n && src[i] != '`' {
		switch {
		case src[i] == '\\' && i+1 < n:
			i = unescape(&b, src, i+1)
		case strings.HasPrefix(src[i:], "${"):
			parts = append(parts, part{s: unmarked(b.String())})
			b.Reset()
			end := exprEnd(src, i+2, depth)
			parts = append(parts, part{expr: true, s: src[i+2 : min(end, n)]})
			i = end + 1
		default:
			b.WriteByte(src[i])
			i++
		}
	}
	parts = append(parts, part{s: unmarked(b.String())})
	return parts, i + 1
}

// exprEnd returns the brace that closes a template expression starting at
// i, skipping strings, templates and braces inside it.
func exprEnd(src string, i, depth int) int {
	braces, n := 1, len(src)
	last := i - 1 // the last character that is not space, for telling a regex from division
	for ; i < n; i++ {
		c := src[i]
		if c == '/' {
			if j, l, skipped := slashSkips(src, i, last); skipped {
				i, last = j, l
				continue
			}
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			last = i
		}
		switch c {
		case '{':
			braces++
		case '}':
			braces--
			if braces == 0 {
				return i
			}
		case '"', '\'':
			i++
			for i < n && src[i] != c && src[i] != '\n' {
				if src[i] == '\\' {
					i++
				}
				i++
			}
		case '`':
			if depth >= maxNest {
				k := strings.IndexByte(src[i+1:], '`')
				if k < 0 {
					return n
				}
				i += k + 1
				break
			}
			_, j := template(src, i+1, depth+1)
			i = j - 1
			last = i
		}
	}
	return n
}

// slashSkips skips what a slash at i starts, if it is a comment or a
// regular expression, whose quotes start no string: /"/g. It returns the
// last byte skipped and the last byte that is code: a regex's end, or for
// a comment, what came before it.
func slashSkips(src string, i, last int) (int, int, bool) {
	if i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
		return commentEnd(src, i) - 1, last, true
	}
	if slashStartsRegex(src, last) {
		j := regexEnd(src, i+1) - 1
		return j, j, true
	}
	return i, last, false
}

// commentEnd returns where the comment starting at i ends.
func commentEnd(src string, i int) int {
	if src[i+1] == '/' {
		if k := strings.IndexByte(src[i:], '\n'); k >= 0 {
			return i + k
		}
		return len(src)
	}
	if k := strings.Index(src[i+2:], "*/"); k >= 0 {
		return i + 2 + k + 2
	}
	return len(src)
}

// slashStartsRegex reports whether a slash after the character at last
// starts a regular expression, as regexMayStart says for tokens: at the
// start, after an operator or an opening bracket, or after a keyword such
// as return.
func slashStartsRegex(src string, last int) bool {
	if last < 0 {
		return true
	}
	c := src[last]
	switch {
	case c == ')' || c == ']' || c == '}' || c == '"' || c == '\'' || c == '`':
		return false
	case (c == '+' || c == '-') && last > 0 && src[last-1] == c:
		return false // i++ / 2
	case isWord(c):
		k := last
		for k >= 0 && isWord(src[k]) {
			k--
		}
		return beforeRegex[src[k+1:last+1]]
	}
	return true
}

// regexMayStart reports whether a slash after out starts a regular
// expression: at the start, after punctuation that does not close a value,
// or after a keyword such as return, which is not itself a value.
func regexMayStart(out []tok) bool {
	if len(out) == 0 {
		return true
	}
	switch t := out[len(out)-1]; t.k {
	case kP:
		// a value ends at a closing bracket, and at ++ or --: a++ / 2
		return t.v != ")" && t.v != "]" && t.v != "}" && t.v != "++" && t.v != "--"
	case kID:
		return beforeRegex[t.v]
	default:
		return false
	}
}

// regexEnd returns the end of a regular expression that starts just
// before i, flags included. An expression not closed on its line ends
// there.
func regexEnd(src string, i int) int {
	n := len(src)
	class := false
	for i < n && src[i] != '\n' {
		switch src[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if !class {
				i++
				for i < n && isWord(src[i]) {
					i++
				}
				return i
			}
		}
		i++
	}
	return i
}

func identStart(r rune) bool {
	return r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= utf8.RuneSelf && unicode.IsLetter(r)
}

func identPart(r rune) bool {
	return identStart(r) || r >= '0' && r <= '9' || r >= utf8.RuneSelf && (unicode.IsDigit(r) || unicode.In(r, unicode.Mn, unicode.Mc, unicode.Pc))
}

func isWord(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
