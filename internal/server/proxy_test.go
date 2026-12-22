package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kkssss123/mygo-controller/internal/env"
)

type stubEnvRunner struct {
	addr string
	err  error
}

func (s stubEnvRunner) EnsureRunning(ctx context.Context, envID string) (string, error) {
	return s.addr, s.err
}

func TestHandleProxy(t *testing.T) {
	t.Run("forwards request and query", func(t *testing.T) {
		var gotURI string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotURI = r.URL.RequestURI()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer upstream.Close()

		addr := strings.TrimPrefix(upstream.URL, "http://")
		req := httptest.NewRequest(http.MethodGet, "/api/entries?q=hi", nil)
		rec := httptest.NewRecorder()

		handleProxy(rec, req, stubEnvRunner{addr: addr}, "abc123")

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if gotURI != "/api/entries?q=hi" {
			t.Fatalf("upstream uri = %q, want %q", gotURI, "/api/entries?q=hi")
		}
		body, _ := io.ReadAll(rec.Body)
		if string(body) != "ok" {
			t.Fatalf("body = %q, want %q", string(body), "ok")
		}
	})

	t.Run("not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()

		handleProxy(rec, req, stubEnvRunner{err: env.ErrNotFound}, "missing")

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})

	t.Run("ensure running failure", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()

		handleProxy(rec, req, stubEnvRunner{err: errors.New("docker down")}, "abc123")

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
		}
	})

	t.Run("upstream unreachable", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		addr := strings.TrimPrefix(upstream.URL, "http://")
		upstream.Close()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()

		handleProxy(rec, req, stubEnvRunner{addr: addr}, "abc123")

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadGateway)
		}
	})
}