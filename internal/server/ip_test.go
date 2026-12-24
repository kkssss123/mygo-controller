package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		xRealIP    string
		want       string
	}{
		{
			name:       "loopback proxy uses rightmost X-Forwarded-For",
			remoteAddr: "127.0.0.1:54321",
			xff:        "1.1.1.1, 203.0.113.5",
			want:       "203.0.113.5",
		},
		{
			name:       "IPv6 loopback proxy uses X-Forwarded-For and normalizes /64",
			remoteAddr: "[::1]:54321",
			xff:        "2001:db8:abcd:0012::1",
			want:       "2001:db8:abcd:12::/64",
		},
		{
			name:       "IPv4-mapped loopback proxy is trusted",
			remoteAddr: "[::ffff:127.0.0.1]:54321",
			xff:        "203.0.113.9",
			want:       "203.0.113.9",
		},
		{
			name:       "loopback proxy falls back to X-Real-IP when XFF is empty",
			remoteAddr: "127.0.0.1:54321",
			xRealIP:    "198.51.100.7",
			want:       "198.51.100.7",
		},
		{
			name:       "loopback proxy falls back to X-Real-IP when XFF is invalid",
			remoteAddr: "127.0.0.1:54321",
			xff:        "not-an-ip",
			xRealIP:    "198.51.100.7",
			want:       "198.51.100.7",
		},
		{
			name:       "loopback proxy falls back to remote addr when headers are missing",
			remoteAddr: "127.0.0.1:54321",
			want:       "127.0.0.1",
		},
		{
			name:       "non-loopback remote ignores X-Forwarded-For and X-Real-IP",
			remoteAddr: "198.51.100.10:43210",
			xff:        "1.1.1.1",
			xRealIP:    "2.2.2.2",
			want:       "198.51.100.10",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}
			if tt.xRealIP != "" {
				r.Header.Set("X-Real-IP", tt.xRealIP)
			}

			if got := clientIP(r); got != tt.want {
				t.Errorf("clientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNormalizeIP(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"1.2.3.4", "1.2.3.4"},
		{"1.2.3.4:12345", "1.2.3.4"},
		{"  1.2.3.4  ", "1.2.3.4"},
		{"[::ffff:1.2.3.4]:8080", "1.2.3.4"},
		{"2001:db8:abcd:0012::1", "2001:db8:abcd:12::/64"},
		{"[2001:db8:abcd:0012:ffff:ffff:ffff:ffff]:443", "2001:db8:abcd:12::/64"},
		{"", ""},
		{"1.2.3.4, 5.6.7.8", ""},
		{"fe80::1%eth0", ""},
		{"not-an-ip", ""},
	}

	for _, tt := range tests {
		if got := normalizeIP(tt.input); got != tt.want {
			t.Errorf("normalizeIP(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
