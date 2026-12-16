//go:build unix

package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestOutput_Files checks how -o makes and replaces its file: a new file
// takes the umask's mode, a replaced one keeps its own, and a dangling
// symbolic link is written through.
func TestOutput_Files(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		c := &config{out: name}
		w, finish, err := c.output(io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		w.emit(record{URL: "/api/x"})
		if err := finish(); err != nil {
			t.Fatal(err)
		}
	}
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	fresh := filepath.Join(dir, "fresh.txt")
	write(fresh)
	if st, _ := os.Stat(fresh); st.Mode().Perm() != 0o600 {
		t.Errorf("new file mode %v under umask 077", st.Mode().Perm())
	}
	kept := filepath.Join(dir, "kept.txt")
	if err := os.WriteFile(kept, nil, 0o640); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(kept, 0o640)
	write(kept)
	if st, _ := os.Stat(kept); st.Mode().Perm() != 0o640 {
		t.Errorf("replaced file mode %v, want 0640", st.Mode().Perm())
	}
	link := filepath.Join(dir, "dang")
	if err := os.Symlink("missing.txt", link); err != nil {
		t.Fatal(err)
	}
	write(link)
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Error("the symbolic link was replaced")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "missing.txt")); err != nil || !strings.Contains(string(b), "/api/x") {
		t.Errorf("its target: %q, %v", b, err)
	}
}

// TestThrough checks that a relative link is followed from its directory
// as the system follows it, not by cleaning the path first.
func TestThrough(t *testing.T) {
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "x", "y"), 0o755))
	must(os.Symlink(filepath.Join("x", "y"), filepath.Join(root, "a")))
	must(os.Symlink(filepath.Join("..", "z"), filepath.Join(root, "x", "y", "out")))
	got, err := through(filepath.Join(root, "a", "out"))
	want, _ := filepath.EvalSymlinks(filepath.Join(root, "x"))
	if err != nil || got != filepath.Join(want, "z") {
		t.Errorf("through = %q, %v; want %q", got, err, filepath.Join(want, "z"))
	}
}

// TestThrough_LinkInLink checks a relative link whose own path goes
// through another link before "..".
func TestThrough_LinkInLink(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"x/y", "q/r"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "q", "r"), filepath.Join(root, "x", "y", "s")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("s/../z", filepath.Join(root, "x", "y", "out")); err != nil {
		t.Fatal(err)
	}
	got, err := through(filepath.Join(root, "x", "y", "out"))
	want, _ := filepath.EvalSymlinks(filepath.Join(root, "q"))
	if err != nil || got != filepath.Join(want, "z") {
		t.Errorf("through = %q, %v; want %q", got, err, filepath.Join(want, "z"))
	}
}

// TestOutput_Descriptor checks that -o names an open descriptor, as
// /dev/stdout does, and is written to through it.
func TestOutput_Descriptor(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	c := &config{out: fmt.Sprintf("/dev/fd/%d", f.Fd())}
	if _, err := os.Stat(c.out); err != nil {
		t.Skip("no /dev/fd")
	}
	w, finish, err := c.output(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	w.emit(record{URL: "/api/x"})
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.Name()); !strings.Contains(string(b), "/api/x") {
		t.Errorf("wrote %q", b)
	}
}

// TestDescriptor checks which paths name an open descriptor.
func TestDescriptor(t *testing.T) {
	for p, want := range map[string]bool{
		"/dev/fd/1": true, "/proc/self/fd/1": true, "/proc/42/fd/3": true,
		"/dev/null": false, "/tmp/fd/1": false, "/proc/self/status": false, "out.txt": false,
	} {
		if descriptor(p) != want {
			t.Errorf("descriptor(%q) = %v", p, !want)
		}
	}
}
