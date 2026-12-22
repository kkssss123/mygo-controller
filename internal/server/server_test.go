package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kkssss123/mygo-controller/internal/config"
)

func TestHostRouter(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		wantProxy bool
		wantEnvID string
	}{
		{"valid subdomain", "abc123.mygo-demo.me", true, "abc123"},
		{"uppercase and port", "ABC123.MyGo-Demo.me:8080", true, "abc123"},
		{"apex domain", "mygo-demo.me", false, ""},
		{"localhost with port", "localhost:8080", false, ""},
		{"multi-level subdomain", "a.b.mygo-demo.me", false, ""},
		{"empty subdomain", ".mygo-demo.me", false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotProxy, gotApex bool
			var gotEnvID string

			apex := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotApex = true
			})
			proxy := func(w http.ResponseWriter, r *http.Request, envID string) {
				gotProxy = true
				gotEnvID = envID
			}

			handler := newHostRouter("mygo-demo.me", apex, proxy)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Host = tt.host
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if gotProxy != tt.wantProxy {
				t.Fatalf("gotProxy = %v, want %v", gotProxy, tt.wantProxy)
			}
			if gotApex == tt.wantProxy {
				t.Fatalf("gotApex = %v, want %v", gotApex, !tt.wantProxy)
			}
			if gotEnvID != tt.wantEnvID {
				t.Fatalf("gotEnvID = %q, want %q", gotEnvID, tt.wantEnvID)
			}
		})
	}
}

func TestServerRoutes(t *testing.T) {
	cfg := config.Config{
		BaseDomain: "mygo-demo.me",
		EntryPath:  "/test-path",
		HMACKey:    "test-key",
	}
	srv := New("127.0.0.1:8080", cfg, nil)

	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"healthz", http.MethodGet, "/healthz", http.StatusOK},
		{"entry path", http.MethodGet, "/test-path", http.StatusOK},
		{"root blocked", http.MethodGet, "/", http.StatusNotFound},
		{"assets dir blocked", http.MethodGet, "/assets/", http.StatusNotFound},
		{"wrong method on entry", http.MethodPost, "/test-path", http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Host = cfg.BaseDomain
			rec := httptest.NewRecorder()

			srv.Handler.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Fatalf("%s %s: status = %d, want %d", tt.method, tt.path, rec.Code, tt.want)
			}
		})
	}
}
