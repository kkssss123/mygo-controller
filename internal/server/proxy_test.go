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

	t.Run("strips loopback and forwards only client IP", func(t *testing.T) {
		var gotXFF, gotXRI string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotXFF = r.Header.Get("X-Forwarded-For")
			gotXRI = r.Header.Get("X-Real-IP")
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		addr := strings.TrimPrefix(upstream.URL, "http://")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("X-Forwarded-For", "203.0.113.10")
		req.Header.Set("X-Real-IP", "1.2.3.4")
		rec := httptest.NewRecorder()

		handleProxy(rec, req, stubEnvRunner{addr: addr}, "abc123")

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if gotXFF != "203.0.113.10" {
			t.Fatalf("X-Forwarded-For = %q, want %q", gotXFF, "203.0.113.10")
		}
		if gotXRI != "" {
			t.Fatalf("X-Real-IP = %q, want empty", gotXRI)
		}
	})

	t.Run("removes X-Real-IP when client IP is empty", func(t *testing.T) {
		var gotXFF, gotXRI string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotXFF = r.Header.Get("X-Forwarded-For")
			gotXRI = r.Header.Get("X-Real-IP")
			w.WriteHeader(http.StatusOK)
		}))
		defer upstream.Close()

		addr := strings.TrimPrefix(upstream.URL, "http://")
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "invalid-addr"
		req.Header.Set("X-Real-IP", "1.2.3.4")
		rec := httptest.NewRecorder()

		handleProxy(rec, req, stubEnvRunner{addr: addr}, "abc123")

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if gotXFF != "" {
			t.Fatalf("X-Forwarded-For = %q, want empty", gotXFF)
		}
		if gotXRI != "" {
			t.Fatalf("X-Real-IP = %q, want empty", gotXRI)
		}
	})
}
