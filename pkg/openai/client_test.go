package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Meduzz/PocketGW/pkg/config"
	"github.com/Meduzz/PocketGW/pkg/models"
)

func TestListModels(t *testing.T) {
	var gotPath, gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		io.WriteString(w, `{"object":"list","data":[{"id":"llama3","created":1700000000},{"id":"qwq"}]}`)
	}))
	defer up.Close()

	c := New(nil)
	list, err := c.ListModels(context.Background(), &config.Provider{Slug: "local", URL: up.URL + "/v1", Secret: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/models" || gotAuth != "Bearer tok" {
		t.Fatalf("upstream saw %q %q", gotPath, gotAuth)
	}
	want := []*models.Model{{Provider: "local", Name: "llama3", Created: 1700000000}, {Provider: "local", Name: "qwq"}}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("got %+v, want %+v", list, want)
	}
}

func TestListModelsUpstreamError(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer up.Close()

	c := New(nil)
	_, err := c.ListModels(context.Background(), &config.Provider{Slug: "local", URL: up.URL})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("got %v, want error mentioning 401", err)
	}
}
