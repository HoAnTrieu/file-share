//go:build windows

package gui

import (
	"fmt"
	"image"
	"image/color"
	"strconv"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"transfer/internal/status"
	"transfer/internal/storage"
)

var (
	colBg     = color.NRGBA{R: 0x05, G: 0x0a, B: 0x05, A: 0xff}
	colPanel  = color.NRGBA{R: 0x0a, G: 0x14, B: 0x0a, A: 0xff}
	colTrack  = color.NRGBA{R: 0x1f, G: 0x3a, B: 0x1f, A: 0xff}
	colFg     = color.NRGBA{R: 0xb6, G: 0xff, B: 0xb6, A: 0xff}
	colAccent = color.NRGBA{R: 0x39, G: 0xff, B: 0x14, A: 0xff}
	colDim    = color.NRGBA{R: 0x5f, G: 0xa8, B: 0x5f, A: 0xff}
	colYellow = color.NRGBA{R: 0xff, G: 0xc1, B: 0x07, A: 0xff}
	colRed    = color.NRGBA{R: 0xff, G: 0x3b, B: 0x3b, A: 0xff}
)

const (
	LayoutHeightDp = 420
	clientWidthDp  = 360
	clientHeightDp = 436
)

type Row struct {
	Name string
	Y    unit.Dp
	H    unit.Dp
}

var Rows = []Row{
	{"title", 6, 22},
	{"queue", 30, 11},
	{"upload", 47, 34},
	{"download", 85, 34},
	{"url", 123, 30},
	{"port", 159, 32},
	{"buttons", 197, 30},
	{"https", 233, 30},
	{"log", 269, 143},
}

type Actions struct {
	LANActive   func() bool
	ToggleLAN   func()
	ExportCA    func() error
	CurrentPort func() int
	HTTPSPort   int
	ApplyPorts  func(httpPort, httpsPort int) error
	Restart     func() error
	Cleanup     func() (storage.CleanupResult, error)
}

type UI struct {
	LANBtn, ExportBtn     widget.Clickable
	LANActive, LANEnabled bool
	URLBtn                widget.Clickable
	PortEd                widget.Editor
	HTTPSPortEd           widget.Editor
	ApplyBtn              widget.Clickable
	CleanBtn              widget.Clickable
	RestartBtn            widget.Clickable

	CopyDone       bool
	CopyUntil      time.Time
	RestartUntil   time.Time
	ApplyEnabled   bool
	CleanEnabled   bool
	RestartEnabled bool
	CleanRunning   bool
}

func Layout(gtx layout.Context, th *material.Theme, snap status.Snapshot, ui *UI) layout.Dimensions {
	w := gtx.Constraints.Max.X

	place(gtx, 10, Rows[0].Y, 210, Rows[0].H, func(c layout.Context) layout.Dimensions {
		lbl := material.Body1(th, "TRANSFER.EXE")
		lbl.Color = colAccent
		lbl.TextSize = unit.Sp(15)
		lbl.Font.Typeface = "Go Mono"
		return lbl.Layout(c)
	})
	place(gtx, 222, Rows[0].Y, 128, Rows[0].H, func(c layout.Context) layout.Dimensions {
		return statusRow(c, th, snap)
	})
	place(gtx, 10, Rows[1].Y, 340, Rows[1].H, func(c layout.Context) layout.Dimensions {
		lbl := material.Caption(th, queueText(snap))
		lbl.Color = colDim
		lbl.TextSize = unit.Sp(9)
		lbl.Font.Typeface = "Go Mono"
		return lbl.Layout(c)
	})
	fillAt(gtx, 10, 43, 340, 1, colDim)

	place(gtx, 10, Rows[2].Y, 340, Rows[2].H, func(c layout.Context) layout.Dimensions {
		return barBlock(c, th, "UPLOAD", snap.UploadName, snap.UploadProgress, snap.UploadSpeed)
	})
	place(gtx, 10, Rows[3].Y, 340, Rows[3].H, func(c layout.Context) layout.Dimensions {
		return barBlock(c, th, "DOWNLOAD", snap.DownloadName, snap.DownloadProgress, snap.DownloadSpeed)
	})
	place(gtx, 10, Rows[4].Y, 340, Rows[4].H, func(c layout.Context) layout.Dimensions {
		return urlRow(c, th, snap, ui)
	})
	place(gtx, 10, Rows[5].Y, 340, Rows[5].H, func(c layout.Context) layout.Dimensions {
		return portRow(c, th, ui)
	})
	place(gtx, 10, Rows[6].Y, 340, Rows[6].H, func(c layout.Context) layout.Dimensions {
		return buttonsRow(c, th, ui)
	})
	place(gtx, 10, Rows[7].Y, 340, Rows[7].H, func(c layout.Context) layout.Dimensions {
		label := "ENABLE HTTPS"
		if ui.LANActive {
			label = "DISABLE HTTPS"
		}
		place(c, 0, 0, 160, 30, func(b layout.Context) layout.Dimensions {
			return pixelButton(b, th, &ui.LANBtn, label, ui.LANEnabled)
		})
		place(c, 168, 0, 172, 30, func(b layout.Context) layout.Dimensions {
			return pixelButton(b, th, &ui.ExportBtn, "EXPORT CA", ui.LANEnabled && ui.LANActive)
		})
		return layout.Dimensions{Size: c.Constraints.Max}
	})
	place(gtx, 10, Rows[8].Y, 340, Rows[8].H, func(c layout.Context) layout.Dimensions {
		return logBlock(c, th, snap.LogLines)
	})

	return layout.Dimensions{Size: image.Point{X: w, Y: gtx.Dp(unit.Dp(LayoutHeightDp))}}
}

