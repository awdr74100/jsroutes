package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

type ctxKey struct{}

// pageOf returns the page a request is made for.
func pageOf(ctx context.Context) *page {
	p, _ := ctx.Value(ctxKey{}).(*page)
	return p
}

// errPrivate marks a refused request from a public page to a private
// address.
var errPrivate = errors.New("a public page's request to a private address")

// Dial modes: scripts of a public page, scripts of a private page, and the
// page itself, whose first connection decides which it is.
type dialMode int

const (
	guarded dialMode = iota
	open
	firstDecides
)

// privateConn judges the address a connection reached. Tests replace it
// to stand a loopback address in for a public one.
var privateConn = private

type stateKey struct{}

// reqState is what one call of get learns while its request runs: the
// proxy it went through, the connections it used, and - for a page - where
// its first connection went, which decides where the rest may go.
type reqState struct {
	mu        sync.Mutex
	page      bool   // the request is for a page, not a script
	proxy     string // host:port of the proxy chosen for the current hop, if any
	host      string // the current hop's host
	conns     int    // connections used: one per request written, retries and redirects included
	allowed   int    // connections the request may use
	cancel    context.CancelFunc
	decided   bool // a page's first connection was made
	private   bool // ... and reached a private address
	last      netip.Addr
	proxied   bool       // the last connection was to a proxy
	overflow  bool       // the allowance ran out
	refused   bool       // a public page's hop reached a private address
	unguarded bool       // a connection whose socket could not be found
	guard     *guardConn // the socket carrying the request now
}

func stateOf(ctx context.Context) *reqState {
	s, _ := ctx.Value(stateKey{}).(*reqState)
	return s
}

// withState returns ctx carrying a new request state, and a trace that
// keeps it. Every connection the transport uses, pooled or new, is
// counted, and one past the allowance cancels the request. A page is
// decided by the connection its first hop actually reached - or, through
// a proxy, by its host's form - and a public page's later hop that
// reaches a private address is cancelled, pooled connections included.
func withState(ctx context.Context, allowed int, page bool) (context.Context, *reqState) {
	ctx, cancel := context.WithCancel(ctx)
	s := &reqState{allowed: allowed, cancel: cancel, page: page}
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.conns++
		if s.conns > s.allowed {
			s.overflow = true
		}
		// the connection is told whose request it carries before anything
		// is written on it, so a request past the allowance writes nothing
		// even where the cancel below loses its race with the write - a
		// retry the transport makes on another connection, unseen by us
		g := guardOf(info.Conn)
		if g == nil {
			// a connection the guard cannot see under is not used: a
			// request on it could go past the allowance unseen
			s.unguarded = true
			s.cancel()
			return
		}
		g.carry(s)
		s.guard = g
		if s.overflow {
			if cancelOnOverflow {
				s.cancel()
			}
			return
		}
		s.proxied = s.proxy != ""
		if s.proxied {
			if s.page && !s.decided {
				s.decided, s.private = true, privateHost(s.host)
			}
			return
		}
		ap, err := netip.ParseAddrPort(info.Conn.RemoteAddr().String())
		if err != nil {
			s.refused = s.page
			s.cancel()
			return
		}
		s.last = ap.Addr()
		switch {
		case !s.page:
		case !s.decided:
			s.decided, s.private = true, privateConn(s.last)
		case !s.private && privateConn(s.last):
			s.refused = true
			s.cancel()
		}
	}}
	return httptrace.WithClientTrace(context.WithValue(ctx, stateKey{}, s), trace), s
}

// cancelOnOverflow is false only in tests, to stand for a cancel that loses
// its race with the transport's write.
var cancelOnOverflow = true

// spentState reports whether s has used more connections than it may.
func (s *reqState) spentState() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overflow
}

// guardConn is a dialled socket that refuses to write for a request past
// its allowance. What a request is handed may wrap it - a TLS connection,
// TLS inside a proxy's TLS - and is unwrapped down to it.
type guardConn struct {
	net.Conn
	mu sync.Mutex
	s  *reqState // the request it carries now
}

func guard(c net.Conn) net.Conn { return &guardConn{Conn: c} }

// guardOf finds the socket under c, or nil.
func guardOf(c net.Conn) *guardConn {
	for range 8 { // TLS in TLS is two layers; more is no transport's
		switch v := c.(type) {
		case *guardConn:
			return v
		case interface{ NetConn() net.Conn }:
			c = v.NetConn()
		default:
			return nil
		}
	}
	return nil
}

func (g *guardConn) carry(s *reqState) {
	g.mu.Lock()
	g.s = s
	g.mu.Unlock()
}

