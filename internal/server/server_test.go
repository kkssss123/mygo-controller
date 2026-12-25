package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/kkssss123/mygo-controller/internal/config"
	"github.com/kkssss123/mygo-controller/internal/env"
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
		{"wrong method on entry", http.MethodPut, "/test-path", http.StatusMethodNotAllowed},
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

type stubEnvService struct {
	envs map[string]env.Environment // by cookie hash

	findCalls, ensureCalls, createCalls int
	lastFindHash                        string
	created                             []env.Environment

	findErr, ensureErr, createErr error
}

func newStubEnvService() *stubEnvService {
	return &stubEnvService{envs: map[string]env.Environment{}}
}

func (s *stubEnvService) FindByCookieHash(cookieHash string) (env.Environment, error) {
	s.findCalls++
	s.lastFindHash = cookieHash
	if s.findErr != nil {
		return env.Environment{}, s.findErr
	}
	e, ok := s.envs[cookieHash]
	if !ok {
		return env.Environment{}, env.ErrNotFound
	}
	return e, nil
}

func (s *stubEnvService) EnsureRunning(context.Context, string) (string, error) {
	s.ensureCalls++
	return "127.0.0.1:0", s.ensureErr
}

func (s *stubEnvService) Create(_ context.Context, e env.Environment) error {
	s.createCalls++
	if s.createErr != nil {
		return s.createErr
	}
	s.envs[e.CookieHash] = e
	s.created = append(s.created, e)
	return nil
}

const (
	testDomain = "mygo-demo.me"
	testKey    = "test-key"
	testPath   = "/demo"
)

func newEntryHandlers(t *testing.T) (*Server, *stubEnvService) {
	t.Helper()
	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		t.Fatal(err)
	}
	stub := newStubEnvService()
	srv := &Server{
		cfg:      config.Config{BaseDomain: testDomain, EntryPath: testPath, HMACKey: testKey},
		mgr:      stub,
		staticFS: staticFS,
		limiter:  newCreateLimiter(0, 0, 0, 0),
		creating: make(map[string]chan struct{}),
	}
	return srv, stub
}

func entryRequest(method, cookie string, header http.Header) *http.Request {
	req := httptest.NewRequest(method, testPath, nil)
	req.Host = testDomain
	maps.Copy(req.Header, header)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: visitorTokenName, Value: cookie})
	}
	return req
}

var sameOrigin = http.Header{"Sec-Fetch-Site": {"same-origin"}}

func visitorCookieFrom(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == visitorTokenName {
			return c
		}
	}
	return nil
}

func indexHTML(t *testing.T) string {
	t.Helper()
	b, err := fs.ReadFile(assets, "static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertNewVisitorCookie(t *testing.T, rec *httptest.ResponseRecorder, oldValue string) {
	t.Helper()
	c := visitorCookieFrom(rec)
	if c == nil {
		t.Fatal("no mygo_visitor cookie issued")
	}
	if c.Value == "" || c.Value == oldValue {
		t.Errorf("cookie value = %q, want a fresh non-empty token", c.Value)
	}
	if !c.HttpOnly {
		t.Error("cookie is not HttpOnly")
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie SameSite = %v, want Lax", c.SameSite)
	}
	if c.Domain != "" {
		t.Errorf("cookie Domain = %q, want empty (host-only)", c.Domain)
	}
	if c.Path != "/" {
		t.Errorf("cookie Path = %q, want /", c.Path)
	}
}

func TestHandleEntryFirstVisit(t *testing.T) {
	s, stub := newEntryHandlers(t)
	rec := httptest.NewRecorder()

	s.handleEntry(rec, entryRequest(http.MethodGet, "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	assertNewVisitorCookie(t, rec, "")
	if rec.Body.String() != indexHTML(t) {
		t.Error("body is not index.html")
	}
	if stub.findCalls != 0 || stub.createCalls != 0 {
		t.Errorf("find = %d, create = %d, want no service calls", stub.findCalls, stub.createCalls)
	}
}

func TestHandleEntryReturningVisitorRedirects(t *testing.T) {
	const envID = "aa11bb22"
	tests := []struct {
		name   string
		header http.Header
		tls    bool
		want   string
	}{
		{"plain http", nil, false, "http://aa11bb22.mygo-demo.me/"},
		{"X-Forwarded-Proto https", http.Header{"X-Forwarded-Proto": {"https"}}, false, "https://aa11bb22.mygo-demo.me/"},
		{"TLS connection", nil, true, "https://aa11bb22.mygo-demo.me/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, stub := newEntryHandlers(t)
			stub.envs[hashToken("tok", testKey)] = env.Environment{ID: envID}
			req := entryRequest(http.MethodGet, "tok", tt.header)
			if tt.tls {
				req.TLS = &tls.ConnectionState{}
			}
			rec := httptest.NewRecorder()

			s.handleEntry(rec, req)

			if rec.Code != http.StatusFound {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusFound)
			}
			if got := rec.Header().Get("Location"); got != tt.want {
				t.Errorf("Location = %q, want %q", got, tt.want)
			}
			if c := visitorCookieFrom(rec); c != nil {
				t.Errorf("unexpected new cookie %+v", c)
			}
			if stub.lastFindHash != hashToken("tok", testKey) {
				t.Error("environment was not looked up by the HMAC of the cookie")
			}
			if stub.ensureCalls != 1 || stub.createCalls != 0 {
				t.Errorf("ensure = %d, create = %d, want 1 and 0", stub.ensureCalls, stub.createCalls)
			}
		})
	}
}

func TestHandleEntryCookieWithoutLiveEnvironment(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*stubEnvService)
	}{
		{"no environment for the cookie", func(*stubEnvService) {}},
		{"environment expired before it could start", func(s *stubEnvService) {
			s.envs[hashToken("old", testKey)] = env.Environment{ID: "aa11"}
			s.ensureErr = env.ErrNotFound
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, stub := newEntryHandlers(t)
			tt.setup(stub)
			rec := httptest.NewRecorder()

			s.handleEntry(rec, entryRequest(http.MethodGet, "old", nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			assertNewVisitorCookie(t, rec, "old")
			if rec.Body.String() != indexHTML(t) {
				t.Error("body is not index.html")
			}
			if stub.createCalls != 0 {
				t.Error("GET created an environment")
			}
		})
	}
}

func TestHandleCreateRejectsCrossOrigin(t *testing.T) {
	tests := []struct {
		name   string
		header http.Header
	}{
		{"Sec-Fetch-Site cross-site", http.Header{"Sec-Fetch-Site": {"cross-site"}}},
		{"Sec-Fetch-Site cross-site wins over matching Origin", http.Header{
			"Sec-Fetch-Site": {"cross-site"}, "Origin": {"http://" + testDomain}}},
		{"Origin differs from Host", http.Header{"Origin": {"http://evil.example"}}},
		{"Origin on another subdomain", http.Header{"Origin": {"http://x." + testDomain}}},
		{"unparsable Origin", http.Header{"Origin": {"://bad"}}},
		{"neither header", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, stub := newEntryHandlers(t)
			rec := httptest.NewRecorder()

			s.handleCreate(rec, entryRequest(http.MethodPost, "", tt.header))

			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
			}
			if stub.createCalls != 0 || stub.findCalls != 0 {
				t.Errorf("create = %d, find = %d, want no service calls", stub.createCalls, stub.findCalls)
			}
			if c := visitorCookieFrom(rec); c != nil {
				t.Errorf("unexpected cookie %+v on a rejected request", c)
			}
		})
	}
}