// place clips a row to its own rectangle and offsets it to an absolute spot.
func place(gtx layout.Context, x, y, w, h unit.Dp, fn func(layout.Context) layout.Dimensions) layout.Dimensions {
	pxW, pxH := gtx.Dp(w), gtx.Dp(h)
	st := op.Offset(image.Pt(gtx.Dp(x), gtx.Dp(y))).Push(gtx.Ops)
	cl := clip.Rect{Max: image.Pt(pxW, pxH)}.Push(gtx.Ops)
	c := gtx
	c.Constraints = layout.Constraints{Min: image.Point{}, Max: image.Pt(pxW, pxH)}
	d := fn(c)
	cl.Pop()
	st.Pop()
	return d
}

func fillAt(gtx layout.Context, x, y, w, h unit.Dp, col color.NRGBA) {
	st := op.Offset(image.Pt(gtx.Dp(x), gtx.Dp(y))).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, col, clip.Rect{Max: image.Pt(gtx.Dp(w), gtx.Dp(h))}.Op())
	st.Pop()
}

func queueText(snap status.Snapshot) string {
	s := fmt.Sprintf("UP %d", snap.UploadActive)
	if snap.UploadWaiting > 0 {
		s += fmt.Sprintf(" +%d wait", snap.UploadWaiting)
	}
	s += fmt.Sprintf(" / DOWN %d", snap.DownloadActive)
	if snap.DownloadWaiting > 0 {
		s += fmt.Sprintf(" +%d wait", snap.DownloadWaiting)
	}
	return s
}

func statusRow(gtx layout.Context, th *material.Theme, snap status.Snapshot) layout.Dimensions {
	col := colRed
	label := "STOPPED"
	switch {
	case snap.Restarting:
		col, label = colYellow, "RESTARTING"
	case snap.ServerError != "":
		col, label = colRed, "ERROR"
	case snap.ServerRunning && (snap.UploadProgress >= 0 || snap.DownloadProgress >= 0):
		col, label = colYellow, "BUSY"
	case snap.ServerRunning:
		col, label = colAccent, "RUNNING"
	}

	d := gtx.Dp(unit.Dp(8))
	dot := op.Offset(image.Pt(0, gtx.Dp(unit.Dp(5)))).Push(gtx.Ops)
	paint.FillShape(gtx.Ops, col, clip.Ellipse{Max: image.Pt(d, d)}.Op(gtx.Ops))
	dot.Pop()

	st := op.Offset(image.Pt(gtx.Dp(unit.Dp(13)), 0)).Push(gtx.Ops)
	lbl := material.Body1(th, label)
	lbl.Color = col
	lbl.TextSize = unit.Sp(11)
	lbl.Font.Typeface = "Go Mono"
	dim := lbl.Layout(gtx)
	st.Pop()
	return dim
}

