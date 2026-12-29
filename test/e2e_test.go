package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStartEndToEnd(t *testing.T) {
	repo := repoRoot(t)

	bin := filepath.Join(t.TempDir(), "gw")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = repo
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}

	port := freePort(t)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgBody := fmt.Sprintf("port: %d\nsecrets:\n  - gateway\n", port)
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := exec.Command(bin, "start", "--config", cfgPath)
	srv.Stderr = os.Stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srv.Process.Kill()
		_, _ = srv.Process.Wait()
	}()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitReady(t, base)

	t.Run("ping", func(t *testing.T) {
		resp, body := get(t, base+"/ping")
		if resp.StatusCode != http.StatusOK || body != "pong" {
			t.Fatalf("got %d %q, want 200 \"pong\"", resp.StatusCode, body)
		}
	})

	t.Run("models", func(t *testing.T) {
		resp, body := getAuth(t, base+"/v1/models", "Bearer gateway")
		want := `{"object":"list","data":[]}`
		if resp.StatusCode != http.StatusOK || strings.TrimSpace(body) != want {
			t.Fatalf("got %d %q, want 200 %q", resp.StatusCode, body, want)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("content-type %q, want application/json", ct)
		}
	})

	t.Run("api without credentials -> 401", func(t *testing.T) {
		if resp, body := get(t, base+"/v1/models"); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("/v1/models: got %d %q, want 401", resp.StatusCode, body)
		}
		if resp, body := post(t, base+"/v1/chat/completions"); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("/v1/chat/completions: got %d %q, want 401", resp.StatusCode, body)
		}
	})

	t.Run("chat completions errors", func(t *testing.T) {
		if resp, body := postBodyAuth(t, base+"/v1/chat/completions", "Bearer gateway", `{}`); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("/v1/chat/completions: got %d %q, want 400", resp.StatusCode, body)
		}
		if resp, body := postBodyAuth(t, base+"/v1/chat/completion", "Bearer gateway", `{}`); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("/v1/chat/completion: got %d %q, want 404", resp.StatusCode, body)
		}
	})

	t.Run("missing config fails", func(t *testing.T) {
		bad := exec.Command(bin, "start", "--config", filepath.Join(t.TempDir(), "nope.yaml"))
		if err := bad.Run(); err == nil {
			t.Fatal("expected non-zero exit for missing config")
		}
	})
}

func TestChatCompletionEndToEnd(t *testing.T) {
	repo := repoRoot(t)

	bin := filepath.Join(t.TempDir(), "gw")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = repo
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}

	upAuth := make(chan string, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"faker","created":1}]}`)
		case "/v1/chat/completions":
			upAuth <- r.Header.Get("Authorization")
			var got map[string]any
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("upstream decode: %v", err)
			}
			if got["model"] != "faker" {
				t.Errorf("upstream model %v, want \"faker\"", got["model"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			io.WriteString(w, "data: [DONE]\n\n")
		default:
			t.Errorf("unexpected upstream path %q", r.URL.Path)
		}
	}))
	defer up.Close()

	port := freePort(t)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := fmt.Sprintf("port: %d\nproviders:\n  - slug: test\n    url: %s/v1\n    secret: tok\nsecrets:\n  - gateway\n", port, up.URL)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := exec.Command(bin, "start", "--config", cfgPath)
	srv.Stderr = os.Stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srv.Process.Kill()
		_, _ = srv.Process.Wait()
	}()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitReady(t, base)

	resp, body := postBodyAuth(t, base+"/v1/chat/completions", "Bearer gateway",
		`{"model":"test/faker","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(body) != "data: one\n\ndata: [DONE]" {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type %q, want text/event-stream", ct)
	}
	if auth := <-upAuth; auth != "Bearer tok" {
		t.Fatalf("upstream auth %q, want \"Bearer tok\"", auth)
	}
}