// release forgets s once its response is read, so an idle connection does
// not keep a finished request alive.
func (g *guardConn) release(s *reqState) {
	g.mu.Lock()
	if g.s == s {
		g.s = nil
	}
	g.mu.Unlock()
}

func (g *guardConn) Write(p []byte) (int, error) {
	g.mu.Lock()
	s := g.s
	g.mu.Unlock()
	if s != nil && s.spentState() {
		return 0, errLimit
	}
	return g.Conn.Write(p)
}

// errUnguarded marks a request on a connection whose socket the budget's
// guard could not find.
var errUnguarded = errors.New("a connection the request budget cannot guard")

// stopped returns why the trace stopped the request, if it did, and
// whether the connections it used are counted as they are; s.mu is held.
func (s *reqState) stopped() (error, bool) {
	switch {
	case s.unguarded:
		return errUnguarded, false
	case s.refused:
		return errPrivate, false
	case s.overflow:
		return errLimit, true
	}
	return nil, false
}

// used reports whether s has used every connection it may: a new one would
// be past the allowance, so it is not even dialled.
func (s *reqState) used() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns >= s.allowed
}

// done ends the request's hold on its connection.
func (s *reqState) done() {
	s.mu.Lock()
	g := s.guard
	s.mu.Unlock()
	if g != nil {
		g.release(s)
	}
}

// dialer returns a dial function for a mode. A guarded dial refuses
// private addresses. A page's dial may reach any address until its first
// connection is made, and after that only public ones unless that
// connection was private. The check runs on the address actually
// connected to, after resolution, so DNS rebinding cannot get past it.
// The request's own proxy is always dialled.
func (f *Fetcher) dialer(mode dialMode) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: f.opts.Timeout}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		s := stateOf(ctx)
		if s != nil && s.used() {
			// a retry past the allowance: no connection, no handshake, no
			// name sent in a TLS hello
			return nil, errLimit
		}
		if mode == open || s != nil && s.isProxy(addr) {
			return dialGuarded(ctx, d, network, addr)
		}
		g := *d
		g.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%s: %w", address, errPrivate)
			}
			if mode == firstDecides && (s == nil || s.mayReach()) {
				return nil
			}
			if privateConn(ap.Addr()) {
				return fmt.Errorf("%s: %w", address, errPrivate)
			}
			return nil
		}
		return dialGuarded(ctx, &g, network, addr)
	}
}

func dialGuarded(ctx context.Context, d *net.Dialer, network, addr string) (net.Conn, error) {
	c, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return guard(c), nil
}

func (s *reqState) isProxy(addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proxy != "" && s.proxy == addr
}

// mayReach reports whether a page's dial may reach a private address: its
// first connection is still to be made, or was private.
func (s *reqState) mayReach() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.decided || s.private
}

// pagePrivate reports how a page's first connection was decided, and
// whether it was.
func (s *reqState) pagePrivate() (private, decided bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.private, s.decided
}

// spent reports whether the request has used every connection it may.
func (s *reqState) spent() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns >= s.allowed {
		s.overflow = true
	}
	return s.overflow
}

// pacer holds, per host, when its next request may go.
type pacer struct {
	interval time.Duration
	mu       sync.Mutex
	due      map[string]time.Time
}

// wait blocks until a request to host may go, or ctx ends.
func (p *pacer) wait(ctx context.Context, host string) error {
	if p.interval <= 0 {
		return nil
	}
	p.mu.Lock()
	now := time.Now()
	at := now
	if due := p.due[host]; due.After(now) {
		at = due
	}
	p.due[host] = at.Add(p.interval)
	p.mu.Unlock()
	if wait := at.Sub(now); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// paced sends each request - every redirect hop too - no sooner than the
// rate allows for its host, and gives it its timeout only once it is sent:
// time spent waiting for the rate is not time the server took.
type paced struct {
	next    http.RoundTripper
	pacer   *pacer
	timeout time.Duration
}

func (t *paced) RoundTrip(req *http.Request) (*http.Response, error) {
	if s := stateOf(req.Context()); s != nil && s.spent() {
		return nil, errLimit // a redirect past the allowance is not sent
	}
	if err := t.pacer.wait(req.Context(), hostKey(req.URL)); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(req.Context(), t.timeout)
	res, err := t.next.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	res.Body = &cancelOnClose{res.Body, cancel}
	return res, nil
}

// CloseIdleConnections passes the call on: without it, [http.Client]'s own
// finds no way to the transport, and a Fetcher's Close released nothing.
func (t *paced) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// cancelOnClose ends a request's timeout once its body is read.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnClose) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}