func barBlock(gtx layout.Context, th *material.Theme, label, name string, progress float64, speed string) layout.Dimensions {
	w := gtx.Constraints.Max.X

	lbl := material.Caption(th, label)
	lbl.Color = colAccent
	lbl.TextSize = unit.Sp(9)
	lbl.Font.Typeface = "Go Mono"
	lbl.Layout(gtx)

	txt := "idle"
	if name != "" {
		txt = name
	}
	if progress >= 0 {
		txt = fmt.Sprintf("%s %d%% %s", txt, int(progress*100+0.5), speed)
	}
	if len(txt) > 46 {
		txt = txt[:43] + "..."
	}
	st := op.Offset(image.Pt(0, gtx.Dp(unit.Dp(12)))).Push(gtx.Ops)
	val := material.Body2(th, txt)
	val.Color = colFg
	val.TextSize = unit.Sp(10)
	val.Font.Typeface = "Go Mono"
	val.Layout(gtx)
	st.Pop()

	drawSegments(gtx, 0, gtx.Dp(unit.Dp(28)), w, gtx.Dp(unit.Dp(6)), progress)
	return layout.Dimensions{Size: image.Pt(w, gtx.Dp(unit.Dp(34)))}
}

// drawSegments paints a pixel-style segmented bar. progress < 0 draws empty.
func drawSegments(gtx layout.Context, x, y, w, h int, progress float64) {
	if w <= 0 || h <= 0 {
		return
	}
	st := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	defer st.Pop()

	paint.FillShape(gtx.Ops, colTrack, clip.Rect{Max: image.Pt(w, h)}.Op())

	const segments = 24
	gap := gtx.Dp(unit.Dp(1))
	if gap < 1 {
		gap = 1
	}
	segW := (w - gap*(segments-1)) / segments
	if segW < 1 {
		segW = 1
	}
	filled := int(progress*segments + 0.5)
	if filled < 0 {
		filled = 0
	}
	if filled > segments {
		filled = segments
	}
	for i := 0; i < segments; i++ {
		col := colTrack
		if i < filled {
			col = colAccent
		}
		sx := i * (segW + gap)
		paint.FillShape(gtx.Ops, col, clip.Rect{Min: image.Pt(sx, 0), Max: image.Pt(sx+segW, h)}.Op())
	}
}

func urlRow(gtx layout.Context, th *material.Theme, snap status.Snapshot, ui *UI) layout.Dimensions {
	w := gtx.Constraints.Max.X
	bw := gtx.Dp(unit.Dp(58))
	bh := gtx.Dp(unit.Dp(28))

	if len(snap.URLs) == 0 {
		lbl := material.Caption(th, "no address")
		lbl.Color = colRed
		lbl.TextSize = unit.Sp(9)
		lbl.Font.Typeface = "Go Mono"
		lbl.Layout(gtx)
		return layout.Dimensions{Size: image.Pt(w, bh)}
	}

	bc := gtx
	bc.Constraints = layout.Constraints{Min: image.Point{}, Max: image.Pt(bw, bh)}
	pixelButton(bc, th, &ui.URLBtn, "COPY", true)

	primary := snap.URLs[0]
	if ui.CopyDone {
		primary = "copied!"
	}
	if len(primary) > 44 {
		primary = primary[:41] + "..."
	}
	local := ""
	if len(snap.URLs) > 1 {
		local = "local: " + snap.URLs[len(snap.URLs)-1]
		if len(local) > 46 {
			local = local[:43] + "..."
		}
	}

	offX := bw + gtx.Dp(unit.Dp(6))
	st := clip.Rect{Min: image.Pt(offX, 0), Max: image.Pt(w, bh)}.Push(gtx.Ops)
	so := op.Offset(image.Pt(offX, gtx.Dp(unit.Dp(0)))).Push(gtx.Ops)
	top := material.Caption(th, primary)
	top.Color = colAccent
	top.TextSize = unit.Sp(9)
	top.Font.Typeface = "Go Mono"
	top.Layout(gtx)
	so.Pop()

	if local != "" {
		lo := op.Offset(image.Pt(offX, gtx.Dp(unit.Dp(13)))).Push(gtx.Ops)
		lbl := material.Caption(th, local)
		lbl.Color = colDim
		lbl.TextSize = unit.Sp(8)
		lbl.Font.Typeface = "Go Mono"
		lbl.Layout(gtx)
		lo.Pop()
	}
	st.Pop()

	return layout.Dimensions{Size: image.Pt(w, bh)}
}

