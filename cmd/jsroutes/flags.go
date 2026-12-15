package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/sync/semaphore"

	"github.com/awdr74100/jsroutes/internal/fetch"
)

const usage = `jsroutes finds the API routes a web app's JavaScript calls.

Usage:
  jsroutes -u https://app.example.com
  jsroutes -l urls.txt
  jsroutes -f dist/ -base https://app.example.com
  cat urls.txt | jsroutes

Input:
  -u URL             page to read; repeat for more. A host alone is read
                     over HTTPS
  -l FILE            file of pages, one per line; - for standard input
  -f PATH            script, or directory of scripts, on disk; repeat for
                     more; - reads one script from standard input
                     With none of these, pages are read from standard input.

Output:
  -o FILE            write to FILE instead of standard output
  -jsonl             write JSON Lines: url, method, kind, source, page,
                     and the query and body parameter names it is sent with
  -built             only routes read from code that sends or builds them,
                     not paths that are merely written in the code
  -silent            print no warnings

Scripts:
  -base URL          with -f: the page's URL, to make routes absolute
  -scope SCOPE       which scripts a page loads to fetch: origin, site
                     (the page's domain and its subdomains) or all
                     (default site)
  -max-requests N    requests for one page and its scripts, at most
                     (default 500)

Requests:
  -c N               pages read at once (default 10)
  -rate N            requests per second to one host and port, at most
                     (default 10)
  -timeout DURATION  time one request may take (default 10s)
  -H 'Name: value'   header to send to the page's site; repeat for more.
                     Host sets the host asked for; Accept-Encoding is
                     refused
  -proxy URL         HTTP, HTTPS or SOCKS5 proxy (http://, https://,
                     socks5://, socks5h://); without it, HTTPS_PROXY,
                     HTTP_PROXY and NO_PROXY are honoured
  -insecure          accept any TLS certificate
  -user-agent UA     User-Agent to send (default jsroutes/VERSION)

  -version           print the version
`

// Upper bounds of -max-requests and -c.
const (
	maxRequests = 1_000_000
	maxWorkers  = 1000
)

// config holds the parsed command line.
type config struct {
	reading               *semaphore.Weighted // bytes of script being read at once
	pages, files, headers list
	listFile, base, out   string
	proxy, scope          string
	workers               int
	opts                  fetch.Options
	jsonl, built, silent  bool
	showVersion           bool
}

type list []string

