package server

import (
	"embed"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/kkssss123/mygo-controller/internal/config"
	"github.com/kkssss123/mygo-controller/internal/env"
)

//go:embed static
var assets embed.FS

func New(addr string, cfg config.Config, mgr *env.Manager) *http.Server {
	mux := http.NewServeMux()

	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	assetsFS, err := fs.Sub(staticFS, "assets")
	if err != nil {
		panic(err)
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET "+cfg.EntryPath, func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, staticFS, "index.html")
	})
	fs := http.StripPrefix("/assets/", http.FileServerFS(assetsFS))
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		fs.ServeHTTP(w, r)
	})

	hr := newHostRouter(cfg.BaseDomain, mux, func(w http.ResponseWriter, r *http.Request, envID string) {
		handleProxy(w, r, mgr, envID)
	})

	return &http.Server{
		Addr:              addr,
		Handler:           hr,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}
}

func newHostRouter(baseDomain string, apex http.Handler, proxy func(http.ResponseWriter, *http.Request, string)) http.Handler {
	suffix := "." + baseDomain
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(r.Host)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if envID, ok := strings.CutSuffix(host, suffix); ok && envID != "" && !strings.Contains(envID, ".") {
			proxy(w, r, envID)
			return
		}
		apex.ServeHTTP(w, r)
	})
}
