package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kkssss123/mygo-controller/internal/config"
	"github.com/kkssss123/mygo-controller/internal/env"
	"github.com/moby/moby/client"
)

const DefaultAddr = ":8080"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, stop, os.Args[1:], DefaultAddr); err != nil {
		log.Fatalf("server exited with error: %v", err)
	}
}

func run(ctx context.Context, stop context.CancelFunc, args []string, addr string) error {
	dev := len(args) > 0 && args[0] == "dev"
	cfg, err := config.Load(dev)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	mgr, err := buildManager(cfg)
	if err != nil {
		return fmt.Errorf("build manager: %w", err)
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = mgr.Recover(rctx)
	cancel()
	if err != nil {
		return fmt.Errorf("recover: %w", err)
	}

	srv := buildServer(addr, cfg, mgr)

	lc := net.ListenConfig{
		KeepAlive: 30 * time.Second,
	}
	rawLn, err := lc.Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", srv.Addr, err)
	}
	return serveAndWait(ctx, stop, mgr, srv, rawLn)
}

func buildManager(cfg config.Config) (*env.Manager, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("init docker client: %w", err)
	}
	d, err := env.NewDocker(cli, env.DockerConfig{
		Image:          cfg.Image,
		User:           cfg.User,
		DataDir:        cfg.DataDir,
		TenantsDir:     cfg.TenantsDir,
		TrustedProxies: cfg.TrustedProxies,
		// Temporary values; adjust depending on server workload.
		MemoryBytes: 128 << 20,
		NanoCPUs:    500_000_000,
		PidsLimit:   64,
	})
	if err != nil {
		return nil, fmt.Errorf("init docker adapter: %w", err)
	}
	return env.NewManager(d, waitReady(d)), nil
}

func waitReady(d *env.Docker) env.ReadinessFunc {
	httpClient := &http.Client{Timeout: 2 * time.Second}
	return func(ctx context.Context, target env.Environment) error {
		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()

		var lastErr error
		for {
			addr, err := d.ContainerAddr(ctx, target)
			if err == nil {
				err = checkHealth(ctx, httpClient, addr)
			}
			if err == nil {
				return nil
			}
			lastErr = err

			select {
			case <-ctx.Done():
				return fmt.Errorf("readiness timeout (%w): %v", ctx.Err(), lastErr)
			case <-ticker.C:
			}
		}
	}
}

func checkHealth(ctx context.Context, httpClient *http.Client, addr string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func buildServer(addr string, cfg config.Config, mgr *env.Manager) *http.Server {
	mux := http.NewServeMux()
	_, _ = cfg, mgr // TODO: implement API endpoints to control MyGo container lifecycle

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}
}

type deadlineListener struct {
	net.Listener
	writeTimeout time.Duration
}

func (l *deadlineListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &deadlineConn{
		Conn:         c,
		writeTimeout: l.writeTimeout,
	}, nil
}

type deadlineConn struct {
	net.Conn
	writeTimeout time.Duration
}

func (c *deadlineConn) Write(b []byte) (int, error) {
	if c.writeTimeout > 0 {
		_ = c.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	}
	return c.Conn.Write(b)
}

func serveAndWait(ctx context.Context, stop context.CancelFunc, mgr *env.Manager, srv *http.Server, rawLn net.Listener) error {
	ln := &deadlineListener{
		Listener:     rawLn,
		writeTimeout: 2 * time.Minute,
	}

	log.Printf("Server started")

	serverErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	reapDone := make(chan struct{})
	go func() {
		defer close(reapDone)
		runReaper(ctx, mgr, time.Minute)
	}()

	defer func() {
		stop()
		<-reapDone
	}()

	select {
	case err := <-serverErr:
		return fmt.Errorf("server error: %w", err)
	case <-ctx.Done():
		stop()
		log.Println("Shutting down... (press Ctrl+C again to force quit)")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("server shutdown: %w", err)
	}

	log.Println("Server stopped successfully")
	return nil
}

func runReaper(ctx context.Context, mgr *env.Manager, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := mgr.Reap(rctx)
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("reap error: %v", err)
			}
		}
	}
}
