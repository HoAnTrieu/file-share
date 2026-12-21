package httpx

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTouchTransferFailureLogsSanitizedDebug(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	srv, _ := newTestServer(t)
	u, token, err := srv.st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	execFixture(t, srv, `CREATE TRIGGER fail_touch BEFORE UPDATE ON transfers
		BEGIN SELECT RAISE(ABORT,'touch-failed-secret'); END;`)

	req := httptest.NewRequest("PUT", "/api/uploads/"+u.ID+"/parts/1", nil)
	w := httptest.NewRecorder()
	ticket, release := srv.admitPart(w, req, u.ID, 1, "")
	if release == nil {
		t.Fatalf("touch failure aborted admission: %d %s", w.Code, w.Body)
	}
	check := func(stage string) {
		t.Helper()
		text := buf.String()
		if !strings.Contains(text, "touch transfer failed") {
			t.Fatalf("%s: missing debug log: %q", stage, text)
		}
		for _, secret := range []string{u.ID, token, "touch-failed-secret"} {
			if strings.Contains(text, secret) {
				t.Fatalf("%s: debug log leaked %q: %q", stage, secret, text)
			}
		}
	}
	check("admitPart")
	release()

	buf.Reset()
	srv.touchUploadActivity(u.ID, ticket)
	check("activity touch")
}
