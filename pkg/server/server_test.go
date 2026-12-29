package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Meduzz/PocketGW/pkg/config"
	"github.com/Meduzz/PocketGW/pkg/models"
)

func call(t *testing.T, cfg *config.Config, modelz []*models.Model, method, path string) (int, string, string) {
	t.Helper()
	return callBody(t, cfg, modelz, method, path, `{}`)
}

func callBody(t *testing.T, cfg *config.Config, modelz []*models.Model, method, path, body string) (int, string, string) {
	t.Helper()
	return callBodyAuth(t, cfg, modelz, method, path, body, "Bearer s")
}

func callBodyAuth(t *testing.T, cfg *config.Config, modelz []*models.Model, method, path, body, auth string) (int, string, string) {
	t.Helper()
	srv := httptest.NewServer(Routes(cfg, modelz))
	defer srv.Close()

	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	respBody, _ := io.ReadAll(res.Body)
	return res.StatusCode, strings.TrimSpace(string(respBody)), res.Header.Get("Content-Type")
}

func defaultCfg() *config.Config {
	return &config.Config{
		Chat:    config.Chat{MaxBodyMB: config.DefaultChatMaxBodyMB},
		Secrets: []string{"s"},
	}
}

func TestRoutes(t *testing.T) {
	empty := defaultCfg()

	t.Run("GET /ping -> pong", func(t *testing.T) {
		code, body, ct := call(t, empty, nil, http.MethodGet, "/ping")
		if code != 200 || body != "pong" {
			t.Fatalf("got %d %q, want 200 \"pong\"", code, body)
		}
		if !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("content-type %q, want text/plain", ct)
		}
	})

	t.Run("POST /v1/chat/completions without model -> 400 json", func(t *testing.T) {
		code, _, ct := call(t, empty, nil, http.MethodPost, "/v1/chat/completions")
		if code != 400 {
			t.Fatalf("got %d, want 400", code)
		}
		if !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("content-type %q, want application/json", ct)
		}
	})

	t.Run("wrong method -> 405", func(t *testing.T) {
		if code, _, _ := call(t, empty, nil, http.MethodPost, "/ping"); code != 405 {
			t.Fatalf("POST /ping: got %d, want 405", code)
		}
	})
}

func TestRequestLog(t *testing.T) {
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil))) })

	cfg := defaultCfg()
	call(t, cfg, nil, http.MethodGet, "/ping")
	callBodyAuth(t, cfg, nil, http.MethodGet, "/v1/models", "", "Bearer nope")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d log lines, want 2:\n%s", len(lines), buf.String())
	}

	for _, tc := range []struct {
		line, wantLevel, wantPath string
		wantStatus                float64
	}{
		{lines[0], "INFO", "/ping", 200},
		{lines[1], "WARN", "/v1/models", 401},
	} {
		var rec map[string]any
		if err := json.Unmarshal([]byte(tc.line), &rec); err != nil {
			t.Fatal(err)
		}
		if rec["level"] != tc.wantLevel || rec["path"] != tc.wantPath || rec["status"] != tc.wantStatus {
			t.Fatalf("got %q, want level %s path %s status %v", tc.line, tc.wantLevel, tc.wantPath, tc.wantStatus)
		}
		if rec["remote"] == "" || rec["method"] != http.MethodGet || rec["dur"] == nil {
			t.Fatalf("missing fields in %q", tc.line)
		}
	}
}

func TestModelsEmpty(t *testing.T) {
	code, body, ct := call(t, defaultCfg(), nil, http.MethodGet, "/v1/models")
	if code != 200 || body != `{"object":"list","data":[]}` {
		t.Fatalf("got %d %q, want 200 list with empty data", code, body)
	}
	if !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type %q, want application/json", ct)
	}
}

