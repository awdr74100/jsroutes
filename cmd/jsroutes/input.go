package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/awdr74100/jsroutes"
)

// pageStream streams the pages to read: -u, then -l, or standard input
// when neither is given. It closes the channel when the input ends or ctx
// is done, and sends read errors on errs.
func (c *config) pageStream(ctx context.Context, stdin io.Reader, errs chan<- error) <-chan string {
	out := make(chan string)
	go func() {
		defer close(out)
		seen := map[string]bool{}
		send := func(p string) bool {
			if seen[p] {
				return true // read a duplicate page once
			}
			if len(seen) < maxSeenPages {
				seen[p] = true
			}
			select {
			case out <- p:
				return true
			case <-ctx.Done():
				return false
			}
		}
		for _, p := range c.pages {
			if !send(p) {
				return
			}
		}
		var r io.Reader
		source := "standard input"
		switch {
		case c.listFile == "-":
			r = stdin
		case c.listFile != "":
			source = c.listFile
			f, err := os.Open(c.listFile)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = f.Close() }() // read-only: a close error loses nothing
			r = f
		case len(c.pages) == 0:
			r = stdin
		default:
			return
		}
		for line := range lines(ctx, r, source, errs) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") && !send(line) {
				return
			}
		}
	}()
	return out
}

// lines streams the lines of r, stripping a leading byte order mark,
// until r or ctx ends. A read blocked on a pipe is abandoned on cancel so
// it cannot hold up an interrupted run.
func lines(ctx context.Context, r io.Reader, source string, errs chan<- error) <-chan string {
	read := make(chan string)
	go func() {
		defer close(read)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64<<10), maxLine)
		for first := true; sc.Scan(); first = false {
			line := sc.Text()
			if first {
				line = strings.TrimPrefix(line, "\uFEFF")
			}
			select {
			case read <- line:
			case <-ctx.Done():
				return
			}
		}
		if err := sc.Err(); err != nil {
			errs <- fmt.Errorf("%s: %w", source, err)
		}
	}()
	out := make(chan string)
	go func() {
		defer close(out)
		for {
			select {
			case line, ok := <-read:
				if !ok {
					return
				}
				select {
				case out <- line:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// local reads the scripts named by -f: files, scripts under directories,
// and standard input for "-". Unreadable inputs are reported to warn and
// skipped.
func (c *config) local(ctx context.Context, stdin io.Reader, warn func(error)) []jsroutes.Script {
	var out []jsroutes.Script
	for _, name := range c.files {
		if name != "-" {
			out = append(out, walk(name, warn)...)
			continue
		}
		b, err := readAll(ctx, stdin)
		if err != nil {
			warn(err)
			continue
		}
		if len(b) > maxScript {
			b = b[:maxScript]
			warn(fmt.Errorf("standard input: read only the first %d bytes", maxScript))
		}
		out = append(out, jsroutes.Script{URL: "stdin:/script.js", Source: string(b)})
	}
	return out
}

// readAll reads r up to one byte past maxScript, so callers can detect
// truncation. It returns when ctx ends rather than block on a pipe.
func readAll(ctx context.Context, r io.Reader) ([]byte, error) {
	type read struct {
		b   []byte
		err error
	}
	done := make(chan read, 1)
	go func() {
		b, err := io.ReadAll(io.LimitReader(r, maxScript+1))
		done <- read{b, err}
	}()
	select {
	case got := <-done:
		return got.b, got.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// walk reads a script, or every script under a directory, skipping the
// directories in skipped. A symlink to a directory is walked as that
// directory.
func walk(name string, warn func(error)) []jsroutes.Script {
	root := name
	if st, err := os.Stat(name); err == nil && st.IsDir() {
		if target, err := filepath.EvalSymlinks(name); err == nil {
			root = target
		}
	}
	var out []jsroutes.Script
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			warn(err)
		case d.IsDir() && p != root && skipped[d.Name()]:
			return filepath.SkipDir
		case d.IsDir() || p != root && !isScript(p):
		default:
			b, err := readFile(p, maxScript+1)
			if err != nil {
				warn(err)
				return nil
			}
			if len(b) > maxScript {
				b = b[:maxScript]
				warn(fmt.Errorf("%s: read only the first %d bytes", p, maxScript))
			}
			out = append(out, jsroutes.Script{URL: fileURL(p), Source: string(b)})
		}
		return nil
	})
	if err != nil {
		warn(err)
	}
	if len(out) == 0 {
		if st, statErr := os.Stat(root); statErr == nil && st.IsDir() {
			warn(fmt.Errorf("%s: no .js, .mjs or .cjs files: -f reads a build's output, not its source", name))
		}
	}
	return out
}

// fileURL returns name as an absolute file URL, the form scripts use to
// import each other: file:///C:/x on Windows, file:///x elsewhere.
func fileURL(name string) string {
	abs, err := filepath.Abs(name)
	if err != nil {
		abs = name
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// skipped lists the directories walk leaves out: version control and
// installed packages. Hidden build directories such as .next,
// .svelte-kit and .output are still read.
var skipped = map[string]bool{".git": true, ".hg": true, ".svn": true, "node_modules": true}

// Input limits.
const (
	maxLine      = 1 << 20 // bytes in one line of a page list
	maxSeenPages = 1 << 20 // pages remembered for deduplication
)

func isScript(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".js", ".mjs", ".cjs":
		return true
	}
	return false
}

func readFile(name string, limit int64) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	return io.ReadAll(io.LimitReader(f, limit))
}
