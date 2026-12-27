// Package lanhttps serves the optional, direct LAN origin in the Linux image.
package lanhttps

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"
)

// Parse accepts one canonical browser origin. The zero value disables TLS.
func Parse(raw string) (netip.AddrPort, error) {
	if raw == "" {
		return netip.AddrPort{}, nil
	}
	addr, err := netip.ParseAddrPort(strings.TrimPrefix(raw, "https://"))
	if err != nil || !addr.Addr().Is4() || !addr.Addr().IsPrivate() ||
		addr.Port() < 1024 || raw != "https://"+addr.String() {
		return netip.AddrPort{}, errors.New("LAN_HTTPS_URL requires https://<private IPv4>:<port 1024-65535> without a path")
	}
	return addr, nil
}

// Wrap runs before the shared handler, which may trust a tunnel on the HTTP port.
func Wrap(addr netip.AddrPort, next http.Handler) http.Handler {
	host := addr.String()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		ip := remote.Addr().Unmap()
		origins := r.Header.Values("Origin")
		if r.TLS == nil || err != nil || !ip.Is4() || !ip.IsPrivate() || r.Host != host ||
			len(origins) > 1 || (len(origins) == 1 && origins[0] != "https://"+host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("X-Real-IP")
		next.ServeHTTP(w, r)
	})
}
