package consul

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type failureRule struct {
	status int
	count  int
}

// FaultProxy is a test-local HTTP reverse proxy. It can add latency, block and
// heal traffic, and inject a bounded number of HTTP failures for exact
// method/path pairs.
type FaultProxy struct {
	target *url.URL
	server *http.Server
	ln     net.Listener

	latencyNanos atomic.Int64

	mu          sync.Mutex
	blocked     bool
	blockChange chan struct{}
	failures    map[string]failureRule
	counts      map[string]int
	errors      int

	closed atomic.Bool
}

func NewFaultProxy(target string) (*FaultProxy, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("parse proxy target: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen proxy: %w", err)
	}
	p := &FaultProxy{
		target:      u,
		ln:          ln,
		blockChange: make(chan struct{}),
		failures:    make(map[string]failureRule),
		counts:      make(map[string]int),
	}

	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   3 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          64,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   3 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	reverse := httputil.NewSingleHostReverseProxy(u)
	reverse.Transport = transport
	reverse.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		p.mu.Lock()
		p.errors++
		p.mu.Unlock()
		http.Error(w, "proxy upstream failure", http.StatusBadGateway)
	}

	p.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Method + " " + r.URL.Path
			p.mu.Lock()
			p.counts[key]++
			blocked := p.blocked
			p.mu.Unlock()

			if blocked {
				if hijacker, ok := w.(http.Hijacker); ok {
					conn, _, err := hijacker.Hijack()
					if err == nil {
						_ = conn.Close()
						return
					}
				}
				http.Error(w, "proxy blocked", http.StatusServiceUnavailable)
				return
			}
			if delay := time.Duration(p.latencyNanos.Load()); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-r.Context().Done():
					if !timer.Stop() {
						<-timer.C
					}
					return
				case <-timer.C:
				}
			}
			if status := p.consumeFailure(key); status != 0 {
				http.Error(w, fmt.Sprintf("injected %d", status), status)
				return
			}
			reverse.ServeHTTP(w, r)
		}),
	}
	go func() {
		_ = p.server.Serve(ln)
	}()
	return p, nil
}

func (p *FaultProxy) consumeFailure(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	rule, ok := p.failures[key]
	if !ok || rule.count <= 0 {
		return 0
	}
	rule.count--
	if rule.count == 0 {
		delete(p.failures, key)
	} else {
		p.failures[key] = rule
	}
	return rule.status
}

func (p *FaultProxy) URL() string {
	return "http://" + p.ln.Addr().String()
}

func (p *FaultProxy) SetLatency(d time.Duration) {
	p.latencyNanos.Store(int64(d))
}

func (p *FaultProxy) FailNext(method, path string, status, count int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failures[method+" "+path] = failureRule{status: status, count: count}
}

func (p *FaultProxy) RequestCount(method, path string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts[method+" "+path]
}

func (p *FaultProxy) PathPrefixCount(prefix string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for key, count := range p.counts {
		parts := strings.SplitN(key, " ", 2)
		if len(parts) == 2 && strings.HasPrefix(parts[1], prefix) {
			total += count
		}
	}
	return total
}

func (p *FaultProxy) ErrorCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.errors
}

func (p *FaultProxy) Block() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.blocked = true
}

func (p *FaultProxy) Heal() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.blocked {
		return
	}
	p.blocked = false
	close(p.blockChange)
	p.blockChange = make(chan struct{})
}

func (p *FaultProxy) waitUnblocked(ctx context.Context) error {
	p.mu.Lock()
	if !p.blocked {
		p.mu.Unlock()
		return nil
	}
	ch := p.blockChange
	p.mu.Unlock()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	}
}

func (p *FaultProxy) Close() error {
	if p == nil || p.closed.Swap(true) {
		return nil
	}
	p.Heal()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.server.Shutdown(ctx)
	_ = p.ln.Close()
	if err != nil && !strings.Contains(err.Error(), "closed") {
		return err
	}
	return nil
}