func TestModelsList(t *testing.T) {
	modelz := []*models.Model{
		{Provider: "local", Name: "llama3", Created: 1700000000},
		{Provider: "studio", Name: "qwen"},
	}

	code, body, _ := call(t, defaultCfg(), modelz, http.MethodGet, "/v1/models")
	want := `{"object":"list","data":[` +
		`{"id":"local/llama3","object":"model","created":1700000000,"owned_by":"local"},` +
		`{"id":"studio/qwen","object":"model","created":0,"owned_by":"studio"}]}`
	if code != 200 || body != want {
		t.Fatalf("got %d %q, want 200 %q", code, body, want)
	}
}

func TestAuth(t *testing.T) {
	cfg := defaultCfg()
	cfg.Secrets = []string{"s", "s2"}

	t.Run("/ping stays open", func(t *testing.T) {
		if code, _, _ := callBodyAuth(t, cfg, nil, http.MethodGet, "/ping", "", ""); code != 200 {
			t.Fatalf("got %d, want 200", code)
		}
	})

	for _, tc := range []struct{ name, auth string }{
		{"no header", ""},
		{"wrong token", "Bearer nope"},
		{"wrong scheme", "Basic s"},
		{"empty bearer", "Bearer "},
	} {
		t.Run(tc.name+" -> 401", func(t *testing.T) {
			code, body, ct := callBodyAuth(t, cfg, nil, http.MethodGet, "/v1/models", "", tc.auth)
			if code != http.StatusUnauthorized {
				t.Fatalf("got %d %q, want 401", code, body)
			}
			if !strings.HasPrefix(ct, "application/json") || !strings.Contains(body, `"error"`) {
				t.Fatalf("content-type %q body %q, want json error", ct, body)
			}
		})
	}

	t.Run("second secret accepted -> 200", func(t *testing.T) {
		if code, _, _ := callBodyAuth(t, cfg, nil, http.MethodGet, "/v1/models", "", "Bearer s2"); code != 200 {
			t.Fatalf("got %d, want 200", code)
		}
	})

	t.Run("no secrets configured -> 401 (fail closed)", func(t *testing.T) {
		open := defaultCfg()
		open.Secrets = nil
		if code, _, _ := callBodyAuth(t, open, nil, http.MethodGet, "/v1/models", "", "Bearer s"); code != http.StatusUnauthorized {
			t.Fatalf("got %d, want 401", code)
		}
	})

	t.Run("chat requires auth -> 401", func(t *testing.T) {
		if code, _, _ := callBodyAuth(t, cfg, nil, http.MethodPost, "/v1/chat/completions", `{"model":"x/y"}`, ""); code != http.StatusUnauthorized {
			t.Fatalf("got %d, want 401", code)
		}
	})
}

