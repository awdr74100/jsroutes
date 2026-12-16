package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// A record is one route printed, as far as the gate compares it.
type record struct{ method, url, kind string }

// line is how a record is shown and diffed: METHOD URL KIND, "-" for no method.
func (r record) line() string {
	m := r.method
	if m == "" {
		m = "-"
	}
	return m + " " + r.url + " " + r.kind
}

// A run is what one binary did with one input.
type run struct {
	records  map[string]record // by line
	time     time.Duration
	stderr   string
	crash    string // why it is a crash; "" if it is none
	timedOut bool
}

func (r run) failed() bool { return r.crash != "" || r.timedOut }

// What a Go program writes when it dies of a panic or a fatal error.
var crashMarks = []string{"fatal error", "panic", "goroutine "}

// crashReason says why an exit is a crash, or "" if it is none. The gate
// always runs jsroutes with -silent, so anything like a stack trace on
// stderr is one.
func crashReason(code int, stderr string) string {
	for _, m := range crashMarks {
		if strings.Contains(stderr, m) {
			return strconv.Quote(m) + " on stderr"
		}
	}
	if code != 0 {
		return "exit " + strconv.Itoa(code)
	}
	return ""
}

// execute runs bin with args, killing it after timeout.
func execute(ctx context.Context, bin string, args []string, timeout time.Duration) run {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // running the binaries under test is the gate's job
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = 5 * time.Second
	start := time.Now()
	err := cmd.Run()
	r := run{time: time.Since(start), stderr: errb.String()}
	var exit *exec.ExitError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		r.timedOut = true
	case err != nil && !errors.As(err, &exit):
		r.crash = err.Error() // it did not start
	default:
		r.crash = crashReason(cmd.ProcessState.ExitCode(), r.stderr)
	}
	r.records = parse(out.Bytes(), &r)
	return r
}

// parse reads -jsonl output. A line that is not a record is output cut off
// or garbled, and makes the run a crash.
func parse(out []byte, r *run) map[string]record {
	got := map[string]record{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var j struct{ URL, Method, Kind string }
		if err := json.Unmarshal(sc.Bytes(), &j); err != nil || j.URL == "" {
			if r.crash == "" && !r.timedOut {
				r.crash = "unreadable output: " + strconv.Quote(truncate(sc.Text(), 80))
			}
			continue
		}
		rec := record{j.Method, j.URL, j.Kind}
		got[rec.line()] = rec
	}
	if err := sc.Err(); err != nil && r.crash == "" && !r.timedOut {
		r.crash = "unreadable output: " + err.Error()
	}
	return got
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
