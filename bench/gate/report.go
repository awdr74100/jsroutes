package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// report prints the summary table, the crashes, and with verbose every line
// removed and added; it says whether the gate failed.
func report(w io.Writer, outs []*outcome, verbose bool) bool {
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(t, "input\told\tnew\tremoved\tallowed\tadded\told time\tnew time\tverdict")
	var failed, crashed, timedOut, lost, slow, removed, allowed, added int
	for _, o := range outs {
		_, _ = fmt.Fprintf(t, "%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\n", o.name, len(o.old.records), len(o.new.records),
			len(o.removed), len(o.allowed), len(o.added), seconds(o.old.time), seconds(o.new.time), verdict(o))
		failed += count(o.failed())
		crashed += count(o.new.crash != "")
		timedOut += count(o.new.timedOut)
		lost += count(len(o.removed) > 0)
		slow += count(o.slow)
		removed += len(o.removed)
		allowed += len(o.allowed)
		added += len(o.added)
	}
	_ = t.Flush()

	for _, o := range outs {
		if o.new.failed() {
			_, _ = fmt.Fprintf(w, "\n%s: NEW %s\n", o.name, why(o.new))
			for _, l := range firstLines(o.new.stderr, 5) {
				_, _ = fmt.Fprintln(w, "    "+l)
			}
		}
	}
	if verbose {
		for _, o := range outs {
			if len(o.removed)+len(o.allowed)+len(o.added) == 0 {
				continue
			}
			_, _ = fmt.Fprintf(w, "\n== %s\n", o.name)
			printLines(w, "- ", o.removed)
			printLines(w, "~ ", o.allowed)
			printLines(w, "+ ", o.added)
		}
	}

	_, _ = fmt.Fprintf(w, "\n%d inputs: %d failed (%d crashed, %d timed out, %d lost routes, %d slower);"+
		" %d routes removed, %d of them allowed; %d added\n",
		len(outs), failed, crashed, timedOut, lost, slow, removed+allowed, allowed, added)
	if failed > 0 {
		_, _ = fmt.Fprintln(w, "FAIL")
		return true
	}
	_, _ = fmt.Fprintln(w, "PASS")
	return false
}

func verdict(o *outcome) string {
	var v []string
	switch {
	case o.new.timedOut:
		v = append(v, "TIMEOUT")
	case o.new.crash != "":
		v = append(v, "CRASH")
	}
	if len(o.removed) > 0 {
		v = append(v, "REMOVED")
	}
	if o.slow {
		v = append(v, "SLOW")
	}
	if len(v) == 0 {
		v = append(v, "ok")
	}
	if o.old.failed() {
		v = append(v, "(old: "+why(o.old)+")")
	}
	return strings.Join(v, " ")
}

func why(r run) string {
	if r.timedOut {
		return "timed out"
	}
	return "crashed: " + r.crash
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.2fs", d.Seconds()) }

func count(b bool) int {
	if b {
		return 1
	}
	return 0
}

func firstLines(s string, n int) []string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "...")
	}
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

func printLines(w io.Writer, mark string, lines []string) {
	for _, l := range lines {
		_, _ = fmt.Fprintln(w, mark+l)
	}
}