func TestChatCompletionsForward(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chatcmpl-1","choices":[]}`)
	}))
	defer up.Close()

	cfg := defaultCfg()
	cfg.Providers = []*config.Provider{{Slug: "local", URL: up.URL + "/v1", Secret: "tok"}}

	code, body, ct := callBody(t, cfg, nil, http.MethodPost, "/v1/chat/completions",
		`{"model":"local/llama3","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	if code != 200 || body != `{"id":"chatcmpl-1","choices":[]}` {
		t.Fatalf("got %d %q", code, body)
	}
	if !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type %q", ct)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer tok" {
		t.Fatalf("upstream saw %q %q", gotPath, gotAuth)
	}

	var fwd map[string]json.RawMessage
	if err := json.Unmarshal([]byte(gotBody), &fwd); err != nil {
		t.Fatalf("upstream body %q: %v", gotBody, err)
	}
	if string(fwd["model"]) != `"llama3"` {
		t.Fatalf("upstream model %s, want \"llama3\"", fwd["model"])
	}
	if string(fwd["stream"]) != "true" || !bytes.Contains(fwd["messages"], []byte(`"hi"`)) {
		t.Fatalf("upstream payload altered: %s", gotBody)
	}
}

func TestChatCompletionsSSE(t *testing.T) {
	const events = "data: a\n\ndata: [DONE]\n\n"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: a\n\n")
		w.(http.Flusher).Flush()
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer up.Close()

	cfg := defaultCfg()
	cfg.Providers = []*config.Provider{{Slug: "local", URL: up.URL}}

	code, body, ct := callBody(t, cfg, nil, http.MethodPost, "/v1/chat/completions", `{"model":"local/x","stream":true}`)
	if code != 200 || body != strings.TrimSpace(events) {
		t.Fatalf("got %d %q, want 200 %q", code, body, events)
	}
	if !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type %q, want text/event-stream", ct)
	}
}

func TestChatCompletionsErrors(t *testing.T) {
	cfg := defaultCfg()
	cfg.Providers = []*config.Provider{{Slug: "local", URL: "http://127.0.0.1:1/v1"}}

	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"bad json", `nope`, 400},
		{"truncated json with model", `{"model":"local/x"`, 400},
		{"model without slash", `{"model":"llama3"}`, 400},
		{"empty model", `{"model":""}`, 400},
		{"non-string model", `{"model":123}`, 400},
		{"unknown provider", `{"model":"other/x"}`, 404},
	} {
		t.Run(fmt.Sprintf("%s -> %d", tc.name, tc.code), func(t *testing.T) {
			code, body, ct := callBody(t, cfg, nil, http.MethodPost, "/v1/chat/completions", tc.body)
			if code != tc.code {
				t.Fatalf("got %d %q, want %d", code, body, tc.code)
			}
			if !strings.HasPrefix(ct, "application/json") || !strings.Contains(body, `"error"`) {
				t.Fatalf("content-type %q body %q, want json error", ct, body)
			}
		})
	}
}

func TestChatCompletionsFallback(t *testing.T) {
	var gotAuth, gotBody string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		io.WriteString(w, `{"id":"from-fallback"}`)
	}))
	defer up.Close()

	cfg := defaultCfg()
	cfg.Providers = []*config.Provider{{
		Slug:     "outsidevpn",
		URL:      "http://127.0.0.1:1/v1", // unreachable, as when the tunnel is down
		Secret:   "tok",
		Fallback: up.URL + "/v1",
	}}

	code, body, _ := callBody(t, cfg, nil, http.MethodPost, "/v1/chat/completions",
		`{"model":"outsidevpn/llama3","messages":[]}`)
	if code != 200 || body != `{"id":"from-fallback"}` {
		t.Fatalf("got %d %q", code, body)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("fallback auth %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"model":"llama3"`) {
		t.Fatalf("fallback body %q, want model rewritten", gotBody)
	}
}

func TestChatNoFallbackOnUpstreamStatus(t *testing.T) {
	var fbHits atomic.Int64
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fbHits.Add(1) }))
	defer fb.Close()
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer primary.Close()

	cfg := defaultCfg()
	cfg.Providers = []*config.Provider{{Slug: "reachable", URL: primary.URL, Fallback: fb.URL}}

	code, _, _ := callBody(t, cfg, nil, http.MethodPost, "/v1/chat/completions", `{"model":"reachable/x"}`)
	if code != http.StatusTooManyRequests || fbHits.Load() != 0 {
		t.Fatalf("got %d, fbHits %d; want 429 passthrough, no fallback", code, fbHits.Load())
	}
}

func TestChatCompletionsTooLarge(t *testing.T) {
	cfg := defaultCfg()
	cfg.Chat.MaxBodyMB = 1

	body := `{"model":"local/x","messages":[{"role":"user","content":"` +
		strings.Repeat("a", 1<<20) + `"}]}`
	code, respBody, ct := callBody(t, cfg, nil, http.MethodPost, "/v1/chat/completions", body)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d %q, want 413", code, respBody)
	}
	if !strings.HasPrefix(ct, "application/json") || !strings.Contains(respBody, `"error"`) {
		t.Fatalf("content-type %q body %q, want json error", ct, respBody)
	}
}
