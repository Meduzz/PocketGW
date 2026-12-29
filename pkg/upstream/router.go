// Package upstream sends requests to a provider's endpoints,
// preferring the last one that connected and falling back on
// connect-phase failures only, so a request that reached the
// wire is never replayed.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Meduzz/PocketGW/pkg/config"
)

// DialTimeout bounds connection setup only; streams may run for minutes.
const DialTimeout = 2 * time.Second

type Router struct {
	http *http.Client

	mu   sync.Mutex
	pins map[string]string // provider slug -> endpoint pinned by the last successful connect
}

func New() *Router { return newRouter(DialTimeout) }

func newRouter(dialTimeout time.Duration) *Router {
	d := &net.Dialer{Timeout: dialTimeout}
	return &Router{
		http: &http.Client{Transport: &http.Transport{
			DialContext:         d.DialContext,
			ForceAttemptHTTP2:   true,
			MaxIdleConns:        32,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		}},
		pins: map[string]string{},
	}
}

// Do sends method path body (path relative to the provider base, e.g.
// "/chat/completions") to p's endpoints, pinned one first. Only
// connect-phase failures trigger the next endpoint; a received
// response, however bad, is returned as-is.
func (r *Router) Do(ctx context.Context, p *config.Provider, method, path string, body io.Reader) (*http.Response, error) {
	base, err := http.NewRequestWithContext(ctx, method, p.URL+path, body)
	if err != nil {
		return nil, err
	}
	if p.Secret != "" { // same server, whichever door we knock on
		base.Header.Set("Authorization", "Bearer "+p.Secret)
	}
	if body != nil { // every gateway request body is OpenAI JSON
		base.Header.Set("Content-Type", "application/json")
	}

	order := r.order(p)
	var errs []error
	for i, endpoint := range order {
		u, err := url.Parse(strings.TrimRight(endpoint, "/") + path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", endpoint, err)
		}
		req := base.Clone(ctx)
		req.URL = u
		if base.GetBody != nil { // fresh reader per attempt; retries only happen pre-wire
			req.Body, _ = base.GetBody()
		}

		resp, err := r.http.Do(req)
		if err == nil {
			if i > 0 { // failover healed the pin, or confirmed a new environment
				slog.Info("endpoint pinned", "provider", p.Slug, "url", endpoint)
				r.pin(p.Slug, endpoint)
			}
			return resp, nil
		}
		last := i == len(order)-1
		if ctx.Err() != nil || !connectFails(err) || last {
			return nil, errors.Join(append(errs, fmt.Errorf("%s: %w", endpoint, err))...)
		}
		errs = append(errs, fmt.Errorf("%s: %w", endpoint, err))
		slog.Warn("endpoint unreachable, falling back", "provider", p.Slug, "url", endpoint, "error", err)
	}
	panic("unreachable")
}

// order lists endpoints pinned-first; primary first when nothing is pinned.
func (r *Router) order(p *config.Provider) []string {
	pinned := r.pinFor(p.Slug)
	order := make([]string, 0, 2)
	if pinned != "" {
		order = append(order, pinned)
	}
	for _, e := range []string{p.URL, p.Fallback} {
		if e != "" && e != pinned {
			order = append(order, e)
		}
	}
	return order
}

func (r *Router) pinFor(slug string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pins[slug]
}

func (r *Router) pin(slug, endpoint string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pins[slug] = endpoint
}

// connectFails reports failures from before the request hit the wire:
// dial (refused, no route, dial timeout), DNS, and transport dial
// timeouts (context.DeadlineExceeded, set by net/http only for dials).
func connectFails(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}
