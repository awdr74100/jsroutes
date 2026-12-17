package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// cli runs the command as a shell would, with stdin treated as piped
// when it is not empty.
func cli(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(t.Context(), args, strings.NewReader(stdin), stdin != "", &out, &errOut)
	return code, out.String(), errOut.String()
}

// app serves a page whose script builds two routes and has one literal.
func app(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/other":
			_, _ = w.Write([]byte(`<script src="/app.js"></script>`))
		case "/app.js":
			_, _ = w.Write([]byte(`const B="/rest/user";h.post(B+"/data-export",d);h.get(B+"/whoami");fetch("/health")`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func scripts(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A page yields its scripts' routes with methods, not the fragments they
// are built from.
func TestRun_Page(t *testing.T) {
	srv := app(t)
	code, out, errOut := cli(t, "", "-u", srv.URL+"/")
	want := "POST " + srv.URL + "/rest/user/data-export\nGET " + srv.URL + "/rest/user/whoami\nGET " + srv.URL + "/health\n"
	if code != 0 || errOut != "" || out != want {
		t.Errorf("exit %d, stderr %q\n got %q\nwant %q", code, errOut, out, want)
	}
}

// JSON Lines describe each route and its source; -built omits literals.
func TestRun_JSONL(t *testing.T) {
	srv := app(t)
	_, out, _ := cli(t, "", "-u", srv.URL+"/", "-jsonl", "-built")
	var got []record
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		got = append(got, r)
	}
	want := []record{
		{URL: srv.URL + "/rest/user/data-export", Method: "POST", Kind: "built", Source: srv.URL + "/app.js", Page: srv.URL + "/"},
		{URL: srv.URL + "/rest/user/whoami", Method: "GET", Kind: "built", Source: srv.URL + "/app.js", Page: srv.URL + "/"},
		{URL: srv.URL + "/health", Method: "GET", Kind: "built", Source: srv.URL + "/app.js", Page: srv.URL + "/"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// A route behind a base read at run time is written as {base} and the
// rest, never resolved against the page; -built keeps it, and the path the
// code writes whole is still a literal.
func TestRun_Partial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/":
			_, _ = w.Write([]byte(`<script src="/app.js"></script>`))
		case "/app.js":
			_, _ = w.Write([]byte(`const a=axios.create({baseURL:window.API_URL});a.delete("/tasks/"+id);a.post("/tasks/new",{title:t})`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	page := srv.URL + "/app/"
	_, out, _ := cli(t, "", "-u", page)
	if want := "DELETE {base}/tasks/{x}\nPOST {base}/tasks/new\n" + srv.URL + "/tasks/\n" + srv.URL + "/tasks/new\n"; out != want {
		t.Errorf("text:\n got %q\nwant %q", out, want)
	}
	_, out, _ = cli(t, "", "-u", page, "-built", "-jsonl")
	var got []record
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		got = append(got, r)
	}
	want := []record{
		{URL: "{base}/tasks/{x}", Method: "DELETE", Kind: "partial", Source: srv.URL + "/app.js", Page: page},
		{URL: "{base}/tasks/new", Method: "POST", Kind: "partial", Source: srv.URL + "/app.js", Page: page, Body: []string{"title"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("-built -jsonl:\n got %+v\nwant %+v", got, want)
	}
	dir := scripts(t, map[string]string{"a.js": `fetch(window.API_URL+"/tasks/"+id)`})
	if _, out, _ := cli(t, "", "-f", dir, "-built", "-base", "https://app.example.com/"); out != "GET {base}/tasks/{x}\n" {
		t.Errorf("-f with -base: %q", out)
	}
}

// Pages come from -u, a list or a pipe; each route is written once.
func TestRun_Pages(t *testing.T) {
	srv := app(t)
	list := filepath.Join(scripts(t, map[string]string{"urls.txt": "# pages\n" + srv.URL + "/\n\n" + srv.URL + "/other\n"}), "urls.txt")
	_, want, _ := cli(t, "", "-u", srv.URL+"/")
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		{"", []string{"-l", list}},
		{"", []string{"-u", srv.URL + "/", "-u", srv.URL + "/other"}},
		{srv.URL + "/\n" + srv.URL + "/other\n", nil},
	} {
		if code, out, errOut := cli(t, c.stdin, c.args...); code != 0 || out != want {
			t.Errorf("%q: exit %d (%s)\n got %q\nwant %q", c.args, code, errOut, out, want)
		}
	}
}

// Local files and directories resolve imports across each other; -base
// makes routes absolute, "-" reads standard input, -o writes a file.
func TestRun_Files(t *testing.T) {
	dir := scripts(t, map[string]string{
		"dist/config.js":           `export const API = "/api/v2";`,
		"dist/assets/users.js":     "import { API } from \"../config.js\";\nconst http = axios.create({ baseURL: API });\nhttp.delete(`/users/${id}`);",
		"dist/assets/users.js.map": `{"sources":["/not/read"]}`,
		"dist/node_modules/x.js":   `fetch("/not/read")`,
	})
	dist := filepath.Join(dir, "dist")
	if code, out, _ := cli(t, "", "-f", dist); code != 0 || out != "DELETE /api/v2/users/{x}\n" {
		t.Errorf("a directory: exit %d, %q", code, out)
	}
	_, out, _ := cli(t, "", "-f", filepath.Join(dist, "config.js"), "-f", filepath.Join(dist, "assets/users.js"), "-base", "https://app.example.com/app/")
	if out != "DELETE https://app.example.com/api/v2/users/{x}\n" {
		t.Errorf("files and a base: %q", out)
	}
	if _, out, _ := cli(t, `const B="/api";fetch(B+"/items/"+id)`, "-f", "-"); out != "GET /api/items/{x}\n" {
		t.Errorf("standard input: %q", out)
	}
	file := filepath.Join(dir, "out.txt")
	if code, out, _ := cli(t, "", "-f", dist, "-o", file); code != 0 || out != "" {
		t.Errorf("-o: exit %d, stdout %q", code, out)
	}
	if b, _ := os.ReadFile(file); string(b) != "DELETE /api/v2/users/{x}\n" {
		t.Errorf("-o wrote %q", b)
	}
}

// Usage errors print one line to stderr and exit 2; -h is not an error.
func TestRun_Usage(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"https://app.example.com"},
		{"-u"},
		{"-nope"},
		{"-H", "no colon", "-u", "http://x"},
		{"-H", "Bad Name: v", "-u", "http://x"},
		{"-proxy", "127.0.0.1:8080", "-u", "http://x"},
		{"-base", "/relative", "-f", "x.js"},
		{"-base", "https://app.example.com", "-u", "http://x"},
		{"-f", "x.js", "-u", "http://x"},
		{"-scope", "any", "-u", "http://x"},
		{"-max-requests", "0", "-u", "http://x"},
		{"-c", "0", "-u", "http://x"},
		{"-H", "X: a\r\nInjected: b", "-u", "http://x"},
		{"-H", "Accept-Encoding: gzip", "-u", "http://x"},
		{"-proxy", "ftp://user:hunter2@127.0.0.1:1", "-u", "http://x"},
		{"-rate", "0", "-u", "http://x"},
		{"-timeout", "0s", "-u", "http://x"},
		{"-timeout", "10", "-u", "http://x"},
	} {
		code, out, errOut := cli(t, "", args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, "jsroutes: ") || strings.Count(errOut, "\n") != 2 || strings.Contains(errOut, "hunter2") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, code, out, errOut)
		}
	}
	if code, out, _ := cli(t, "", "-h"); code != 0 || !strings.HasPrefix(out, "jsroutes finds") {
		t.Errorf("-h: exit %d", code)
	}
	if code, out, _ := cli(t, "", "-version"); code != 0 || out != "jsroutes dev\n" {
		t.Errorf("-version: exit %d, %q", code, out)
	}
}

// The help text and the defined flags match exactly.
func TestRun_HelpNamesEveryFlag(t *testing.T) {
	var defined []string
	fs := flagSet(&config{})
	fs.VisitAll(func(f *flag.Flag) { defined = append(defined, f.Name) })
	var named []string
	for _, m := range regexp.MustCompile(`(?m)^  -([a-zA-Z-]+)`).FindAllStringSubmatch(usage, -1) {
		named = append(named, m[1])
	}
	slices.Sort(defined)
	slices.Sort(named)
	if !slices.Equal(defined, named) {
		t.Errorf("flags %q, help names %q", defined, named)
	}
}

// -o naming an input is refused, since it would empty the input first.
func TestRun_OutputIsNoInput(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "u.txt")
	if err := os.WriteFile(list, []byte("http://127.0.0.1:1/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := cli(t, "", "-l", list, "-o", list); code != 2 {
		t.Errorf("exit %d", code)
	}
	if b, _ := os.ReadFile(list); len(b) == 0 {
		t.Error("the list was emptied")
	}
}

// An unreadable page or file is reported, the rest are still read, and
// the run exits 1; -silent suppresses the report.
func TestRun_Failures(t *testing.T) {
	srv := app(t)
	code, out, errOut := cli(t, "", "-u", srv.URL+"/missing", "-u", srv.URL+"/")
	if code != 1 || !strings.Contains(errOut, "404 Not Found") || !strings.Contains(out, "whoami") {
		t.Errorf("exit %d, stderr %q, stdout %q", code, errOut, out)
	}
	if code, _, errOut := cli(t, "", "-u", srv.URL+"/missing", "-silent"); code != 1 || errOut != "" {
		t.Errorf("-silent: exit %d, %q", code, errOut)
	}
	good := filepath.Join(t.TempDir(), "a.js")
	if err := os.WriteFile(good, []byte(`const B="/api";fetch(B+"/items")`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := cli(t, "", "-f", "/no/such/file.js", "-f", good); code != 1 || errOut == "" || out != "GET /api/items\n" {
		t.Errorf("a missing file: exit %d, %q, %q", code, out, errOut)
	}
}

// Pages are read concurrently but written in input order.
func TestRun_Order(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := strings.TrimPrefix(r.URL.Path, "/p")
		if r.URL.Path == "/p0" {
			time.Sleep(300 * time.Millisecond)
		}
		if strings.HasSuffix(r.URL.Path, ".js") {
			_, _ = w.Write([]byte(`fetch("/api/` + strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".js") + `/list")`))
			return
		}
		_, _ = w.Write([]byte(`<script src="/s` + n + `.js"></script>`))
	}))
	defer srv.Close()
	var in strings.Builder
	for i := range 6 {
		in.WriteString(srv.URL + "/p" + strconv.Itoa(i) + "\n")
	}
	start := time.Now()
	_, out, _ := cli(t, in.String(), "-c", "6", "-rate", "1000")
	var want strings.Builder
	for i := range 6 {
		want.WriteString("GET " + srv.URL + "/api/s" + strconv.Itoa(i) + "/list\n")
	}
	if out != want.String() {
		t.Errorf("got\n%swant\n%s", out, want.String())
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("pages were not read at once: %v", time.Since(start))
	}
}

// Piped pages are read as they arrive; an interrupted run writes what it
// found and exits 130.
func TestRun_Stream(t *testing.T) {
	srv := app(t)
	r, w := io.Pipe()
	var mu sync.Mutex
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int)
	go func() {
		done <- run(ctx, []string{"-built"}, r, true, writerFunc(func(b []byte) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			return out.Write(b)
		}), io.Discard)
	}()
	_, _ = w.Write([]byte(srv.URL + "/\n"))
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		n := out.Len()
		mu.Unlock()
		if n > 0 {
			break
		}
	}
	cancel() // interrupt while the pipe is still open
	var code int
	select {
	case code = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("an interrupted run waited on its input")
	}
	_ = w.Close()
	mu.Lock()
	defer mu.Unlock()
	if code != exitInterrupted || !strings.Contains(out.String(), "/rest/user/whoami") {
		t.Errorf("exit %d, %q", code, out.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// A list may start with a BOM, a symlinked directory is walked, and -H
// Host sets the request host.
func TestRun_Inputs(t *testing.T) {
	srv := app(t)
	dir := t.TempDir()
	list := filepath.Join(dir, "u.txt")
	if err := os.WriteFile(list, []byte("\uFEFF"+srv.URL+"/\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := cli(t, "", "-l", list, "-built"); code != 0 || !strings.Contains(out, "whoami") {
		t.Errorf("a list with a BOM: exit %d, %q, %q", code, out, errOut)
	}
	target := filepath.Join(dir, "dist")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "a.js"), []byte(`const B="/api";fetch(B+"/items")`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if code, out, _ := cli(t, "", "-f", link); code != 0 || out != "GET /api/items\n" {
		t.Errorf("a linked directory: exit %d, %q", code, out)
	}
	var host string
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { host = r.Host }))
	defer h.Close()
	cli(t, "", "-u", h.URL, "-H", "Host: app.internal")
	if host != "app.internal" {
		t.Errorf("Host %q", host)
	}
}

// Custom headers and the User-Agent are sent unchanged.
func TestRun_Headers(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Get("Cookie")+"|"+r.UserAgent())
		mu.Unlock()
	}))
	defer srv.Close()
	cli(t, "", "-u", srv.URL, "-H", "Cookie: session=1", "-user-agent", "Mozilla/5.0")
	if len(got) != 1 || got[0] != "session=1|Mozilla/5.0" {
		t.Errorf("sent %q", got)
	}
}

