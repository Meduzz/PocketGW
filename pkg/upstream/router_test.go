package upstream

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Meduzz/PocketGW/pkg/config"
)

// blackHole is an unroutable TEST-NET-1 address: dials time out or
// report no route, standing in for dropped VPN packets.
const blackHole = "http://192.0.2.1:8080/v1"

func closedURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr + "/v1"
}

func echo(t *testing.T, name string) (base string, hits func() int) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		io.WriteString(w, name+" "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() int { return int(n.Load()) }
}

func do(t *testing.T, r *Router, p *config.Provider, path string) (int, string) {
	t.Helper()
	resp, err := r.Do(context.Background(), p, http.MethodGet, path, nil)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestFailoverToFallback(t *testing.T) {
	r := New()
	fb, fbHits := echo(t, "fb")
	p := &config.Provider{Slug: "fo1", URL: closedURL(t), Fallback: fb + "/v1"}

	if code, body := do(t, r, p, "/chat/completions"); code != 200 || body != "fb /v1/chat/completions" {
		t.Fatalf("got %d %q", code, body)
	}
	if fbHits() != 1 {
		t.Fatalf("fallback hits %d, want 1", fbHits())
	}
}

func TestStickyAfterFailover(t *testing.T) {
	r := New()
	fb, fbHits := echo(t, "fb")
	primary := closedURL(t)
	p := &config.Provider{Slug: "sticky", URL: primary, Fallback: fb + "/v1"}

	do(t, r, p, "/models") // failover pins the fallback

	ln, err := net.Listen("tcp", strings.TrimSuffix(strings.TrimPrefix(primary, "http://"), "/v1"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var primaryHits atomic.Int64
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { // primary "back online"
		primaryHits.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))

	do(t, r, p, "/models")
	if primaryHits.Load() != 0 {
		t.Fatal("primary probed despite pinned fallback")
	}
	if fbHits() != 2 {
		t.Fatalf("fallback hits %d, want 2", fbHits())
	}
}

func TestHTTPResponseIsNotConnectFailure(t *testing.T) {
	r := New()
	fb, fbHits := echo(t, "fb")
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer primary.Close()

	p := &config.Provider{Slug: "http500", URL: primary.URL, Fallback: fb}
	resp, err := r.Do(context.Background(), p, http.MethodGet, "/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || fbHits() != 0 {
		t.Fatalf("status %d fbHits %d, want 500 and 0", resp.StatusCode, fbHits())
	}
}

func TestBothEndpointsDown(t *testing.T) {
	r := New()
	p := &config.Provider{Slug: "dead", URL: closedURL(t), Fallback: closedURL(t)}

	_, err := r.Do(context.Background(), p, http.MethodGet, "/x", nil)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if n := strings.Count(err.Error(), "http://127.0.0.1"); n < 2 {
		t.Fatalf("want both endpoints reported, got %q", err)
	}
}

func TestClientContextCancelNoFallback(t *testing.T) {
	r := New()
	fb, fbHits := echo(t, "fb")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p := &config.Provider{Slug: "cancel", URL: "http://127.0.0.1:1", Fallback: fb}
	if _, err := r.Do(ctx, p, http.MethodGet, "/x", nil); err == nil {
		t.Fatal("want canceled error, got nil")
	}
	if fbHits() != 0 {
		t.Fatalf("fallback hits %d, want 0 on client cancel", fbHits())
	}
}

func TestDialTimeoutTriggersFallback(t *testing.T) {
	r := newRouter(150 * time.Millisecond)
	fb, fbHits := echo(t, "fb")

	p := &config.Provider{Slug: "blackhole", URL: blackHole, Fallback: fb}
	start := time.Now()
	if _, body := do(t, r, p, "/x"); !strings.HasPrefix(body, "fb") {
		t.Fatalf("body %q, want fb", body)
	}
	if fbHits() != 1 || time.Since(start) > 3*time.Second {
		t.Fatalf("hits %d after %v, want 1 quickly", fbHits(), time.Since(start))
	}
}

func TestOrderPinnedFirst(t *testing.T) {
	r := New()
	p := &config.Provider{Slug: "ord", URL: "http://a/v1", Fallback: "http://b/v1"}

	if got := r.order(p); got[0] != p.URL || len(got) != 2 {
		t.Fatalf("unpinned order %v, want primary first of two", got)
	}
	r.pin(p.Slug, p.Fallback)
	if got := r.order(p); got[0] != p.Fallback || len(got) != 2 {
		t.Fatalf("pinned order %v, want fallback first", got)
	}

	only := &config.Provider{Slug: "ord", URL: "http://a/v1"} // fallback removed from config
	if got := r.order(only); len(got) != 2 || got[0] != p.Fallback {
		t.Fatalf("order with stale pin %v, want pinned fallback then primary", got)
	}
}
