package storage

import (
	"bytes"
	"runtime"
	"testing"
	"time"
)

func TestRC5ListTransfersMetadataOnly(t *testing.T) {
	fixed := time.Now()
	st, _ := newTestStore(t, fixed)
	manifest := bytes.Repeat([]byte("m"), 256*1024)
	const count = 8
	for i := 0; i < count; i++ {
		u, _, err := st.CreateTransfer(1, 7, "off")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.CompleteTransfer(u.ID, manifest, int64(MinRecordSize), sha256Hex(manifest)); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	list, err := st.ListTransfers()
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != count {
		t.Fatalf("ListTransfers returned %d rows, want %d", len(list), count)
	}
	for _, tr := range list {
		if len(tr.Manifest) != 0 {
			t.Fatalf("ListTransfers loaded manifest BLOB (%d bytes) for %s", len(tr.Manifest), tr.ID)
		}
		if tr.TokenHash != "" {
			t.Fatalf("ListTransfers loaded token hash for %s", tr.ID)
		}
		if tr.Size != int64(MinRecordSize) || tr.ETag == "" {
			t.Fatalf("metadata fields missing: %+v", tr)
		}
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 512*1024 {
		t.Fatalf("ListTransfers allocated %d bytes; expected metadata-only projection", allocated)
	}
}
