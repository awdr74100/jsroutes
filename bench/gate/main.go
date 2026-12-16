// Command gate runs two jsroutes binaries over every real input this
// repository has - the bench/apps snapshot, the built benchmark corpora and
// the local inputs of bench/gate/inputs.local - and fails when the new one
// crashes or times out, loses a route the old one printed that
// bench/gate/allow-removed.txt does not allow, or takes more than twice as
// long. Routes only the new one prints are reported and pass.
//
//	go run ./bench/gate -old OLD -new NEW [-v]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

type config struct {
	old, new          string
	root, allow, list string
	timeout           time.Duration
	workers           int
	verbose           bool
}

func main() {
	os.Exit(gate(os.Args[1:], os.Stdout, os.Stderr))
}

// gate returns the exit status: 0 pass, 1 fail, 2 a wrong command line or
// an input that cannot be read.
func gate(args []string, stdout, stderr io.Writer) int {
	c, err := parseFlags(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintln(stderr, "gate:", err)
		return 2
	}
	inputs, notes, err := collect(c.root, c.list)
	if err == nil && len(inputs) == 0 {
		err = errors.New("no inputs: build the corpora or snapshot bench/apps first")
	}
	allow, aerr := loadAllowList(c.allow)
	if err = errors.Join(err, aerr); err != nil {
		_, _ = fmt.Fprintln(stderr, "gate:", err)
		return 2
	}
	for _, n := range notes {
		_, _ = fmt.Fprintln(stdout, "note:", n)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	outs, err := runAll(ctx, c, inputs, allow)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "gate:", err)
		return 2
	}
	if report(stdout, outs, c.verbose) {
		return 1
	}
	return 0
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c config
	fs.StringVar(&c.old, "old", "", "the jsroutes binary to compare against")
	fs.StringVar(&c.new, "new", "", "the jsroutes binary under test")
	fs.StringVar(&c.root, "root", ".", "the repository's root")
	fs.StringVar(&c.allow, "allow", "", "removals allowed (default ROOT/bench/gate/allow-removed.txt)")
	fs.StringVar(&c.list, "inputs", "", "local inputs (default ROOT/bench/gate/inputs.local)")
	fs.DurationVar(&c.timeout, "timeout", 120*time.Second, "time one binary may take on one input")
	fs.IntVar(&c.workers, "j", runtime.GOMAXPROCS(0), "inputs read at once")
	fs.BoolVar(&c.verbose, "v", false, "print every line removed and added")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if c.old == "" || c.new == "" || fs.NArg() > 0 || c.workers < 1 || c.timeout <= 0 {
		return c, errors.New("usage: gate -old BIN -new BIN [-v] [-timeout D] [-j N] [-root DIR] [-allow FILE] [-inputs FILE]")
	}
	if c.allow == "" {
		c.allow = filepath.Join(c.root, "bench/gate/allow-removed.txt")
	}
	if c.list == "" {
		c.list = filepath.Join(c.root, "bench/gate/inputs.local")
	}
	return c, nil
}

// runAll reads every input with both binaries, a worker pool at a time.
func runAll(ctx context.Context, c config, inputs []input, allow allowList) ([]*outcome, error) {
	sites := proxy{}
	for _, in := range inputs {
		if in.site != nil {
			sites[in.origin[len("http://"):]] = in.site
		}
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: sites, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()
	proxyURL := "http://" + ln.Addr().String()

	argv := func(in input) []string {
		a := []string{"-silent", "-jsonl"}
		if in.site != nil {
			// served from memory: no need to spare the host
			a = append(a, "-proxy", proxyURL, "-rate", "10000")
		}
		return append(a, in.args...)
	}
	both := func(in input) *outcome {
		oldRun := execute(ctx, c.old, argv(in), c.timeout)
		newRun := execute(ctx, c.new, argv(in), c.timeout)
		oldRun.records, newRun.records = relative(oldRun.records, in.origin), relative(newRun.records, in.origin)
		return compare(in.name, oldRun, newRun, allow)
	}

	outs := make([]*outcome, len(inputs))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range c.workers {
		wg.Go(func() {
			for i := range jobs {
				outs[i] = guarded(inputs[i].name, func() *outcome { return both(inputs[i]) })
			}
		})
	}
	for i := range inputs {
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	// A slowdown measured beside other runs is measured again alone.
	for i, o := range outs {
		if o.slow && ctx.Err() == nil {
			outs[i] = guarded(o.name, func() *outcome { return both(inputs[i]) })
		}
	}
	return outs, ctx.Err()
}

// guarded turns a panic of the gate itself into a failed outcome.
func guarded(name string, f func() *outcome) (o *outcome) {
	defer func() {
		if p := recover(); p != nil {
			o = &outcome{name: name, new: run{crash: fmt.Sprint("the gate panicked: ", p)}}
		}
	}()
	return f()
}
