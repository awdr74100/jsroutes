// Command jsroutes finds the API routes a web app's JavaScript calls:
// literal paths, and routes the code assembles by joining a base URL to
// a path across variables, modules and functions.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/awdr74100/jsroutes/internal/fetch"
)

// version is set at link time. Binaries built by go install report the
// module version instead.
var version = "dev"

// Fixed limits, not exposed as flags: no real app needs more, and they
// keep memory bounded whatever a server sends.
const (
	maxScript = 16 << 20  // bytes in one page or script
	maxBytes  = 256 << 20 // bytes in all scripts of one page
)

// Exit statuses.
const (
	exitOK          = 0
	exitFailed      = 1 // an input was unreadable
	exitUsage       = 2
	exitInterrupted = 130 // 128 + SIGINT; SIGTERM gives 143
)

func main() {
	if version == "dev" {
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			version = bi.Main.Version
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	var got atomic.Value
	go func() {
		sig := <-sigs
		got.Store(sig)
		cancel()      // the first signal stops the run; what was found is written
		<-sigs        // a second one ends the process at once
		tempMu.Lock() // held to the end: -o is not renamed after this
		removeTemp()
		os.Exit(signalCode(sig))
	}()
	code := run(ctx, os.Args[1:], os.Stdin, stdinPiped(), os.Stdout, os.Stderr)
	if sig, ok := got.Load().(os.Signal); ok && code == exitInterrupted {
		code = signalCode(sig)
	}
	os.Exit(code)
}

// signalCode is the shell's status for a process ended by sig.
func signalCode(sig os.Signal) int {
	if sig == syscall.SIGTERM {
		return 128 + int(syscall.SIGTERM)
	}
	return exitInterrupted
}

// temp is the -o temporary file in use, removed if the process is ended;
// tempMu keeps that from racing with renaming it.
var (
	temp   atomic.Value
	tempMu sync.Mutex
)

func removeTemp() {
	if name, ok := temp.Load().(string); ok && name != "" {
		_ = os.Remove(name)
	}
}

// stdinPiped reports whether standard input is a pipe or file rather
// than an interactive terminal.
func stdinPiped() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice == 0
}

// run executes the command and returns its exit status: 0 when every
// input was read, 1 when one was not, 2 for a usage error, and 130 when
// interrupted. Routes found before an interrupt are still written.
func run(ctx context.Context, args []string, stdin io.Reader, piped bool, stdout, stderr io.Writer) int {
	cfg, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		say(stdout, "%s", usage)
		return exitOK
	}
	if err == nil && !cfg.showVersion && len(cfg.pages)+len(cfg.files) == 0 && cfg.listFile == "" && !piped {
		err = errors.New("no input: give -u, -l or -f, or pipe pages in")
	}
	if err != nil {
		say(stderr, "jsroutes: %v\nRun 'jsroutes -h' for usage.\n", err)
		return exitUsage
	}
	if cfg.showVersion {
		say(stdout, "jsroutes %s\n", version)
		return exitOK
	}
	out, finish, err := cfg.output(stdout)
	if err != nil {
		say(stderr, "jsroutes: %v\n", err)
		return exitFailed
	}
	code := cfg.read(ctx, stdin, stderr, out)
	if err := finish(); err != nil {
		say(stderr, "jsroutes: %v\n", err)
		return exitFailed
	}
	if ctx.Err() != nil {
		return exitInterrupted
	}
	return code
}

// output returns the route writer and a function that finishes it.
func (c *config) output(stdout io.Writer) (*writer, func() error, error) {
	newWriter := func(w io.Writer) *writer {
		return &writer{w: bufio.NewWriter(w), jsonl: c.jsonl, seen: map[string]bool{}}
	}
	if c.out == "" {
		w := newWriter(stdout)
		return w, func() error { return errors.Join(w.err, w.w.Flush()) }, nil
	}
	target, err := through(c.out)
	if err != nil {
		return nil, nil, fmt.Errorf("-o %s: %w", c.out, err)
	}
	mode := os.FileMode(0) // a new file takes the umask's mode
	switch st, err := os.Stat(target); {
	case err == nil && st.IsDir():
		return nil, nil, fmt.Errorf("-o %s: is a directory", c.out)
	case err == nil && (!st.Mode().IsRegular() || descriptor(target)):
		// a device, a pipe, or an open descriptor such as /dev/stdout: no
		// file can be made beside it, so it is written directly
		file, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return nil, nil, fmt.Errorf("-o %s: %w", c.out, err)
		}
		w := newWriter(file)
		return w, func() error { return errors.Join(w.err, w.w.Flush(), file.Close()) }, nil
	case err == nil:
		mode = st.Mode().Perm() // keep the replaced file's mode
	}
	tmp, err := createTemp(filepath.Dir(target))
	if err != nil {
		return nil, nil, fmt.Errorf("-o %s: %w", c.out, err)
	}
	temp.Store(tmp.Name())
	if mode != 0 {
		if err := tmp.Chmod(mode); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
			return nil, nil, fmt.Errorf("-o %s: %w", c.out, err)
		}
	}
	w := newWriter(tmp)
	// Write to a temporary file and rename it at the end, so the target
	// is never a half-written file: it holds what the run found, all of
	// it or, when interrupted, all it found before.
	return w, func() error {
		tempMu.Lock()
		defer tempMu.Unlock()
		defer temp.Store("")
		err := errors.Join(w.err, w.w.Flush(), tmp.Close())
		if err == nil {
			err = os.Rename(tmp.Name(), target)
		}
		if err != nil {
			_ = os.Remove(tmp.Name()) // never leave partial output
			return fmt.Errorf("-o %s: %w", c.out, err)
		}
		return nil
	}, nil
}