func portRow(gtx layout.Context, th *material.Theme, ui *UI) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y

	// Panel and border.
	paint.FillShape(gtx.Ops, colTrack, clip.Rect{Max: image.Pt(w, h)}.Op())
	inset := gtx.Dp(unit.Dp(1))
	paint.FillShape(gtx.Ops, colPanel, clip.Rect{Min: image.Pt(inset, inset), Max: image.Pt(w-inset, h-inset)}.Op())

	field := func(x unit.Dp, name string, editor *widget.Editor) {
		place(gtx, x, 10, 38, 12, func(c layout.Context) layout.Dimensions {
			lbl := material.Caption(th, name)
			lbl.Color = colAccent
			lbl.TextSize = unit.Sp(9)
			lbl.Font.Typeface = "Go Mono"
			return lbl.Layout(c)
		})

		// Editor box.
		place(gtx, x+38, 3, 78, 26, func(c layout.Context) layout.Dimensions {
			paint.FillShape(c.Ops, colBg, clip.Rect{Max: image.Pt(c.Constraints.Max.X, c.Constraints.Max.Y)}.Op())
			return layout.Dimensions{Size: image.Pt(c.Constraints.Max.X, c.Constraints.Max.Y)}
		})
		place(gtx, x+39, 4, 76, 24, func(c layout.Context) layout.Dimensions {
			b := widget.Border{Color: colAccent, Width: unit.Dp(1)}
			return b.Layout(c, func(c layout.Context) layout.Dimensions {
				place(c, 4, 4, 68, 16, func(ec layout.Context) layout.Dimensions {
					ed := material.Editor(th, editor, "")
					ed.TextSize = unit.Sp(10)
					ed.Color = colFg
					ed.HintColor = colDim
					ed.Font.Typeface = "Go Mono"
					return ed.Layout(ec)
				})
				return layout.Dimensions{Size: image.Pt(c.Constraints.Max.X, c.Constraints.Max.Y)}
			})
		})

	}
	field(6, "HTTP", &ui.PortEd)
	field(138, "HTTPS", &ui.HTTPSPortEd)
	place(gtx, 268, 3, 66, 26, func(c layout.Context) layout.Dimensions {
		return pixelButton(c, th, &ui.ApplyBtn, "APPLY", ui.ApplyEnabled)
	})

	return layout.Dimensions{Size: image.Pt(w, h)}
}

func (ui *UI) ports() (int, int) {
	h, _ := strconv.Atoi(ui.PortEd.Text())
	s, _ := strconv.Atoi(ui.HTTPSPortEd.Text())
	return h, s
}

func (ui *UI) submitPorts(gtx layout.Context) bool {
	submit := ui.ApplyBtn.Clicked(gtx)
	for _, ed := range []*widget.Editor{&ui.PortEd, &ui.HTTPSPortEd} {
		if ev, ok := ed.Update(gtx); ok {
			if _, ok := ev.(widget.SubmitEvent); ok {
				submit = true
			}
		}
	}
	return submit && ui.ApplyEnabled
}

func buttonsRow(gtx layout.Context, th *material.Theme, ui *UI) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y

	cleanLabel := "CLEAN"
	if ui.CleanRunning {
		cleanLabel = "CLEANING"
	}
	restartLabel := "RESTART"
	if time.Now().Before(ui.RestartUntil) {
		restartLabel = "SURE?"
	}

	place(gtx, 0, 0, 160, 30, func(c layout.Context) layout.Dimensions {
		return pixelButton(c, th, &ui.CleanBtn, cleanLabel, ui.CleanEnabled)
	})
	place(gtx, 168, 0, 172, 30, func(c layout.Context) layout.Dimensions {
		return pixelButton(c, th, &ui.RestartBtn, restartLabel, ui.RestartEnabled)
	})
	return layout.Dimensions{Size: image.Pt(w, h)}
}

func pixelButton(gtx layout.Context, th *material.Theme, b *widget.Clickable, label string, enabled bool) layout.Dimensions {
	w, h := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	if !enabled {
		drawPixelButton(gtx, th, label, colPanel, colDim, colTrack)
		return layout.Dimensions{Size: image.Pt(w, h)}
	}
	return b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		bg, fg := colPanel, colAccent
		if b.Hovered() {
			bg = colTrack
		}
		if b.Pressed() {
			bg, fg = colAccent, colBg
		}
		drawPixelButton(gtx, th, label, bg, fg, colAccent)
		return layout.Dimensions{Size: image.Pt(w, h)}
	})
}

