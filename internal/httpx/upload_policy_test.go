package httpx

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHourPolicy(t *testing.T) {
	s, _ := newTestServer(t)
	h := s.Handler()
	get := func() string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/policy", nil))
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := get(); got != `{"maxFileBytes":10737418240,"expiryDays":[1,3,7],"defaultExpiryDays":7}` {
		t.Fatal(got)
	}
	s.cfg.MaxFileBytes = 6442450944
	s.cfg.ExpiryHours = []int{1, 3, 5, 6, 9, 12, 24, 48}
	s.cfg.DefaultExpiryHours = 5
	if got := get(); got != `{"maxFileBytes":6442450944,"expiryHours":[1,3,5,6,9,12,24,48],"defaultExpiryHours":5}` {
		t.Fatal(got)
	}
	for i, tc := range []struct {
		n     int
		field string
		valid bool
	}{
		{1537, `"expiryHours":5`, false}, {1, `"expiryHours":2`, false},
		{1, `"expiryDays":1`, false}, {1, `"expiryDays":1,"expiryHours":5`, false},
		{1536, `"expiryHours":5`, true}, {1, `"expiryHours":1`, true},
		{1, `"expiryHours":3`, true}, {1, `"expiryHours":6`, true},
		{1, `"expiryHours":9`, true}, {1, `"expiryHours":12`, true},
		{1, `"expiryHours":24`, true}, {1, `"expiryHours":48`, true},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(fmt.Sprintf(`{"version":"e2ee-v1","count":%d,%s}`, tc.n, tc.field)))
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", i+1)
		h.ServeHTTP(w, r)
		if tc.valid && w.Code != 201 && w.Code != 202 || !tc.valid && w.Code != 400 {
			t.Errorf("%v: %d", tc, w.Code)
		}
	}
}
