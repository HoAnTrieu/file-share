package status

import (
	"testing"
	"time"
)

func TestLogBufferTrimsToTen(t *testing.T) {
	tr := New()
	for i := 0; i < 25; i++ {
		tr.Log("line")
	}
	snap := tr.Snapshot()
	if len(snap.LogLines) != 10 {
		t.Fatalf("expected 10 lines, got %d", len(snap.LogLines))
	}
}

func TestClearCompletedTransferOnly(t *testing.T) {
	tr := New()
	tr.SetUpload("done.bin", 1, "")
	tr.SetDownload("done.bin", 1, "")

	// A newer transfer with a different name must not be cleared.
	tr.ClearUploadIf("other.bin")
	tr.ClearDownloadIf("other.bin")
	if tr.Snapshot().UploadProgress != 1 || tr.Snapshot().DownloadProgress != 1 {
		t.Fatal("cleared a different transfer")
	}

	tr.ClearUploadIf("done.bin")
	tr.ClearDownloadIf("done.bin")
	snap := tr.Snapshot()
	if snap.UploadProgress != -1 || snap.DownloadProgress != -1 {
		t.Fatalf("completed rows not cleared: %v %v", snap.UploadProgress, snap.DownloadProgress)
	}
	if snap.UploadName != "" || snap.DownloadName != "" {
		t.Fatal("names not cleared")
	}
}

func TestClearIncompleteTransferIsKept(t *testing.T) {
	tr := New()
	tr.SetUpload("half.bin", 0.5, "")
	tr.ClearUploadIf("half.bin")
	if tr.Snapshot().UploadProgress != 0.5 {
		t.Fatal("in-progress transfer was cleared")
	}
}

func TestClearStalledRows(t *testing.T) {
	tr := New()
	tr.SetUpload("stalled.bin", 0.25, "")
	tr.SetDownload("stalled.bin", 0.25, "")

	// Simulate no progress for three minutes.
	tr.mu.Lock()
	tr.uploadUpdated = time.Now().Add(-3 * time.Minute)
	tr.downloadUpdated = time.Now().Add(-3 * time.Minute)
	tr.mu.Unlock()

	tr.ClearStalled(2 * time.Minute)
	snap := tr.Snapshot()
	if snap.UploadProgress != -1 || snap.DownloadProgress != -1 {
		t.Fatalf("stalled rows not cleared: %v %v", snap.UploadProgress, snap.DownloadProgress)
	}
}

func TestClearStalledKeepsRecentAndFinished(t *testing.T) {
	tr := New()
	tr.SetUpload("recent.bin", 0.5, "")
	tr.SetDownload("done.bin", 1, "")

	tr.ClearStalled(2 * time.Minute)
	snap := tr.Snapshot()
	if snap.UploadProgress != 0.5 {
		t.Fatal("recent in-progress upload was cleared")
	}
	if snap.DownloadProgress != 1 {
		t.Fatal("finished download was cleared")
	}
}
