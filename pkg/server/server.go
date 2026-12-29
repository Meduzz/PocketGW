package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/Meduzz/PocketGW/pkg/config"
	"github.com/Meduzz/PocketGW/pkg/models"
	"github.com/Meduzz/PocketGW/pkg/openai"
	"github.com/Meduzz/PocketGW/pkg/upstream"
)

func New(cfg *config.Config, modelz []*models.Model) *http.Server {
	return &http.Server{
		Addr:              fmt.Sprintf("0.0.0.0:%d", cfg.Port),
		Handler:           Routes(cfg, modelz),
		ReadHeaderTimeout: 10 * time.Second,
	}
}

func Routes(cfg *config.Config, modelz []*models.Model) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /ping", pong)

	v1 := http.NewServeMux()
	v1.HandleFunc("GET /v1/models", listModels(modelz))
	v1.HandleFunc("POST /v1/chat/completions", chatCompletions(cfg))
	mux.Handle("/v1/", requireAuth(cfg.Secrets, v1))

	return logRequests(mux)
}

// logRequests logs one line per request, warn-level when it failed.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := statusRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(&rec, r)
		log := slog.Info
		if rec.status >= 400 {
			log = slog.Warn
		}
		log("request", "remote", r.RemoteAddr, "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "dur", time.Since(start).Round(time.Microsecond))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Flush() { s.ResponseWriter.(http.Flusher).Flush() }

// requireAuth guards the API surface; fail-closed when no secret matches.
func requireAuth(secrets []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !secretMatches(secrets, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
			errorJSON(w, http.StatusUnauthorized, "missing or invalid credentials")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func secretMatches(secrets []string, got string) bool {
	if got == "" {
		return false
	}
	match := false
	for _, s := range secrets {
		if subtle.ConstantTimeCompare([]byte(s), []byte(got)) == 1 {
			match = true // keep looping so position in the list leaks no timing signal
		}
	}
	return match
}

func pong(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, "pong")
}

func listModels(modelz []*models.Model) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		resp := openai.ModelsResponse{Object: "list", Data: make([]openai.ModelObject, 0, len(modelz))}
		for _, m := range modelz {
			resp.Data = append(resp.Data, openai.ModelObject{
				ID:      m.Out(),
				Object:  "model",
				Created: m.Created,
				OwnedBy: m.Provider,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

// Chat streams can run for minutes; the router bounds connects only.
var chatRouter = upstream.New()

func chatCompletions(cfg *config.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := int64(cfg.Chat.MaxBodyMB) << 20
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			errorJSON(w, http.StatusBadRequest, "reading request body: "+err.Error())
			return
		}
		if int64(len(body)) > limit {
			errorJSON(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request body exceeds %d MB", cfg.Chat.MaxBodyMB))
			return
		}

		// gjson and sjson are both lenient; validate once so garbage never reaches upstream.
		if !json.Valid(body) {
			errorJSON(w, http.StatusBadRequest, "invalid request body")
			return
		}

		provider, name, ok := models.Split(gjson.GetBytes(body, "model").Str)
		if !ok {
			errorJSON(w, http.StatusBadRequest, `model must be "provider/name"`)
			return
		}

		p := findProvider(cfg, provider)
		if p == nil {
			errorJSON(w, http.StatusNotFound, "unknown provider "+provider)
			return
		}

		// sjson rewrites only "model"; the rest of the body is forwarded verbatim.
		if body, err = sjson.SetBytes(body, "model", name); err != nil {
			errorJSON(w, http.StatusInternalServerError, err.Error())
			return
		}

		up, err := chatRouter.Do(r.Context(), p, http.MethodPost, "/chat/completions", bytes.NewReader(body))
		if err != nil {
			if errors.Is(err, context.Canceled) { // client hung up before we got a response
				slog.Debug("chat aborted by client", "provider", provider)
				return
			}
			slog.Error("chat upstream", "provider", provider, "error", err)
			errorJSON(w, http.StatusBadGateway, "provider "+provider+" unreachable")
			return
		}
		defer up.Body.Close()

		if ct := up.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(up.StatusCode)
		stream(r.Context(), w, up.Body)
	}
}

func findProvider(cfg *config.Config, slug string) *config.Provider {
	for _, p := range cfg.Providers {
		if p.Slug == slug {
			return p
		}
	}
	return nil
}

// flushWriter flushes every write so SSE arrives live instead of
// sitting in the response buffer.
type flushWriter struct{ w http.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	f.w.(http.Flusher).Flush()
	return n, err
}

func stream(ctx context.Context, w http.ResponseWriter, body io.Reader) {
	if _, err := io.Copy(flushWriter{w}, body); err != nil { // io.Copy swallows io.EOF
		if ctx.Err() != nil { // client disconnected; not a server fault
			slog.Debug("stream aborted", "reason", ctx.Err())
			return
		}
		slog.Error("streaming upstream body", "error", err)
	}
}

func errorJSON(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"message": msg, "type": "invalid_request_error"},
	})
}