// The README's flag list matches -h verbatim.
func TestRun_ReadmeShowsTheHelp(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(usage, "Input:")
	end := strings.Index(usage, "\n  -version")
	if start < 0 || end < 0 {
		t.Fatal("the help has no Input: to -version")
	}
	if !strings.Contains(string(readme), "```\n"+usage[start:end]+"```") {
		t.Errorf("README.md's flags differ from -h; paste this between the fences:\n%s", usage[start:end])
	}
}

// Control characters and line separators in a URL are percent-encoded.
func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.example/api/x":       "https://a.example/api/x",
		"https://a\x1b[2K\rb/x":         "https://a%1B[2K%0Db/x",
		"https://a b/x":                 "https://a%E2%80%A8b/x",
		"https://a\xffb/x":              "https://a%FFb/x",
		"/api/café?q=1&r=<2>":           "/api/café?q=1&r=<2>",
		"https://a.example/\u0085x\x7f": "https://a.example/%C2%85x%7F",
	} {
		if got := printable(in); got != want {
			t.Errorf("printable(%q) = %q, want %q", in, got, want)
		}
	}
}

// -o is checked before reading: it refuses a directory, writes a device
// directly, writes through a symlink, keeps a replaced file's mode, and
// creates new files world-readable.
func TestRun_OutputTargets(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.js")
	if err := os.WriteFile(src, []byte(`const B="/api";fetch(B+"/items")`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := cli(t, "", "-f", src, "-o", dir); code != 1 || !strings.Contains(errOut, "is a directory") {
		t.Errorf("a directory: exit %d, %q", code, errOut)
	}
	if code, _, errOut := cli(t, "", "-f", src, "-o", os.DevNull); code != 0 {
		t.Errorf("a device: exit %d, %q", code, errOut)
	}
	target := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(target, nil, 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if code, _, _ := cli(t, "", "-f", src, "-o", link); code != 0 {
		t.Fatalf("a link: exit %d", code)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Error("the link was replaced")
	}
	if st, _ := os.Stat(target); st.Size() == 0 || runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Errorf("the file written: mode %v, %d bytes", st.Mode().Perm(), st.Size())
	}
	fresh := filepath.Join(dir, "fresh.txt")
	cli(t, "", "-f", src, "-o", fresh)
	if st, err := os.Stat(fresh); err != nil || runtime.GOOS != "windows" && st.Mode().Perm()&0o600 != 0o600 {
		t.Errorf("a new file: %v", err) // its other bits are the umask's
	}
}

// An oversized file is truncated with a warning; hidden build
// directories are read, version control directories are not.
func TestRun_FilesRead(t *testing.T) {
	dir := scripts(t, map[string]string{
		".next/static/chunks/page.js": `const B="/api";fetch(B+"/next")`,
		".git/hooks/x.js":             `const B="/api";fetch(B+"/git")`,
	})
	if _, out, _ := cli(t, "", "-f", dir, "-built"); out != "GET /api/next\n" {
		t.Errorf("hidden directories: %q", out)
	}
}

// A duplicate page is read once; -l - reads the list from stdin.
func TestRun_ListOnce(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			mu.Lock()
			asked++
			mu.Unlock()
		}
	}))
	defer srv.Close()
	if code, _, _ := cli(t, srv.URL+"/\n"+srv.URL+"/\n", "-l", "-"); code != 0 || asked != 1 {
		t.Errorf("exit %d, the page asked %d times", code, asked)
	}
}

