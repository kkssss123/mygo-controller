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
)

const DefaultAddr = ":8080"

func main() {
	if err := run(os.Args[1:], DefaultAddr); err != nil {
		log.Fatalf("server exited with error: %v", err)
	}
}

func run(args []string, addr string) error {
	dev := len(args) > 0 && args[0] == "dev"
	cfg, err := config.Load(dev)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	mux := http.NewServeMux()

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}

	lc := net.ListenConfig{
		KeepAlive: 30 * time.Second,
	}
	rawLn, err := lc.Listen(context.Background(), "tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", srv.Addr, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return serveAndWait(ctx, stop, cfg, srv, rawLn)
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

func serveAndWait(ctx context.Context, stop context.CancelFunc, cfg config.Config, srv *http.Server, rawLn net.Listener) error {
	_ = cfg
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