func TestHandleCreateFirstCreate(t *testing.T) {
	for name, header := range map[string]http.Header{
		"Sec-Fetch-Site same-origin": sameOrigin,
		"Origin matches Host":        {"Origin": {"http://" + testDomain}},
	} {
		t.Run(name, func(t *testing.T) {
			s, stub := newEntryHandlers(t)
			rec := httptest.NewRecorder()

			s.handleCreate(rec, entryRequest(http.MethodPost, "", header))

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			assertNewVisitorCookie(t, rec, "")
			if stub.createCalls != 1 {
				t.Fatalf("Create called %d times, want 1", stub.createCalls)
			}

			e := stub.created[0]
			if !regexp.MustCompile(`^[a-z0-9]+$`).MatchString(e.ID) {
				t.Errorf("environment ID = %q, want [a-z0-9]+", e.ID)
			}
			if want := hashToken(visitorCookieFrom(rec).Value, testKey); e.CookieHash != want {
				t.Errorf("CookieHash = %q, want the HMAC of the issued cookie", e.CookieHash)
			}
			if got := e.ExpiresAt.Sub(e.CreatedAt); got != envLifetime {
				t.Errorf("lifetime = %v, want %v", got, envLifetime)
			}
			if want := "http://" + e.ID + "." + testDomain + "/"; rec.Header().Get("Location") != want {
				t.Errorf("Location = %q, want %q", rec.Header().Get("Location"), want)
			}
		})
	}
}

func TestHandleCreateIsIdempotentPerCookie(t *testing.T) {
	s, stub := newEntryHandlers(t)

	first := httptest.NewRecorder()
	s.handleCreate(first, entryRequest(http.MethodPost, "", sameOrigin))
	token := visitorCookieFrom(first).Value

	second := httptest.NewRecorder()
	s.handleCreate(second, entryRequest(http.MethodPost, token, sameOrigin))

	if stub.createCalls != 1 {
		t.Fatalf("Create called %d times, want exactly 1", stub.createCalls)
	}
	if first.Code != http.StatusSeeOther || second.Code != http.StatusSeeOther {
		t.Fatalf("statuses = %d, %d, want %d for both", first.Code, second.Code, http.StatusSeeOther)
	}
	if a, b := first.Header().Get("Location"), second.Header().Get("Location"); a != b {
		t.Errorf("second Location = %q, want %q", b, a)
	}
	if want := "http://" + stub.created[0].ID + "." + testDomain + "/"; second.Header().Get("Location") != want {
		t.Errorf("Location = %q, want %q", second.Header().Get("Location"), want)
	}
	if c := visitorCookieFrom(second); c != nil {
		t.Errorf("unexpected new cookie %+v on repeat request", c)
	}
	if stub.ensureCalls != 1 {
		t.Errorf("EnsureRunning called %d times, want 1 (second request only)", stub.ensureCalls)
	}
}

