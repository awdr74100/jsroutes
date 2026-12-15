package literal

import (
	"slices"
	"testing"
)

// Paths keeps route-like strings without query or fragment, and skips
// assets, hosts, system paths and paths without a name.
func TestPaths(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{`fetch("/api/users")`, []string{"/api/users"}},
		{`a='/api/users';b="/api/users"`, []string{"/api/users"}},
		{"get(`/users/${u.id}/posts`)", []string{"/users/{x}/posts"}},
		{`x("/search?q=1#top")`, []string{"/search"}},
		{`x("/api/v2/")`, []string{"/api/v2/"}},
		{`x("/projects/{projectId}/tasks");y("/users/:id");z("/locales/{{lng}}/ns")`, []string{"/projects/{x}/tasks", "/users/{x}", "/locales/{x}/ns"}},
		{`x("/a/{x y}/b")`, nil},
		// not routes: static assets, a protocol-relative host, system
		// paths, no letters, a path with ..
		{`x("/logo.png");y("/main.js");z("/app.css")`, nil},
		{`x("//cdn.example.com/a")`, nil},
		{`x("/etc/passwd");y("/proc/self")`, nil},
		{`x("/");y("/1/2")`, nil},
		{`x("/a/../b")`, nil},
		{`x("api/users")`, nil},
	} {
		if got := Paths(c.src); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.src, got, c.want)
		}
	}
}
