package storage

import (
	"testing"
	"time"
)

func TestTouchTransferReturnsDBError(t *testing.T) {
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	st, _ := newTestStore(t, fixed)
	u, _, err := st.CreateTransfer(1, 7, "off")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TouchTransfer(u.ID); err != nil {
		t.Fatalf("touch on open store: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.TouchTransfer(u.ID); err == nil {
		t.Fatal("TouchTransfer hid a database failure")
	}
}