// Primary unreachable ("outside the VPN") -> models and chat use the fallback.
func TestFallbackEndToEnd(t *testing.T) {
	repo := repoRoot(t)

	bin := filepath.Join(t.TempDir(), "gw")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = repo
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}

	var chatHits atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"faker","created":1}]}`)
		case "/v1/chat/completions":
			chatHits.Add(1)
			io.WriteString(w, `{"id":"chatcmpl-fb","choices":[]}`)
		default:
			t.Errorf("unexpected upstream path %q", r.URL.Path)
		}
	}))
	defer up.Close()

	port := freePort(t)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := fmt.Sprintf(
		"port: %d\nproviders:\n  - slug: fbtest\n    url: http://127.0.0.1:%d/v1\n    secret: tok\n    fallback: %s/v1\nsecrets:\n  - gateway\n",
		port, freePort(t), up.URL) // closed primary port
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := exec.Command(bin, "start", "--config", cfgPath)
	srv.Stderr = os.Stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srv.Process.Kill()
		_, _ = srv.Process.Wait()
	}()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitReady(t, base)

	t.Run("models via fallback at startup", func(t *testing.T) {
		resp, body := getAuth(t, base+"/v1/models", "Bearer gateway")
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "fbtest/faker") {
			t.Fatalf("got %d %q, want fbtest/faker listed", resp.StatusCode, body)
		}
	})

	t.Run("chat via fallback", func(t *testing.T) {
		resp, body := postBodyAuth(t, base+"/v1/chat/completions", "Bearer gateway",
			`{"model":"fbtest/faker","messages":[{"role":"user","content":"hi"}]}`)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, "chatcmpl-fb") {
			t.Fatalf("got %d %q", resp.StatusCode, body)
		}
		if chatHits.Load() != 1 {
			t.Fatalf("fallback chat hits %d, want 1", chatHits.Load())
		}
	})
}

// Gateway and provider secrets both resolve from env: at startup.
func TestEnvSecretsEndToEnd(t *testing.T) {
	repo := repoRoot(t)

	bin := filepath.Join(t.TempDir(), "gw")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = repo
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}

	upAuth := make(chan string, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			upAuth <- r.Header.Get("Authorization")
			io.WriteString(w, `{"id":"chatcmpl-1","choices":[]}`)
			return
		}
		io.WriteString(w, `{"object":"list","data":[]}`)
	}))
	defer up.Close()

	port := freePort(t)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := fmt.Sprintf("port: %d\nproviders:\n  - slug: test\n    url: %s/v1\n    secret: env:E2E_PROVIDER_KEY\nsecrets:\n  - env:E2E_GATEWAY_KEY\n", port, up.URL)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("E2E_GATEWAY_KEY", "gw-secret")

	srv := exec.Command(bin, "start", "--config", cfgPath)
	srv.Env = append(os.Environ(), "E2E_PROVIDER_KEY=prov-secret")
	srv.Stderr = os.Stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srv.Process.Kill()
		_, _ = srv.Process.Wait()
	}()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitReady(t, base)

	if resp, body := getAuth(t, base+"/v1/models", "Bearer gw-secret"); resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/models with env-resolved gateway secret: got %d %q, want 200", resp.StatusCode, body)
	}
	if resp, body := getAuth(t, base+"/v1/models", "Bearer env:E2E_GATEWAY_KEY"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/v1/models with raw prefix: got %d %q, want 401", resp.StatusCode, body)
	}

	resp, body := postBodyAuth(t, base+"/v1/chat/completions", "Bearer gw-secret",
		`{"model":"test/faker","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat: got %d %q, want 200", resp.StatusCode, body)
	}
	if auth := <-upAuth; auth != "Bearer prov-secret" {
		t.Fatalf("upstream auth %q, want \"Bearer prov-secret\"", auth)
	}

	t.Run("missing env var fails startup", func(t *testing.T) {
		bad := exec.Command(bin, "start", "--config", cfgPath)
		out, err := bad.CombinedOutput()
		if err == nil {
			t.Fatal("expected non-zero exit for unset env secret")
		}
		if !strings.Contains(string(out), "E2E_PROVIDER_KEY") {
			t.Fatalf("error output %q should name the missing var", out)
		}
	})
}

func waitReady(t *testing.T, base string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/ping")
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("server not ready at %s", base)
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func post(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	return postBody(t, url, `{}`)
}

func postBody(t *testing.T, url, body string) (*http.Response, string) {
	t.Helper()
	return postBodyAuth(t, url, "", body)
}

func postBodyAuth(t *testing.T, url, auth, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, string(out)
}

func getAuth(t *testing.T, url, auth string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller info")
	}
	return filepath.Dir(filepath.Dir(file)) // test/ -> repo root
}
