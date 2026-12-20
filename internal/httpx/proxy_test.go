package httpx

import (
	"net/http/httptest"
	"testing"
)

func TestProxyPublicOrigin(t *testing.T) {
	s, _ := newTestServer(t)
	s.cfg.BaseURL = "https://files.example.com:8443/"
	h := s.Handler()
	for origin, want := range map[string]int{
		"https://files.example.com:8443":      200,
		"http://files.example.com:8443":       403,
		"https://files.example.com":           403,
		"https://other.example.com:8443":      403,
		"https://files.example.com:8443/path": 403,
		"null":                                403,
	} {
		req := httptest.NewRequest("GET", "http://transfer:18080/api/healthz", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Forwarded-Host", "other.example.com:8443")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("origin %q: got %d, want %d without CORS", origin, w.Code, want)
		}
	}
}
