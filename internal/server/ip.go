package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	if addr, err := netip.ParseAddr(host); err == nil && isTrustedProxy(addr) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := normalizeIP(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
		if ip := normalizeIP(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
	}
	return normalizeIP(host)
}

func isTrustedProxy(addr netip.Addr) bool {
	return addr.Unmap().IsLoopback()
}

func normalizeIP(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" || strings.Contains(remote, ",") {
		return ""
	}

	host := remote
	if h, p, err := net.SplitHostPort(remote); err == nil {
		if h == "" || p == "" {
			return ""
		}
		host = h
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}

	addr = addr.Unmap()
	if addr.Zone() != "" {
		return ""
	}
	if addr.Is6() {
		p, err := addr.Prefix(64)
		if err != nil {
			return ""
		}
		return p.Masked().String()
	}

	return addr.String()
}
