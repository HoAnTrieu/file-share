package httpx

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"transfer/internal/status"
)

func TestCreateErrorsArePublicMessages(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		msg    string
	}{
		{500, "server_error", "internal server error"},
		{507, "insufficient_storage", "insufficient storage"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			srv, _ := newTestServer(t)
			if tc.status == 500 {
				execFixture(t, srv, `CREATE TRIGGER fail_create BEFORE INSERT ON transfers
					BEGIN SELECT RAISE(ABORT,'private-database-marker'); END;`)
			} else {
				if strconv.IntSize < 64 {
					t.Skip("requires a 64-bit chunk size")
				}
				// Force the reserve check to fail without filling the test disk.
				srv.cfg.ChunkSize = int(^uint(0) >> 1)
			}
			req := httptest.NewRequest("POST", "/api/uploads", strings.NewReader(`{"version":"e2ee-v1","count":1,"expiryDays":1}`))
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, req)
			var body struct {
				Error struct{ Code, Message string }
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status ||
				body.Error.Code != tc.code || body.Error.Message != tc.msg {
				t.Fatalf("unexpected public response %d %s", w.Code, w.Body)
			}
			if c := srv.q.Counts(); c.UploadActive != 0 || c.UploadWaiting != 0 {
				t.Fatalf("leaked queue slot: %+v", c)
			}
		})
	}
}

func TestCleanupLogOmitsDatabaseDetails(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.tracker = status.New()
	execFixture(t, srv, "DROP TABLE transfer_parts")
	if _, err := srv.RunCleanup(); err == nil {
		t.Fatal("expected cleanup to fail")
	}
	lines := strings.Join(srv.tracker.Snapshot().LogLines, "\n")
	if !strings.Contains(lines, "cleanup failed") || strings.Contains(lines, "transfer_parts") {
		t.Fatalf("unexpected dashboard log: %q", lines)
	}
}
