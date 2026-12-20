package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminAccess(t *testing.T) {
	t.Run("closed when ADMIN_TOKEN is empty", func(t *testing.T) {
		srv, _ := newTestServer(t)
		h := srv.Handler()
		for _, auth := range []string{"", "Bearer ", "Bearer anything"} {
			req := httptest.NewRequest("GET", "/api/admin/uploads", nil)
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("admin list with empty token auth=%q => %d %s", auth, w.Code, w.Body)
			}
		}
		req := httptest.NewRequest("GET", "/api/admin/uploads", nil)
		req.Header.Set("Authorization", "Bearer ")
		if srv.adminAuthorized(req) {
			t.Fatal("empty admin token authorized an empty bearer")
		}

		ts := httptest.NewServer(h)
		defer ts.Close()
		_, out := postUpload(t, ts, "keep.bin")
		s := sessFrom(t, out)
		del := httptest.NewRequest("DELETE", "/api/uploads/"+s.id, nil)
		del.Header.Set("Authorization", "Bearer ")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, del)
		if w.Code == http.StatusNoContent {
			t.Fatal("empty admin token authorized a delete")
		}
		if _, err := srv.st.GetTransfer(s.id); err != nil {
			t.Fatalf("upload deleted by empty admin bearer: %v", err)
		}
	})

	t.Run("requires configured bearer", func(t *testing.T) {
		srv, _ := newTestServer(t)
		srv.cfg.AdminToken = "secret-admin-token"
		h := srv.Handler()
		ts := httptest.NewServer(h)
		defer ts.Close()
		for _, tc := range []struct {
			auth string
			want int
		}{
			{"", http.StatusUnauthorized},
			{"Bearer wrong", http.StatusUnauthorized},
			{"Bearer ", http.StatusUnauthorized},
			{"Bearer secret-admin-token", http.StatusOK},
		} {
			req := httptest.NewRequest("GET", "/api/admin/uploads", nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("auth=%q => %d, want %d", tc.auth, w.Code, tc.want)
			}
			if tc.want == http.StatusOK {
				var list []map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
					t.Fatalf("admin list json: %v", err)
				}
			}
		}
		// Configured bearer may delete an upload, but an empty bearer may not.
		_, out1 := postUpload(t, ts, "admin-delete.bin")
		s1 := sessFrom(t, out1)
		req := httptest.NewRequest("DELETE", "/api/uploads/"+s1.id, nil)
		req.Header.Set("Authorization", "Bearer secret-admin-token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNoContent {
			t.Fatalf("configured admin delete => %d %s", w.Code, w.Body)
		}
		_, out2 := postUpload(t, ts, "empty-delete.bin")
		s2 := sessFrom(t, out2)
		req = httptest.NewRequest("DELETE", "/api/uploads/"+s2.id, nil)
		req.Header.Set("Authorization", "Bearer ")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code == http.StatusNoContent {
			t.Fatal("empty bearer deleted an upload")
		}
		if _, err := srv.st.GetTransfer(s2.id); err != nil {
			t.Fatalf("upload deleted by empty bearer: %v", err)
		}
	})

	t.Run("admin list is bounded and paginated", func(t *testing.T) {
		srv, _ := newTestServer(t)
		srv.cfg.AdminToken = "secret-admin-token"
		for i := 0; i < 205; i++ {
			u, _, err := srv.st.CreateTransfer(1, 7, "off")
			if err != nil {
				t.Fatal(err)
			}
			_ = u
		}
		get := func(query string) []map[string]any {
			t.Helper()
			req := httptest.NewRequest("GET", "/api/admin/uploads"+query, nil)
			req.Header.Set("Authorization", "Bearer secret-admin-token")
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatalf("admin list %s => %d %s", query, w.Code, w.Body)
			}
			var list []map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
				t.Fatalf("admin list %s json: %v", query, err)
			}
			return list
		}
		if list := get(""); len(list) != 100 {
			t.Fatalf("default admin list len=%d, want 100", len(list))
		}
		if list := get("?limit=5&offset=2"); len(list) != 5 {
			t.Fatalf("paged admin list len=%d, want 5", len(list))
		}
		if list := get("?limit=1000"); len(list) != 200 {
			t.Fatalf("clamped admin list len=%d, want 200", len(list))
		}
		if list := get("?limit=0&offset=-5"); len(list) != 100 {
			t.Fatalf("invalid admin query len=%d, want default 100", len(list))
		}
		for _, entry := range get("?limit=1") {
			for _, forbidden := range []string{"tokenHash", "manifest", "writeToken"} {
				if _, ok := entry[forbidden]; ok {
					t.Fatalf("admin list exposed %q: %v", forbidden, entry)
				}
			}
		}
	})

	t.Run("admin list omits secrets", func(t *testing.T) {
		srv, _ := newTestServer(t)
		srv.cfg.AdminToken = "secret-admin-token"
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		_, out := postUpload(t, ts, "x.bin")
		s := sessFrom(t, out)
		if code := putRecord(t, ts.URL, s, 1, makeRecord(64)); code != 204 {
			t.Fatalf("put %d", code)
		}
		if code, _ := completeRecord(t, ts.URL, s, []byte("manifest")); code != 200 {
			t.Fatalf("complete %d", code)
		}
		req := httptest.NewRequest("GET", "/api/admin/uploads", nil)
		req.Header.Set("Authorization", "Bearer secret-admin-token")
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("admin list %d %s", w.Code, w.Body)
		}
		body := w.Body.String()
		for _, forbidden := range []string{"tokenHash", "manifest", "writeToken", s.token} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("admin list exposed %q: %s", forbidden, body)
			}
		}
	})
}
