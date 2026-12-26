package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/kkssss123/mygo-controller/internal/env"
)

type envRunner interface {
	EnsureRunning(ctx context.Context, envID string) (string, error)
}

func handleProxy(w http.ResponseWriter, r *http.Request, mgr envRunner, envID string) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	addr, err := mgr.EnsureRunning(ctx, envID)
	if err != nil {
		if errors.Is(err, env.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		log.Printf("proxy ensure running (%s): %v", envID, err)
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	}

	target := &url.URL{
		Scheme: "http",
		Host:   addr,
	}
	ip := clientIP(r)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del("X-Real-IP")
			if ip != "" {
				pr.Out.Header.Set("X-Forwarded-For", ip)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("proxy error (%s -> %s): %v", envID, addr, err)
			http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}
