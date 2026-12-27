//go:build windows

package gui

import (
	"errors"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

type copyJob chan error

// Only the frame loop owns the job. A worker can finish after the window closes.
func (job *copyJob) start(write func() error) {
	if *job != nil {
		return
	}
	result := make(copyJob, 1)
	*job = result
	go func() { result <- write() }()
}

func copyToClipboard(hwnd uintptr, s string) error {
	if hwnd == 0 {
		return errors.New("no window")
	}
	text, err := syscall.UTF16FromString(s)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	kernel := syscall.NewLazyDLL("kernel32.dll")
	size := uintptr(len(text) * 2)
	mem, _, err := kernel.NewProc("GlobalAlloc").Call(2, size) // GMEM_MOVEABLE
	if mem == 0 {
		return err
	}
	defer func() {
		if mem != 0 {
			kernel.NewProc("GlobalFree").Call(mem)
		}
	}()
	ptr, _, err := kernel.NewProc("GlobalLock").Call(mem)
	if ptr == 0 {
		return err
	}
	kernel.NewProc("RtlMoveMemory").Call(ptr, uintptr(unsafe.Pointer(&text[0])), size)
	kernel.NewProc("GlobalUnlock").Call(mem)

	open := user32.NewProc("OpenClipboard")
	for i := 0; ; i++ {
		if ok, _, _ := open.Call(hwnd); ok != 0 {
			break
		}
		if i == 10 {
			return errors.New("clipboard busy")
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer user32.NewProc("CloseClipboard").Call()
	if ok, _, err := user32.NewProc("EmptyClipboard").Call(); ok == 0 {
		return err
	}
	if ok, _, err := user32.NewProc("SetClipboardData").Call(13, mem); ok == 0 {
		return err
	} // CF_UNICODETEXT
	mem = 0 // Ownership transferred to Windows.
	return nil
}
