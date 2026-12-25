package server

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kkssss123/mygo-controller/internal/config"
	"github.com/kkssss123/mygo-controller/internal/env"
)

const envLifetime = 3 * 24 * time.Hour

//go:embed static
var assets embed.FS

type envService interface {
	EnsureRunning(ctx context.Context, envID string) (string, error)
	FindByCookieHash(cookieHash string) (env.Environment, error)
	Create(ctx context.Context, env env.Environment) error
}

type Server struct {
	cfg      config.Config
	mgr      envService
	staticFS fs.FS
	limiter  *createLimiter

	creatingMu sync.Mutex               // guards creating
	creating   map[string]chan struct{} // in-flight create per cookie hash
}

func New(addr string, cfg config.Config, mgr *env.Manager) *http.Server {
	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}

	limiter := newCreateLimiter(cfg.PerIPLimit, cfg.PerIPWindow, cfg.GlobalLimit, cfg.GlobalWindow)
	s := &Server{
		cfg:      cfg,
		mgr:      mgr,
		staticFS: staticFS,
		limiter:  limiter,
		creating: make(map[string]chan struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET "+cfg.EntryPath, s.handleEntry)
	mux.Handle("GET /assets/", newAssetsHandler(staticFS))
	mux.HandleFunc("POST "+cfg.EntryPath, s.handleCreate)

	hr := newHostRouter(cfg.BaseDomain, mux, s.handleProxy)

	return &http.Server{
		Addr:              addr,
		Handler:           hr,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}
}

func newAssetsHandler(staticFS fs.FS) http.Handler {
	assetsFS, err := fs.Sub(staticFS, "assets")
	if err != nil {
		panic(err)
	}
	fsrv := http.StripPrefix("/assets/", http.FileServerFS(assetsFS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		fsrv.ServeHTTP(w, r)
	})
}

func isSecure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *Server) redirectToExistingEnv(w http.ResponseWriter, r *http.Request, secure bool, cookieHash string, status int) bool {
	e, err := s.mgr.FindByCookieHash(cookieHash)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		_, err = s.mgr.EnsureRunning(ctx, e.ID)
		cancel()
		if err == nil {
			http.Redirect(w, r, envURL(secure, e.ID, s.cfg.BaseDomain), status)
			return true
		}
	}
	if !errors.Is(err, env.ErrNotFound) {
		log.Printf("resolve environment: %v", err)
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return true
	}
	return false
}

func envURL(secure bool, envID, baseDomain string) string {
	scheme := "http"
	if secure {
		scheme = "https"
	}
	return scheme + "://" + envID + "." + baseDomain + "/"
}

func (s *Server) handleEntry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	secure := isSecure(r)

	if token, ok := readVisitorToken(r); ok {
		if s.redirectToExistingEnv(w, r, secure, hashToken(token, s.cfg.HMACKey), http.StatusFound) {
			return
		}
	}

	token, err := newVisitorToken()
	if err != nil {
		log.Printf("entry: new visitor token: %v", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	setVisitorToken(w, token, secure)
	http.ServeFileFS(w, r, s.staticFS, "index.html")
}

func (s *Server) lock(ctx context.Context, cookieHash string) (func(), error) {
	for {
		s.creatingMu.Lock()
		if ch, ok := s.creating[cookieHash]; ok {
			s.creatingMu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		ch := make(chan struct{})
		s.creating[cookieHash] = ch
		s.creatingMu.Unlock()

		return func() {
			s.creatingMu.Lock()
			delete(s.creating, cookieHash)
			close(ch)
			s.creatingMu.Unlock()
		}, nil
	}
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	if !isSameOrigin(r) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	secure := isSecure(r)

	token, ok := readVisitorToken(r)
	if !ok {
		var err error
		if token, err = newVisitorToken(); err != nil {
			log.Printf("create: new visitor token: %v", err)
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}
		setVisitorToken(w, token, secure)
	}

	cookieHash := hashToken(token, s.cfg.HMACKey)
	unlock, err := s.lock(r.Context(), cookieHash)
	if err != nil {
		return
	}
	defer unlock()
	if ok && s.redirectToExistingEnv(w, r, secure, cookieHash, http.StatusSeeOther) {
		return
	}

	ipHash := hashToken(clientIP(r), s.cfg.HMACKey)
	if wait, allowed := s.limiter.take(ipHash); !allowed {
		secs := max(1, int(math.Ceil(wait.Seconds())))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
		return
	}

	now := time.Now()
	ne := env.Environment{
		ID:         newEnvID(),
		CreatedAt:  now,
		ExpiresAt:  now.Add(envLifetime),
		CookieHash: cookieHash,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	err = s.mgr.Create(ctx, ne)
	cancel()
	if err != nil {
		if errors.Is(err, env.ErrCapacityExceeded) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
		log.Printf("create: environment %s: %v", ne.ID, err)
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, envURL(secure, ne.ID, s.cfg.BaseDomain), http.StatusSeeOther)
}

func isSameOrigin(r *http.Request) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" {
		return sfs == "same-origin"
	}

	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func newEnvID() string {
	return strings.ToLower(rand.Text())
}

func (s *Server) handleProxy(w http.ResponseWriter, r *http.Request, envID string) {
	handleProxy(w, r, s.mgr, envID)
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