func TestHandleCreateFailuresReturn503(t *testing.T) {
	tests := []struct {
		name        string
		cookie      string
		setup       func(*stubEnvService)
		wantCreates int
	}{
		{"Create fails", "", func(s *stubEnvService) { s.createErr = errors.New("docker unavailable") }, 1},
		{"EnsureRunning fails for the existing environment", "tok", func(s *stubEnvService) {
			s.envs[hashToken("tok", testKey)] = env.Environment{ID: "aa11"}
			s.ensureErr = errors.New("not ready")
		}, 0},
		{"lookup fails", "tok", func(s *stubEnvService) { s.findErr = errors.New("registry broken") }, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, stub := newEntryHandlers(t)
			tt.setup(stub)
			rec := httptest.NewRecorder()

			s.handleCreate(rec, entryRequest(http.MethodPost, tt.cookie, sameOrigin))

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
			}
			if stub.createCalls != tt.wantCreates {
				t.Errorf("Create called %d times, want %d", stub.createCalls, tt.wantCreates)
			}
		})
	}
}

func TestHandleCreateLimits(t *testing.T) {
	t.Run("rate limit returns 429 with Retry-After", func(t *testing.T) {
		srv, stub := newEntryHandlers(t)
		srv.limiter = newCreateLimiter(1, time.Hour, 10, time.Minute)

		w1 := httptest.NewRecorder()
		srv.handleCreate(w1, entryRequest(http.MethodPost, "", sameOrigin))

		w2 := httptest.NewRecorder()
		srv.handleCreate(w2, entryRequest(http.MethodPost, "", sameOrigin))

		if w2.Code != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want %d", w2.Code, http.StatusTooManyRequests)
		}
		if w2.Header().Get("Retry-After") == "" {
			t.Error("expected Retry-After header")
		}
		if stub.createCalls != 1 {
			t.Errorf("createCalls = %d, want 1", stub.createCalls)
		}
	})

	t.Run("capacity exceeded returns 503 with Retry-After", func(t *testing.T) {
		srv, stub := newEntryHandlers(t)
		stub.createErr = env.ErrCapacityExceeded

		w := httptest.NewRecorder()
		srv.handleCreate(w, entryRequest(http.MethodPost, "", sameOrigin))

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
		}
		if w.Header().Get("Retry-After") == "" {
			t.Error("expected Retry-After header")
		}
	})
}

func TestCookieLock(t *testing.T) {
	t.Run("same cookie waits and ctx cancellation aborts wait", func(t *testing.T) {
		srv, _ := newEntryHandlers(t)

		unlock, err := srv.lock(context.Background(), "hash-a")
		if err != nil {
			t.Fatalf("first lock failed: %v", err)
		}
		defer unlock()

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			u, err := srv.lock(ctx, "hash-a")
			if err == nil {
				u()
			}
			errCh <- err
		}()

		cancel()
		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		case <-time.After(time.Second):
			t.Fatal("lock did not abort on ctx cancellation")
		}
	})

	t.Run("different cookies do not block each other", func(t *testing.T) {
		srv, _ := newEntryHandlers(t)

		unlockA, err := srv.lock(context.Background(), "hash-a")
		if err != nil {
			t.Fatalf("lock A failed: %v", err)
		}
		defer unlockA()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()

		unlockB, err := srv.lock(ctx, "hash-b")
		if err != nil {
			t.Fatalf("lock B failed: %v", err)
		}
		unlockB()
	})

	t.Run("same cookie acquires lock after previous unlock", func(t *testing.T) {
		srv, _ := newEntryHandlers(t)

		unlock, err := srv.lock(context.Background(), "hash-a")
		if err != nil {
			t.Fatalf("first lock failed: %v", err)
		}

		done := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			u, err := srv.lock(ctx, "hash-a")
			if err == nil {
				u()
			}
			done <- err
		}()

		select {
		case err := <-done:
			t.Fatalf("second lock acquired before unlock (err=%v)", err)
		case <-time.After(20 * time.Millisecond):
		}
		unlock()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("second lock failed: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("second lock did not acquire after unlock")
		}
	})
}

func TestHandleCreateConcurrentSameCookie(t *testing.T) {
	srv, stub := newEntryHandlers(t)

	const cookie = "same-tok"
	recs := [2]*httptest.ResponseRecorder{httptest.NewRecorder(), httptest.NewRecorder()}

	var wg sync.WaitGroup
	for _, rec := range recs {
		wg.Go(func() {
			srv.handleCreate(rec, entryRequest(http.MethodPost, cookie, sameOrigin))			
		})
	}
	wg.Wait()

	if stub.createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1", stub.createCalls)
	}
	for i, rec := range recs {
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("req %d status = %d, want %d", i, rec.Code, http.StatusSeeOther)
		}
	}
	if a, b := recs[0].Header().Get("Location"), recs[1].Header().Get("Location"); a != b {
		t.Errorf("Location mismatch: %q != %q", a, b)
	}
}