func drawPixelButton(gtx layout.Context, th *material.Theme, label string, bg, fg, border color.NRGBA) {
	w, h := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	paint.FillShape(gtx.Ops, border, clip.Rect{Max: image.Pt(w, h)}.Op())
	inset := gtx.Dp(unit.Dp(1))
	paint.FillShape(gtx.Ops, bg, clip.Rect{Min: image.Pt(inset, inset), Max: image.Pt(w-inset, h-inset)}.Op())
	lineH := gtx.Dp(unit.Dp(12))
	px := gtx.Metric.PxPerDp
	yDp := unit.Dp(float32(h-lineH) / 2 / px)
	wDp := unit.Dp(float32(w) / px)
	hDp := unit.Dp(float32(lineH) / px)
	place(gtx, 8, yDp, wDp, hDp, func(c layout.Context) layout.Dimensions {
		lbl := material.Body2(th, label)
		lbl.Color = fg
		lbl.TextSize = unit.Sp(9)
		lbl.Font.Typeface = "Go Mono"
		return lbl.Layout(c)
	})
}

func logBlock(gtx layout.Context, th *material.Theme, logs []string) layout.Dimensions {
	w := gtx.Constraints.Max.X
	h := gtx.Constraints.Max.Y
	inset := gtx.Dp(unit.Dp(1))
	if w <= 2*inset || h <= 2*inset {
		return layout.Dimensions{Size: image.Pt(w, h)}
	}

	paint.FillShape(gtx.Ops, colAccent, clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, colPanel, clip.Rect{Min: image.Pt(inset, inset), Max: image.Pt(w-inset, h-inset)}.Op())

	pad := gtx.Dp(unit.Dp(4))
	lineH := gtx.Dp(unit.Dp(13))
	start := 0
	if len(logs) > 10 {
		start = len(logs) - 10
	}

	cl := clip.Rect{Min: image.Pt(inset+pad, inset+pad), Max: image.Pt(w-inset-pad, h-inset)}.Push(gtx.Ops)
	for i := 0; i < 10; i++ {
		line := ""
		if start+i < len(logs) {
			line = logs[start+i]
		}
		if len(line) > 46 {
			line = line[:43] + "..."
		}
		so := op.Offset(image.Pt(inset+pad, inset+pad+i*lineH)).Push(gtx.Ops)
		ed := material.Body2(th, line)
		ed.Color = colFg
		ed.TextSize = unit.Sp(9)
		ed.Font.Typeface = "Go Mono"
		ed.Layout(gtx)
		so.Pop()
	}
	cl.Pop()

	return layout.Dimensions{Size: image.Pt(w, h)}
}

