package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// An input is one reading by jsroutes: a directory of scripts read with -f,
// or a page the gate's proxy serves, read with -u.
type input struct {
	name   string
	args   []string     // what to read: -f DIR [-base URL], or -u PAGE
	origin string       // a page's origin, cut from the routes printed
	site   http.Handler // what the proxy serves at origin; nil for a directory
}

// The base the wrappers benchmark gives -base (bench/wrappers/score.py).
const wrappersOrigin = "http://bench.invalid"

// Pages served from a directory get an origin of their own on a port nothing
// listens on: only the proxy is ever asked for them.
const firstStaticPort = 19000

type collector struct {
	inputs []input
	notes  []string
	port   int
}

func (c *collector) dir(name, path string, extra ...string) {
	c.inputs = append(c.inputs, input{name: name, args: append([]string{"-f", path}, extra...)})
}

func (c *collector) page(name, origin, path string, site http.Handler) {
	c.inputs = append(c.inputs, input{name: name, args: []string{"-u", origin + path}, origin: origin, site: site})
}

func (c *collector) static(name, dir, path string) {
	origin := "http://127.0.0.1:" + strconv.Itoa(firstStaticPort+c.port)
	c.port++
	c.page(name, origin, path, staticSite(dir))
}

// collect finds every input under root and in the manifest, sorted by name.
func collect(root, manifest string) ([]input, []string, error) {
	c := &collector{}
	if err := c.apps(filepath.Join(root, "bench/apps/snapshot")); err != nil {
		return nil, nil, err
	}
	c.dirs("realworld", filepath.Join(root, "bench/realworld/work/dist"), nil)
	pages, err := wrapperPages(filepath.Join(root, "bench/wrappers/truth.json"))
	if err != nil {
		return nil, nil, err
	}
	c.dirs("wrappers", filepath.Join(root, "bench/wrappers/work/dist"), func(app string) []string {
		page, ok := pages[app]
		if !ok {
			page = "/"
		}
		return []string{"-base", wrappersOrigin + page}
	})
	for _, b := range []string{"vite", "webpack"} {
		d := filepath.Join(root, "bench/clients/dist", b)
		if _, err := os.Stat(d); err != nil {
			c.notes = append(c.notes, d+": not built (bench/clients/build.sh)")
			continue
		}
		c.dir("clients/"+b, d)
		c.static("clients/"+b+"-page", d, "/")
	}
	if err := c.manifest(manifest); err != nil {
		return nil, nil, err
	}
	sort.Slice(c.inputs, func(i, j int) bool { return c.inputs[i].name < c.inputs[j].name })
	for i := 1; i < len(c.inputs); i++ {
		if c.inputs[i].name == c.inputs[i-1].name {
			return nil, nil, fmt.Errorf("two inputs named %s", c.inputs[i].name)
		}
	}
	return c.inputs, c.notes, nil
}

// apps adds each app of the bench/apps snapshot (score.py --snapshot).
func (c *collector) apps(dir string) error {
	indexes, _ := filepath.Glob(filepath.Join(dir, "*", "index.json"))
	if len(indexes) == 0 {
		c.notes = append(c.notes, dir+": no snapshot (bench/apps/README.md, score.py --snapshot)")
	}
	for _, index := range indexes {
		s, page, err := loadSnapshot(index)
		if err != nil {
			return err
		}
		u, err := url.Parse(page)
		if err != nil || u.Host == "" {
			return fmt.Errorf("%s: page %q is no URL", index, page)
		}
		c.page("apps/"+filepath.Base(filepath.Dir(index)), u.Scheme+"://"+u.Host, u.RequestURI(), s)
	}
	return nil
}

// dirs adds each directory under parent; base gives an app's further flags.
func (c *collector) dirs(group, parent string, base func(string) []string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		c.notes = append(c.notes, parent+": not built (bench/"+group+"/build.sh)")
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var extra []string
		if base != nil {
			extra = base(e.Name())
		}
		c.dir(group+"/"+e.Name(), filepath.Join(parent, e.Name()), extra...)
	}
}

func wrapperPages(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var truth struct {
		Apps map[string]struct {
			Page string `json:"page"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(b, &truth); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	pages := map[string]string{}
	for app, info := range truth.Apps {
		if info.Page != "" {
			pages[app] = info.Page
		}
	}
	return pages, nil
}

// manifest reads the local inputs, one per line:
//
//	dir NAME PATH [-base URL]
//	site NAME PATH PAGEPATH
//
// A missing manifest is no error: it is for corpora of one machine.
func (c *collector) manifest(path string) error {
	text, err := lines(path)
	for n, line := range text {
		w := strings.Fields(line)
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		switch {
		case w[0] == "dir" && len(w) == 3:
			c.dir(w[1], w[2])
		case w[0] == "dir" && len(w) == 5 && w[3] == "-base":
			c.dir(w[1], w[2], "-base", w[4])
		case w[0] == "site" && len(w) == 4:
			c.static(w[1], w[2], w[3])
		default:
			return fmt.Errorf("%s:%d: want 'dir NAME PATH [-base URL]' or 'site NAME PATH PAGEPATH'", path, n+1)
		}
	}
	return err
}
