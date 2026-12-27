package gui

import (
	"runtime"
	"testing"
	"time"
)

func TestCopyBusy(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if ok, _, _ := user32.NewProc("OpenClipboard").Call(0); ok == 0 {
		t.Skip("clipboard already in use")
	}
	defer user32.NewProc("CloseClipboard").Call()
	hwnd, _, _ := user32.NewProc("GetDesktopWindow").Call()
	var job copyJob
	job.start(func() error { return copyToClipboard(hwnd, "test") })
	select {
	case err := <-job:
		if err == nil {
			t.Fatal("reported success while locked")
		}
	case <-time.After(time.Second):
		t.Fatal("clipboard did not time out")
	}
}

func TestCopyRepeated(t *testing.T) {
	var job copyJob
	gate := make(chan struct{})
	returned := make(chan struct{})
	go func() {
		job.start(func() error { <-gate; return nil })
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		close(gate)
		t.Fatal("blocked UI")
	}
	first := job
	job.start(func() error { t.Error("duplicate"); return nil })
	close(gate)
	if first != job || <-first != nil {
		t.Fatal("lost result")
	}
}
