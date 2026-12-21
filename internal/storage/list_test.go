package storage

import (
	"bytes"
	"runtime"
	"testing"
	"time"
)

func TestRC5ListTransferSummariesMetadataOnly(t *testing.T) {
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
	list, err := st.ListTransferSummaries(count, 0)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != count {
		t.Fatalf("got %d summaries, want %d", len(list), count)
	}
	for _, tr := range list {
		if tr.ManifestSize != int64(len(manifest)) || tr.Size != int64(MinRecordSize) || tr.ETag == "" {
			t.Fatalf("metadata fields missing: %+v", tr)
		}
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 512*1024 {
		t.Fatalf("summary query allocated %d bytes; expected metadata-only projection", allocated)
	}
}