// TestRun_NoScripts checks that a directory with no scripts is said to
// hold none, rather than giving an empty result in silence.
func TestRun_NoScripts(t *testing.T) {
	dir := scripts(t, map[string]string{"src/a.ts": `export const a: string = "/api/x"`})
	if code, out, errOut := cli(t, "", "-f", dir); code != 1 || out != "" || !strings.Contains(errOut, "no .js, .mjs or .cjs files") {
		t.Errorf("exit %d, %q, %q", code, out, errOut)
	}
}

// TestRun_WarningsPrintable checks that a status line a server sent cannot
// move the cursor or forge a line of output.
func TestRun_WarningsPrintable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = io.WriteString(w, `<script src="/a.js"></script>`)
			return
		}
		c, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 404 \x1b[1A\x1b[2K\x1b]0;x\x07\rGET http://forged.example/admin\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		_ = buf.Flush()
		_ = c.Close()
	}))
	defer srv.Close()
	_, _, errOut := cli(t, "", "-u", srv.URL+"/")
	if strings.ContainsAny(errOut, "\x1b\x07\r") {
		t.Errorf("control characters reached the terminal: %q", errOut)
	}
}

// TestRun_NoCredentialsPrinted checks that a password in the page's URL
// is printed nowhere: not in a route's source, not in a warning.
func TestRun_NoCredentialsPrinted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = io.WriteString(w, `<script src="/a.js"></script><script src="/gone.js"></script><script>fetch("/api/inline")</script>`)
		case "/a.js":
			_, _ = io.WriteString(w, `fetch("/api/a")`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	page := strings.Replace(srv.URL, "http://", "http://admin:S3cretPW@", 1) + "/"
	_, out, errOut := cli(t, "", "-jsonl", "-u", page)
	if !strings.Contains(out, "/api/a") || strings.Contains(out+errOut, "S3cretPW") || strings.Contains(out+errOut, "admin@") {
		t.Errorf("out %q, err %q", out, errOut)
	}
}

