package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// proxy is what jsroutes is given as -proxy: it answers for each page's
// origin from that page's site, and 404 for everything else. Nothing is
// fetched from anywhere.
type proxy map[string]http.Handler // by host:port

func (p proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// a request for the proxy itself names no host, and no site is keyed by ""
	if h, ok := p[r.URL.Host]; ok && r.Method == http.MethodGet {
		h.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
}

// A snapshot answers with the responses score.py --snapshot kept, each
// under the request target jsroutes sent it.
type snapshot struct {
	dir       string
	responses map[string]response
}

type response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	File    string            `json:"file"`
}

func loadSnapshot(index string) (snapshot, string, error) {
	b, err := os.ReadFile(index)
	if err != nil {
		return snapshot{}, "", err
	}
	var doc struct {
		Page      string              `json:"page"`
		Responses map[string]response `json:"responses"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return snapshot{}, "", fmt.Errorf("%s: %w", index, err)
	}
	return snapshot{filepath.Dir(index), doc.Responses}, doc.Page, nil
}

func (s snapshot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	res, ok := s.responses[r.RequestURI]
	if !ok || filepath.Base(res.File) != res.File {
		http.NotFound(w, r)
		return
	}
	body, err := os.ReadFile(filepath.Join(s.dir, res.File))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for k, v := range res.Headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(res.Status)
	_, _ = w.Write(body)
}

// staticSite serves a directory as a site, as a plain file server would.
func staticSite(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host, r.RequestURI = "", "", r.URL.RequestURI()
		files.ServeHTTP(w, r)
	})
}
