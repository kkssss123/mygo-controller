package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewVisitorToken(t *testing.T) {
	t1, err := newVisitorToken()
	if err != nil {
		t.Fatalf("newVisitorToken() error = %v", err)
	}
	t2, err := newVisitorToken()
	if err != nil {
		t.Fatalf("newVisitorToken() error = %v", err)
	}
	if t1 == "" || t2 == "" {
		t.Fatal("expected non-empty tokens")
	}
	if t1 == t2 {
		t.Fatalf("expected unique tokens, both = %q", t1)
	}
}

func TestHashToken(t *testing.T) {
	h1 := hashToken("tok-a", "key-1")
	h2 := hashToken("tok-a", "key-1")
	if h1 == "" {
		t.Fatal("expected non-empty hash")
	}
	if h1 != h2 {
		t.Fatalf("hashToken is not deterministic: %q != %q", h1, h2)
	}
	if h1 == hashToken("tok-b", "key-1") {
		t.Fatal("expected different hash for different token")
	}
	if h1 == hashToken("tok-a", "key-2") {
		t.Fatal("expected different hash for different key")
	}
}

func TestVisitorTokenRoundTripAndAttributes(t *testing.T) {
	for _, secure := range []bool{false, true} {
		name := "insecure"
		if secure {
			name = "secure"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			setVisitorToken(rec, "sample-token", secure)

			cookies := rec.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("got %d cookies, want 1", len(cookies))
			}
			c := cookies[0]
			if c.Name != visitorTokenName || c.Value != "sample-token" {
				t.Fatalf("cookie = %s=%s, want %s=sample-token", c.Name, c.Value, visitorTokenName)
			}
			if c.Path != "/" || !c.HttpOnly || c.Secure != secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge != maxAge {
				t.Fatalf("unexpected cookie attributes: %+v", c)
			}
			if c.Domain != "" {
				t.Fatalf("expected host-only cookie (empty Domain), got %q", c.Domain)
			}

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(c)
			got, ok := readVisitorToken(req)
			if !ok || got != "sample-token" {
				t.Fatalf("readVisitorToken() = (%q, %v), want (%q, true)", got, ok, "sample-token")
			}
		})
	}
}

func TestReadVisitorTokenMissingOrEmpty(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if tok, ok := readVisitorToken(req); ok || tok != "" {
			t.Fatalf("got (%q, %v), want (\"\", false)", tok, ok)
		}
	})

	t.Run("empty value", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: visitorTokenName, Value: ""})
		if tok, ok := readVisitorToken(req); ok || tok != "" {
			t.Fatalf("got (%q, %v), want (\"\", false)", tok, ok)
		}
	})
}