// descriptor reports whether path names an open file descriptor
// (/dev/fd/N, /proc/self/fd/N), which stats as the file it is open on.
func descriptor(path string) bool {
	dir := filepath.Dir(path)
	return dir == "/dev/fd" || strings.HasPrefix(dir, "/proc/") && filepath.Base(dir) == "fd"
}

// through follows name's symbolic links, dangling ones included, to the
// file that writing to name would write. Its directory is resolved by the
// system's rules first: cleaning a path of ".." before its links are
// followed can name another file.
func through(name string) (string, error) {
	for range 40 {
		dir, base := filepath.Split(name)
		if dir == "" {
			dir = "."
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		name = filepath.Join(resolved, base)
		st, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) || err == nil && st.Mode()&os.ModeSymlink == 0 {
			return name, nil
		}
		if err != nil {
			return "", err
		}
		link, err := os.Readlink(name)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = resolved + string(filepath.Separator) + link // not cleaned: see above
		}
		name = link
	}
	return "", errors.New("too many levels of symbolic links")
}

// createTemp creates a new file in dir with the mode the umask gives a
// new file; [os.CreateTemp] would make it readable by its owner alone.
func createTemp(dir string) (*os.File, error) {
	for {
		name := filepath.Join(dir, fmt.Sprintf(".jsroutes-%d.tmp", rand.Uint64())) //nolint:gosec // a unique name, not a secret: O_EXCL makes it safe
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)        //nolint:gosec // an output file, as readable as the umask makes it
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
}

// read reads the local scripts or the requested pages, writes their
// routes, and returns the exit status.
func (c *config) read(ctx context.Context, stdin io.Reader, stderr io.Writer, out *writer) int {
	code := exitOK
	warn := func(err error) {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return // the exit status reports the interrupt, not each request
		}
		code = exitFailed
		c.warn(stderr, err)
	}
	if len(c.files) > 0 {
		scripts := c.local(ctx, stdin, warn)
		var base *url.URL
		if c.base != "" {
			if b, err := url.Parse(c.base); err == nil {
				base = withoutUser(b)
			}
		}
		for _, r := range report(ctx, scripts, base, "", !c.built, nil) {
			out.emit(r)
		}
		return code
	}
	f := fetch.New(c.opts)
	defer f.Close()
	errs := make(chan error, 1)
	for res := range c.readPages(ctx, f, c.pageStream(ctx, stdin, errs)) {
		if res.err != nil {
			warn(res.err)
			continue
		}
		for _, w := range res.warnings {
			if ctx.Err() == nil || !errors.Is(w, ctx.Err()) {
				c.warn(stderr, w)
			}
		}
		for _, r := range res.records {
			out.emit(r)
		}
		out.flush() // stream each page's routes as soon as it is read
	}
	select {
	case err := <-errs:
		warn(err)
	default:
	}
	return code
}

// result is the outcome of reading one page.
type result struct {
	records  []record
	warnings []error
	err      error
}

// readPages reads up to c.workers pages concurrently and returns their
// results in input order.
func (c *config) readPages(ctx context.Context, f *fetch.Fetcher, pages <-chan string) <-chan result {
	slots := make(chan chan result, c.workers-1)
	go func() {
		defer close(slots)
		for p := range pages {
			done := make(chan result, 1)
			select {
			case slots <- done:
			case <-ctx.Done():
				return
			}
			go func() { done <- c.readPage(ctx, f, p) }()
		}
	}()
	out := make(chan result)
	go func() {
		defer close(out)
		for done := range slots {
			out <- <-done
		}
	}()
	return out
}

// readPage fetches a page and its scripts and extracts their routes.
func (c *config) readPage(ctx context.Context, f *fetch.Fetcher, at string) (res result) {
	defer func() {
		if p := recover(); p != nil {
			res = result{err: fmt.Errorf("%s: %v (a bug: please report it)", at, p)}
		}
	}()
	page, err := f.Page(ctx, at)
	if err != nil {
		return result{err: err}
	}
	// Reading scripts takes memory in proportion to their bytes, so pages
	// are read at once only up to one page's budget: -c fetches pages
	// side by side, it does not multiply what reading them takes.
	n := int64(0)
	for _, s := range page.Scripts {
		n += int64(len(s.Source))
	}
	n = min(max(n, 1), maxBytes)
	if err := c.reading.Acquire(ctx, n); err != nil {
		return result{err: err}
	}
	defer c.reading.Release(n)
	base, shown := withoutUser(page.Base), withoutUser(page.URL)
	return result{records: report(ctx, page.Scripts, base, shown.String(), !c.built, page.Imports), warnings: page.Warnings}
}

// withoutUser returns a copy of u without userinfo, so output never
// prints credentials.
func withoutUser(u *url.URL) *url.URL {
	c := *u
	c.User = nil
	return &c
}

// warn writes err, made printable: it may hold what a server sent.
func (c *config) warn(stderr io.Writer, err error) {
	if !c.silent {
		say(stderr, "jsroutes: %s\n", printable(err.Error()))
	}
}

// say writes a message, ignoring write errors: there is nowhere left to
// report them.
func say(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}
