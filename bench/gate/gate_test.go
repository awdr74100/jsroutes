package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The tests run the gate on stand-ins for jsroutes: copies of this test
// binary named old and new, which do what a file named after them in the
// input directory says.
type standin struct {
	Out   []string `json:"out"`   // records as METHOD URL KIND
	Raw   string   `json:"raw"`   // written to stdout after them
	Err   string   `json:"err"`   // written to stderr
	Exit  int      `json:"exit"`  // exit status
	Sleep string   `json:"sleep"` // time to take first
}

// TestMain lets the test binary stand in for jsroutes when the gate runs it.
func TestMain(m *testing.M) {
	if os.Getenv("GATE_STANDIN") != "" {
		os.Exit(standinMain())
	}
	os.Exit(m.Run())
}

func standinMain() int {
	who := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	var dir string
	for i, a := range os.Args {
		if a == "-f" && i+1 < len(os.Args) {
			dir = os.Args[i+1]
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, who+".json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	var s standin
	if err := json.Unmarshal(b, &s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if s.Sleep != "" {
		d, _ := time.ParseDuration(s.Sleep)
		time.Sleep(d)
	}
	for _, l := range s.Out {
		f := strings.SplitN(l, " ", 3)
		m := f[0]
		if m == "-" {
			m = ""
		}
		j, _ := json.Marshal(map[string]string{"method": m, "url": f[1], "kind": f[2]})
		fmt.Println(string(j))
	}
	fmt.Print(s.Raw)
	fmt.Fprint(os.Stderr, s.Err)
	return s.Exit
}

// standins copies this test binary to DIR/old and DIR/new.
func standins(t *testing.T) (string, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"old", "new"} {
		p := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			p += ".exe"
		}
		if err := os.WriteFile(p, b, 0o700); err != nil { // a test binary must be executable
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	t.Setenv("GATE_STANDIN", "1")
	return paths[0], paths[1]
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

var two = []string{"GET /api/a built", "- /login literal"}

// TestGate_Verdicts runs the gate on stand-ins for each verdict: pass,
// a crash, a timeout, a lost route, an allowed one, a slowdown.
func TestGate_Verdicts(t *testing.T) {
	oldBin, newBin := standins(t)
	tests := []struct {
		name     string
		old, new standin
		allow    string
		timeout  string // -timeout; 20s where empty
		code     int
		want     []string // in the output
	}{
		{name: "same", old: standin{Out: two}, new: standin{Out: two}, code: 0, want: []string{"ok", "PASS"}},
		{
			name: "added passes", old: standin{Out: two[:1]}, new: standin{Out: two}, code: 0,
			want: []string{"1 added", "+ - /login literal", "PASS"},
		},
		{
			name: "removed fails", old: standin{Out: two}, new: standin{Out: two[:1]}, code: 1,
			want: []string{"REMOVED", "- - /login literal", "FAIL"},
		},
		{
			name: "a literal resolved with its method is kept",
			old:  standin{Out: []string{"- /api/users literal"}}, new: standin{Out: []string{"GET /api/users built"}},
			code: 0, want: []string{"ok", "PASS"},
		},
		{
			name: "another kind with the same method is kept",
			old:  standin{Out: []string{"POST /api/users literal"}}, new: standin{Out: []string{"POST /api/users built"}},
			code: 0, want: []string{"ok", "PASS"},
		},
		{
			name: "a method changed fails",
			old:  standin{Out: []string{"GET /api/users built"}}, new: standin{Out: []string{"POST /api/users built"}},
			code: 1, want: []string{"REMOVED", "- GET /api/users built", "FAIL"},
		},
		{
			name: "a method lost fails",
			old:  standin{Out: []string{"GET /api/users built"}}, new: standin{Out: []string{"- /api/users literal"}},
			code: 1, want: []string{"REMOVED", "FAIL"},
		},
		{
			name: "removed and allowed", old: standin{Out: two}, new: standin{Out: two[:1]},
			allow: "IN\t- /login\tthe page route is no API route\n", code: 0,
			want: []string{"~ - /login literal  (the page route is no API route)", "PASS"},
		},
		{
			name: "allowed of another kind only", old: standin{Out: two}, new: standin{Out: two[:1]},
			allow: "IN\t- /login built\tnot this one\n", code: 1, want: []string{"REMOVED"},
		},
		{
			name: "allowed on another input", old: standin{Out: two}, new: standin{Out: two[:1]},
			allow: "OTHER\t- /login\tnot here\n", code: 1, want: []string{"REMOVED"},
		},
		{
			name: "fatal error", old: standin{Out: two},
			new:  standin{Err: "runtime: goroutine stack exceeds 1000000000-byte limit\nfatal error: stack overflow\n", Exit: 2},
			code: 1, want: []string{"CRASH", "NEW crashed", "fatal error: stack overflow"},
		},
		{
			name: "panic with exit 0", old: standin{Out: two}, new: standin{Out: two, Err: "panic: boom\n"},
			code: 1, want: []string{"CRASH"},
		},
		{name: "exit 1", old: standin{Out: two}, new: standin{Out: two, Exit: 1}, code: 1, want: []string{"crashed: exit 1"}},
		{
			name: "output cut off", old: standin{Out: two}, new: standin{Out: two, Raw: `{"url":"/api/b","meth`},
			code: 1, want: []string{"unreadable output"},
		},
		{
			name: "timeout", old: standin{Out: two}, new: standin{Out: two, Sleep: "30s"}, timeout: "2s",
			code: 1, want: []string{"TIMEOUT", "NEW timed out"},
		},
		{
			name: "old crash alone passes, however long new takes", old: standin{Err: "panic: old\n", Exit: 2}, new: standin{Out: two, Sleep: "1100ms"},
			code: 0, want: []string{"(old: crashed", "PASS"},
		},
		{
			name: "slower", old: standin{Out: two}, new: standin{Out: two, Sleep: "6s"},
			code: 1, want: []string{"SLOW"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			in := filepath.Join(root, "in")
			if err := os.Mkdir(in, 0o700); err != nil {
				t.Fatal(err)
			}
			writeJSON(t, filepath.Join(in, "old.json"), tt.old)
			writeJSON(t, filepath.Join(in, "new.json"), tt.new)
			list := filepath.Join(root, "inputs")
			allow := filepath.Join(root, "allow")
			if err := os.WriteFile(list, []byte("dir IN "+in+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(allow, []byte(tt.allow), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errb bytes.Buffer
			code := gate([]string{
				"-old", oldBin, "-new", newBin, "-root", root, "-inputs", list, "-allow", allow,
				"-timeout", cmp.Or(tt.timeout, "20s"), "-v",
			}, &out, &errb)
			if code != tt.code {
				t.Errorf("exit %d, want %d\n%s%s", code, tt.code, out.String(), errb.String())
			}
			for _, w := range tt.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output lacks %q:\n%s", w, out.String())
				}
			}
		})
	}
}

// TestGate_CommandLine refuses a wrong command line with exit 2.
func TestGate_CommandLine(t *testing.T) {
	root := t.TempDir()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no binaries", nil, "usage"},
		{"no inputs", []string{"-old", "x", "-new", "y", "-root", root}, "no inputs"},
		{"bad manifest", []string{"-old", "x", "-new", "y", "-root", root, "-inputs", writeFile(t, "dir onlyname\n")}, "want 'dir"},
		{"bad allow list", []string{"-old", "x", "-new", "y", "-root", root, "-allow", writeFile(t, "IN\tGET /a\n")}, "want INPUT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if code := gate(tt.args, &out, &errb); code != 2 {
				t.Errorf("exit %d, want 2", code)
			}
			if !strings.Contains(errb.String(), tt.want) {
				t.Errorf("stderr %q lacks %q", errb.String(), tt.want)
			}
		})
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestCrashReason tells a crash from a clean exit.
func TestCrashReason(t *testing.T) {
	tests := []struct {
		code   int
		stderr string
		crash  bool
	}{
		{0, "", false},
		{0, "fatal error: stack overflow", true},
		{0, "panic: runtime error: index out of range", true},
		{0, "goroutine 1 [running]:", true},
		{1, "", true},
		{-1, "", true}, // killed by a signal
	}
	for _, tt := range tests {
		if got := crashReason(tt.code, tt.stderr) != ""; got != tt.crash {
			t.Errorf("crashReason(%d, %q) = %v, want %v", tt.code, tt.stderr, got, tt.crash)
		}
	}
}

// TestRelative cuts a page's origin from the routes printed.
func TestRelative(t *testing.T) {
	recs := map[string]record{}
	for _, r := range []record{
		{"GET", "http://127.0.0.1:9/api/a", "built"},
		{"", "http://127.0.0.1:9", "literal"},
		{"GET", "http://127.0.0.1:90/api/a", "built"}, // another port
		{"GET", "https://cdn.example/x", "built"},
	} {
		recs[r.line()] = r
	}
	got := relative(recs, "http://127.0.0.1:9")
	for _, want := range []string{
		"GET /api/a built", "- / literal", "GET http://127.0.0.1:90/api/a built", "GET https://cdn.example/x built",
	} {
		if _, ok := got[want]; !ok {
			t.Errorf("relative lacks %q: %v", want, got)
		}
	}
}

// TestTooSlow fails only what is twice as slow and over a second.
func TestTooSlow(t *testing.T) {
	tests := []struct {
		old, new time.Duration
		slow     bool
	}{
		{100 * time.Millisecond, 900 * time.Millisecond, false}, // under a second
		{400 * time.Millisecond, 1200 * time.Millisecond, true},
		{time.Second, 2 * time.Second, false}, // twice, not more
		{time.Second, 2100 * time.Millisecond, true},
	}
	for _, tt := range tests {
		if got := tooSlow(tt.old, tt.new); got != tt.slow {
			t.Errorf("tooSlow(%v, %v) = %v", tt.old, tt.new, got)
		}
	}
}

// TestProxy_ServesOnlyWhatWasKept answers each site from what was kept,
// 404 for anything else.
func TestProxy_ServesOnlyWhatWasKept(t *testing.T) {
	snap := t.TempDir()
	if err := os.WriteFile(filepath.Join(snap, "b1"), []byte("<script src=/a.js></script>"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(snap, "index.json"), map[string]any{
		"page": "http://127.0.0.1:18109/",
		"responses": map[string]response{
			"http://127.0.0.1:18109/":     {Status: 200, Headers: map[string]string{"Content-Type": "text/html"}, File: "b1"},
			"http://127.0.0.1:18109/old":  {Status: 302, Headers: map[string]string{"Location": "/"}, File: "b1"},
			"http://127.0.0.1:18109/evil": {Status: 200, File: "../../etc/passwd"},
		},
	})
	s, page, err := loadSnapshot(filepath.Join(snap, "index.json"))
	if err != nil || page != "http://127.0.0.1:18109/" {
		t.Fatal(page, err)
	}
	static := t.TempDir()
	if err := os.WriteFile(filepath.Join(static, "app.js"), []byte("fetch('/x')"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(proxy{"127.0.0.1:18109": s, "127.0.0.1:19000": staticSite(static)})
	defer srv.Close()
	pu, _ := url.Parse(srv.URL)
	client := &http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyURL(pu)},
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	tests := []struct {
		url    string
		status int
		body   string
		header string
	}{
		{"http://127.0.0.1:18109/", 200, "<script", "text/html"},
		{"http://127.0.0.1:18109/old", 302, "", ""},
		{"http://127.0.0.1:18109/never", 404, "", ""},
		{"http://127.0.0.1:18109/evil", 404, "", ""},
		{"http://127.0.0.1:18110/", 404, "", ""}, // no site there
		{"http://127.0.0.1:19000/app.js", 200, "fetch", ""},
		{"http://127.0.0.1:19000/none.js", 404, "", ""},
	}
	for _, tt := range tests {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, tt.url, nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != tt.status || !strings.Contains(string(body), tt.body) ||
			!strings.Contains(res.Header.Get("Content-Type"), tt.header) {
			t.Errorf("%s: %d %q %q", tt.url, res.StatusCode, res.Header.Get("Content-Type"), body)
		}
	}
	// only a proxied GET is answered: no other method, no request for the
	// proxy itself
	for _, req := range []*http.Request{
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:18109/", nil),
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil),
	} {
		rec := httptest.NewRecorder()
		proxy{"127.0.0.1:18109": s}.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", req.Method, req.RequestURI, rec.Code)
		}
	}
}