func Run(tracker *status.Tracker, actions Actions, shutdown func()) {
	w := new(app.Window)
	w.Option(app.Title("TRANSFER.EXE"))
	w.Option(app.Size(unit.Dp(clientWidthDp), unit.Dp(clientHeightDp)))
	w.Option(app.MinSize(unit.Dp(clientWidthDp), unit.Dp(clientHeightDp)))
	w.Option(app.MaxSize(unit.Dp(clientWidthDp), unit.Dp(clientHeightDp)))
	lockWindowSize("TRANSFER.EXE")

	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	th.Palette.Bg = colBg
	th.Palette.Fg = colFg
	th.Palette.ContrastBg = colAccent

	ui := &UI{}
	for _, ed := range []*widget.Editor{&ui.PortEd, &ui.HTTPSPortEd} {
		ed.SingleLine = true
		ed.Filter = "0123456789"
		ed.MaxLen = 5
		ed.Submit = true
	}
	ui.HTTPSPortEd.SetText(strconv.Itoa(actions.HTTPSPort))
	if actions.CurrentPort != nil {
		ui.PortEd.SetText(strconv.Itoa(actions.CurrentPort()))
	}
	ui.ApplyEnabled = actions.ApplyPorts != nil
	ui.CleanEnabled = actions.Cleanup != nil
	ui.RestartEnabled = actions.Restart != nil

	var ops op.Ops
	var cleanRunning, restarting, applying atomic.Bool
	var changingLAN atomic.Bool
	var hwnd uintptr
	var pending copyJob

	applyPort := func() {
		if actions.ApplyPorts == nil || changingLAN.Load() || restarting.Load() || !applying.CompareAndSwap(false, true) {
			return
		}
		h, s := ui.ports()
		go func() {
			defer func() {
				applying.Store(false)
				w.Invalidate()
			}()
			if err := actions.ApplyPorts(h, s); err != nil {
				tracker.Log(err.Error())
			}
		}()
	}

	restart := func() {
		if actions.Restart == nil || !restarting.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer func() {
				restarting.Store(false)
				w.Invalidate()
			}()
			_ = actions.Restart()
		}()
	}

	go func() {
		for {
			time.Sleep(300 * time.Millisecond)
			w.Invalidate()
		}
	}()

	for {
		e := w.Event()
		switch e := e.(type) {
		case app.Win32ViewEvent:
			hwnd = e.HWND
		case app.DestroyEvent:
			shutdown()
			return
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			paint.Fill(gtx.Ops, colBg)
			snap := tracker.Snapshot()

			ui.LANEnabled = actions.ToggleLAN != nil && !changingLAN.Load() && !restarting.Load() && !applying.Load()
			if ui.LANEnabled && actions.LANActive != nil {
				ui.LANActive = actions.LANActive()
			}
			if ui.LANBtn.Clicked(gtx) && ui.LANEnabled {
				changingLAN.Store(true)
				go func() {
					actions.ToggleLAN()
					changingLAN.Store(false)
					w.Invalidate()
				}()
			}
			if ui.ExportBtn.Clicked(gtx) && ui.LANEnabled && ui.LANActive && actions.ExportCA != nil {
				go func() {
					if err := actions.ExportCA(); err != nil {
						tracker.Log("Cannot export ca.crt")
					} else {
						tracker.Log("Public ca.crt opened in Explorer")
					}
				}()
			}
			select {
			case err := <-pending:
				pending = nil
				if err != nil {
					tracker.Log("Copy failed. Try COPY again.")
				} else {
					ui.CopyUntil = time.Now().Add(1500 * time.Millisecond)
				}
			default:
			}
			if ui.URLBtn.Clicked(gtx) && len(snap.URLs) > 0 {
				ui.CopyUntil = time.Time{}
				window, url := hwnd, snap.URLs[0]
				pending.start(func() error { return copyToClipboard(window, url) })
			}

			if ui.submitPorts(gtx) {
				applyPort()
			}

			cleanClicked := ui.CleanBtn.Clicked(gtx)
			if cleanClicked && ui.CleanEnabled && !cleanRunning.Load() && cleanRunning.CompareAndSwap(false, true) {
				go func() {
					defer func() {
						cleanRunning.Store(false)
						w.Invalidate()
					}()
					res, err := actions.Cleanup()
					if err != nil {
						// RunCleanup already recorded a sanitized failure.
						return
					}
					if res.Total() == 0 {
						tracker.Log("cleanup: nothing to remove")
					}
				}()
			}

			restartClicked := ui.RestartBtn.Clicked(gtx)
			if restartClicked && ui.RestartEnabled && !restarting.Load() && !applying.Load() && !changingLAN.Load() {
				active := (snap.UploadProgress >= 0 && snap.UploadProgress < 1) ||
					(snap.DownloadProgress >= 0 && snap.DownloadProgress < 1)
				now := time.Now()
				if active && now.Before(ui.RestartUntil) {
					ui.RestartUntil = time.Time{}
					restart()
				} else if active {
					ui.RestartUntil = now.Add(3 * time.Second)
				} else {
					restart()
				}
			}
			if !ui.RestartUntil.IsZero() && time.Now().After(ui.RestartUntil) {
				ui.RestartUntil = time.Time{}
			}

			ui.CopyDone = time.Now().Before(ui.CopyUntil)
			ui.CleanRunning = cleanRunning.Load()
			ui.CleanEnabled = actions.Cleanup != nil && !cleanRunning.Load()
			idle := !applying.Load() && !restarting.Load() && !changingLAN.Load()
			ui.ApplyEnabled = actions.ApplyPorts != nil && idle
			ui.RestartEnabled = actions.Restart != nil && idle

			Layout(gtx, th, snap, ui)
			e.Frame(gtx.Ops)
		}
	}
}
