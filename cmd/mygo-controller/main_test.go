package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/kkssss123/mygo-controller/internal/config"
)

func TestRun_InvalidConfig(t *testing.T) {
	t.Setenv("ENTRY_PATH", "")
	t.Setenv("HMAC_KEY", "")

	if err := run(context.Background(), nil, nil, "127.0.0.1:0"); err == nil {
		t.Fatal("expected error for missing required config in prod, got nil")
	}
}

func TestServeAndWait(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	srv := &http.Server{
		Handler:           http.NewServeMux(),
		ReadTimeout:       5 * time.Second,
		ReadHeaderTimeout: 2 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       10 * time.Second,
	}

	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	done := make(chan error, 1)
	go func() {
		done <- serveAndWait(ctx, stop, config.Config{
			EntryPath:       "/demo",
			MaxEnvironments: config.DefaultMaxEnvironments,
		}, srv, ln)
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET / status = %d, want %d", resp.StatusCode, http.StatusNotFound)
	}

	stop()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveAndWait returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}