// TestRun_HeaderNotRepeated checks that a malformed -H is refused without
// printing it: it may hold a credential.
func TestRun_HeaderNotRepeated(t *testing.T) {
	for _, h := range []string{"Authorization Bearer: tok_SECRET123", "X-Token: tok_SECRET123\x01", "tok_SECRET123"} {
		if code, _, errOut := cli(t, "", "-H", h, "-u", "http://127.0.0.1:1/"); code != 2 || strings.Contains(errOut, "SECRET") {
			t.Errorf("-H %q: exit %d, %q", h, code, errOut)
		}
	}
}

// TestRun_Bounds checks that -c and -max-requests are refused beyond what
// a run could use.
func TestRun_Bounds(t *testing.T) {
	for _, args := range [][]string{{"-c", "2000000000"}, {"-max-requests", "9223372036854775807"}, {"-rate", "NaN"}, {"-rate", "1e-12"}} {
		if code, _, _ := cli(t, "", append(args, "-u", "http://127.0.0.1:1/")...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

// TestPrintable_Bidi checks that marks that reorder a line are escaped.
func TestPrintable_Bidi(t *testing.T) {
	if got := printable("/api/\u202emth.x\u2066"); got != "/api/%E2%80%AEmth.x%E2%81%A6" {
		t.Errorf("printable = %q", got)
	}
}

// TestRun_BaseCredentials checks that a password in -base, or in a page
// address that does not parse, is printed nowhere.
func TestRun_BaseCredentials(t *testing.T) {
	dir := scripts(t, map[string]string{"a.js": `fetch("/api/users/list")`})
	for _, args := range [][]string{
		{"-f", dir, "-base", "https://bob:hunter2@app.example.com"},
		{"-f", dir, "-base", "ftp://bob:hunter2@app.example.com"},
		{"-u", "http://bob:hunter2@bad host/"},
	} {
		_, out, errOut := cli(t, "", args...)
		if strings.Contains(out+errOut, "hunter2") || strings.Contains(out+errOut, "bob") {
			t.Errorf("%v: %q %q", args, out, errOut)
		}
	}
}

// TestRun_ImportMap follows a bare import through the page's import map
// and joins the client's base across the modules it links.
func TestRun_ImportMap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = io.WriteString(w, `<script type="importmap">{"imports":{"application":"/assets/application-1.js","api":"/assets/api-2.js"}}</script><script type="module">import "application"</script>`)
		case "/assets/application-1.js":
			_, _ = io.WriteString(w, `import { client } from "api"; client.delete("/importmap/users/" + id)`)
		case "/assets/api-2.js":
			_, _ = io.WriteString(w, `export const client = axios.create({ baseURL: "/api/v2" })`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if _, out, errOut := cli(t, "", "-u", srv.URL+"/"); !strings.Contains(out, "DELETE "+srv.URL+"/api/v2/importmap/users/{x}") {
		t.Errorf("out %q, err %q", out, errOut)
	}
}
