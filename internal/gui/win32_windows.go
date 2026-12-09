//go:build windows

package gui

import (
	"os"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                    = syscall.NewLazyDLL("user32.dll")
	dwmapi                    = syscall.NewLazyDLL("dwmapi.dll")
	procFindWindowW           = user32.NewProc("FindWindowW")
	procGetWindowLongW        = user32.NewProc("GetWindowLongW")
	procSetWindowLongW        = user32.NewProc("SetWindowLongW")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procGetWindowThreadProcID = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procGetDpiForWindow       = user32.NewProc("GetDpiForWindow")
	procAdjustWindowRectEx    = user32.NewProc("AdjustWindowRectEx")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

const (
	gwlStyle        = ^uintptr(15) // -16
	gwlExStyle      = ^uintptr(19) // -20
	wsThickFrame    = 0x00040000
	wsMaximizeBox   = 0x00010000
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
)

// lockWindowSize removes the resize border and maximize box, then sizes the
// window so its *client* area is 360x340 dp at the current DPI. Gio's
// app.Size alone can be interpreted as the outer size on Windows, which
// clipped the bottom row of the dashboard at 125% scaling.
func lockWindowSize(title string) {
	go func() {
		pTitle, err := syscall.UTF16PtrFromString(title)
		if err != nil {
			return
		}
		for i := 0; i < 200; i++ {
			time.Sleep(50 * time.Millisecond)
			h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(pTitle)))
			if h == 0 {
				continue
			}
			var pid uint32
			procGetWindowThreadProcID.Call(h, uintptr(unsafe.Pointer(&pid)))
			if pid != uint32(os.Getpid()) {
				continue
			}
			if vis, _, _ := procIsWindowVisible.Call(h); vis == 0 {
				continue
			}
			style, _, _ := procGetWindowLongW.Call(h, gwlStyle)
			if style == 0 {
				continue
			}
			exStyle, _, _ := procGetWindowLongW.Call(h, gwlExStyle)
			next := style &^ (wsThickFrame | wsMaximizeBox)
			procSetWindowLongW.Call(h, gwlStyle, next)

			dpi, _, _ := procGetDpiForWindow.Call(h)
			if dpi == 0 {
				dpi = 96
			}
			cw := int32((clientWidthDp*dpi + 48) / 96)
			ch := int32((clientHeightDp*dpi + 48) / 96)

			r := winRect{Right: cw, Bottom: ch}
			procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), next, 0, exStyle)
			outerW := r.Right - r.Left
			outerH := r.Bottom - r.Top

			var cur winRect
			procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&cur)))
			procSetWindowPos.Call(h, 0, uintptr(cur.Left), uintptr(cur.Top),
				uintptr(outerW), uintptr(outerH),
				swpNoZOrder|swpNoActivate|swpFrameChanged)
			darkTitle(h)
			return
		}
	}()
}

func darkTitle(h uintptr) {
	on := int32(1)
	// 20 on Windows 20H1+, 19 on older Windows 10 builds.
	procDwmSetWindowAttribute.Call(h, 20, uintptr(unsafe.Pointer(&on)), 4)
	procDwmSetWindowAttribute.Call(h, 19, uintptr(unsafe.Pointer(&on)), 4)
}
