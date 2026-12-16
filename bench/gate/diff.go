package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// An outcome is one input read by both binaries, and how they differ.
type outcome struct {
	name     string
	old, new run
	removed  []string // lines OLD printed and NEW did not, not allowed
	allowed  []string // the same, allowed by allow-removed.txt, with the reason
	added    []string // lines NEW printed and OLD did not
	slow     bool
}

// failed says whether this input fails the gate. A crash of OLD alone does not.
func (o *outcome) failed() bool {
	return o.new.failed() || len(o.removed) > 0 || o.slow
}

// tooSlow: NEW took more than twice OLD's time, and more than a second.
func tooSlow(oldT, newT time.Duration) bool {
	return newT > 2*oldT && newT > time.Second
}

// relative cuts a page's origin from the URLs printed, so that a route reads
// the same whatever port its page was served on.
func relative(recs map[string]record, origin string) map[string]record {
	if origin == "" {
		return recs
	}
	out := make(map[string]record, len(recs))
	for _, r := range recs {
		if u, ok := strings.CutPrefix(r.url, origin); ok && (u == "" || strings.HasPrefix(u, "/")) {
			r.url = u
			if r.url == "" {
				r.url = "/"
			}
		}
		out[r.line()] = r
	}
	return out
}

// compare fills in what OLD printed and NEW did not, and the other way round.
// A route OLD printed is kept where NEW prints its URL with the same method,
// or with a method where OLD printed none, of any kind: a literal NEW
// resolves into a route with its method is no loss.
func compare(name string, oldRun, newRun run, allow allowList) *outcome {
	// a time is compared with OLD's only where OLD finished: a crash is quick
	o := &outcome{name: name, old: oldRun, new: newRun, slow: !oldRun.failed() && tooSlow(oldRun.time, newRun.time)}
	methods := map[string]map[string]bool{} // NEW's methods by URL
	for _, r := range newRun.records {
		if methods[r.url] == nil {
			methods[r.url] = map[string]bool{}
		}
		methods[r.url][r.method] = true
	}
	for line, r := range oldRun.records {
		if _, ok := newRun.records[line]; ok {
			continue
		}
		if m := methods[r.url]; m[r.method] || r.method == "" && len(m) > 0 {
			continue // the same route, of another kind or now with its method
		}
		if why, ok := allow.allows(name, r); ok {
			o.allowed = append(o.allowed, line+"  ("+why+")")
		} else {
			o.removed = append(o.removed, line)
		}
	}
	for line := range newRun.records {
		if _, ok := oldRun.records[line]; !ok {
			o.added = append(o.added, line)
		}
	}
	sort.Strings(o.removed)
	sort.Strings(o.allowed)
	sort.Strings(o.added)
	return o
}

// allowList holds the removals a change makes on purpose, by input and line:
//
//	INPUT<TAB>METHOD URL<TAB>reason
//
// METHOD URL is a record's line without its kind, which allows it of any
// kind; with the kind, it allows that one alone.
type allowList map[string]map[string]string

func (a allowList) allows(input string, r record) (string, bool) {
	lines := a[input]
	if why, ok := lines[r.line()]; ok {
		return why, true
	}
	why, ok := lines[strings.TrimSuffix(r.line(), " "+r.kind)]
	return why, ok
}

func loadAllowList(path string) (allowList, error) {
	a := allowList{}
	text, err := lines(path)
	for n, line := range text {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "" || f[1] == "" || strings.TrimSpace(f[2]) == "" {
			return nil, fmt.Errorf("%s:%d: want INPUT<TAB>METHOD URL<TAB>reason", path, n+1)
		}
		if a[f[0]] == nil {
			a[f[0]] = map[string]string{}
		}
		a[f[0]][f[1]] = f[2]
	}
	return a, err
}

// lines reads a small text file; a missing one has no lines.
func lines(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n"), nil
}