func (l *list) String() string     { return strings.Join(*l, ", ") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// flagSet defines the flags into cfg. Their help text lives in usage,
// written by hand so it reads as one page; a test keeps the two in sync.
func flagSet(cfg *config) *flag.FlagSet {
	fs := flag.NewFlagSet("jsroutes", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // run reports errors once
	fs.Usage = func() {}     // help is printed only on request
	fs.Var(&cfg.pages, "u", "")
	fs.StringVar(&cfg.listFile, "l", "", "")
	fs.Var(&cfg.files, "f", "")
	fs.StringVar(&cfg.out, "o", "", "")
	fs.BoolVar(&cfg.jsonl, "jsonl", false, "")
	fs.BoolVar(&cfg.built, "built", false, "")
	fs.BoolVar(&cfg.silent, "silent", false, "")
	fs.StringVar(&cfg.base, "base", "", "")
	fs.StringVar(&cfg.scope, "scope", "site", "")
	fs.IntVar(&cfg.opts.MaxRequests, "max-requests", 500, "")
	fs.IntVar(&cfg.workers, "c", 10, "")
	fs.Float64Var(&cfg.opts.Rate, "rate", 10, "")
	fs.DurationVar(&cfg.opts.Timeout, "timeout", 10*time.Second, "")
	fs.Var(&cfg.headers, "H", "")
	fs.StringVar(&cfg.proxy, "proxy", "", "")
	fs.BoolVar(&cfg.opts.Insecure, "insecure", false, "")
	fs.StringVar(&cfg.opts.UserAgent, "user-agent", "jsroutes/"+version, "")
	fs.BoolVar(&cfg.showVersion, "version", false, "")
	return fs
}

func parse(args []string) (*config, error) {
	cfg := &config{reading: semaphore.NewWeighted(maxBytes)}
	fs := flagSet(cfg)
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q: give a page with -u, a script with -f", fs.Arg(0))
	}
	return cfg, cfg.check()
}

// check validates what the flag types cannot.
func (c *config) check() error {
	var err error
	if c.opts.Scope, err = fetch.ParseScope(c.scope); err != nil {
		return fmt.Errorf("-scope: %w", err)
	}
	if c.proxy != "" {
		p, err := url.Parse(c.proxy)
		if err != nil || p.Host == "" || !proxySchemes[p.Scheme] {
			return fmt.Errorf("-proxy: want http://, https://, socks5:// or socks5h://host:port, got %s", redacted(c.proxy))
		}
		c.opts.Proxy = p
	}
	if err := c.readHeaders(); err != nil {
		return err
	}
	if len(c.files) > 0 && (len(c.pages) > 0 || c.listFile != "") {
		return errors.New("-f reads scripts on disk; it does not go with -u or -l")
	}
	if c.base != "" {
		if b, err := url.Parse(c.base); err != nil || b.Host == "" || b.Scheme != "http" && b.Scheme != "https" {
			return fmt.Errorf("-base: want an http(s) URL, got %q", fetch.Redact(c.base))
		}
		if len(c.files) == 0 {
			return errors.New("-base goes with -f: a page fetched is its own base")
		}
	}
	if c.out != "" && c.readsFrom(c.out) {
		return fmt.Errorf("-o %s is read as input too", c.out)
	}
	switch {
	case c.opts.MaxRequests <= 0 || c.opts.MaxRequests > maxRequests:
		return fmt.Errorf("-max-requests: want a number from 1 to %d", maxRequests)
	case c.workers <= 0 || c.workers > maxWorkers:
		return fmt.Errorf("-c: want a number from 1 to %d", maxWorkers)
	case !(c.opts.Rate >= 0.01 && c.opts.Rate <= 10000): // NaN fails too
		return errors.New("-rate: want a number from 0.01 to 10000")
	case c.opts.Timeout <= 0:
		return errors.New("-timeout: want a duration above 0, such as 10s")
	}
	c.opts.MaxScript, c.opts.MaxBytes = maxScript, maxBytes
	return nil
}

var proxySchemes = map[string]bool{"http": true, "https": true, "socks5": true, "socks5h": true}

// redacted returns s with any password removed, safe to print.
func redacted(s string) string {
	if u, err := url.Parse(s); err == nil {
		return u.Redacted()
	}
	return "(not shown)"
}

// readHeaders parses -H. A Host header sets the request host.
// Accept-Encoding is refused: the client decodes only what it asks for.
func (c *config) readHeaders() error {
	c.opts.Headers = http.Header{}
	for i, h := range c.headers {
		name, value, ok := strings.Cut(h, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			// the argument is not repeated: it may hold a credential
			return fmt.Errorf("-H (number %d): want 'Name: value' with a valid name and value", i+1)
		}
		switch strings.ToLower(name) {
		case "host":
			c.opts.Host = value
		case "accept-encoding":
			return errors.New("-H: Accept-Encoding is set by jsroutes, which decodes what it asks for")
		default:
			c.opts.Headers.Add(name, value)
		}
	}
	return nil
}

// readsFrom reports whether out is also an input file.
func (c *config) readsFrom(out string) bool {
	o, err := os.Stat(out)
	if err != nil {
		return false
	}
	for _, in := range append([]string{c.listFile}, c.files...) {
		if i, err := os.Stat(in); err == nil && os.SameFile(i, o) {
			return true
		}
	}
	return false
}
