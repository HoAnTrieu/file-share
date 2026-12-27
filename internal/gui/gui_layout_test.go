//go:build windows

package gui

import (
	"fmt"
	"image"
	"testing"

	"gioui.org/font/gofont"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget/material"

	"transfer/internal/status"
)

func newThemeForTest() *material.Theme {
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	return th
}

func newUIForTest() *UI {
	ui := &UI{}
	ui.PortEd.SetText("8080")
	ui.HTTPSPortEd.SetText("18443")
	ui.ApplyEnabled = true
	ui.CleanEnabled = true
	ui.RestartEnabled = true
	ui.LANEnabled = true
	ui.LANActive = true
	return ui
}

func TestSharedApply(t *testing.T) {
	ui := newUIForTest()
	ui.ApplyBtn.Click()
	if !ui.submitPorts(layout.Context{}) || ui.submitPorts(layout.Context{}) {
		t.Fatal("expected one submission")
	}
	h, s := ui.ports()
	if h != 8080 || s != 18443 {
		t.Fatal(h, s)
	}
}

func TestLayoutRows(t *testing.T) {
	th := newThemeForTest()
	states := map[string]status.Snapshot{
		"idle": {ServerRunning: true, UploadProgress: -1, DownloadProgress: -1,
			URLs:     []string{"http://192.0.2.10:8080", "http://localhost:8080"},
			LogLines: []string{"server started on 0.0.0.0:8080", "allow TCP 8080 in firewall"}},
		"busy": {ServerRunning: true, UploadProgress: 0.5, UploadName: "video.mp4",
			DownloadProgress: 0.25, DownloadName: "notes.pdf",
			URLs:     []string{"http://192.0.2.10:8080"},
			LogLines: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}},
		"error": {ServerRunning: false, ServerError: "listen tcp :8080: bind failed",
			UploadProgress: -1, DownloadProgress: -1},
		"restart": {ServerRunning: false, Restarting: true,
			UploadProgress: -1, DownloadProgress: -1},
	}

	// Row rectangles must be ordered, non-overlapping, and inside the window.
	prevBottom := unit.Dp(0)
	for _, r := range Rows {
		if r.Y < prevBottom {
			t.Fatalf("row %s overlaps previous row (y=%v prevBottom=%v)", r.Name, r.Y, prevBottom)
		}
		if r.Y+r.H > clientHeightDp {
			t.Fatalf("row %s bottom %v exceeds window %v", r.Name, r.Y+r.H, clientHeightDp)
		}
		prevBottom = r.Y + r.H
	}
	if Rows[len(Rows)-1].Y+Rows[len(Rows)-1].H > LayoutHeightDp {
		t.Fatalf("painted rows exceed LayoutHeightDp")
	}

	for name, snap := range states {
		for _, scale := range []float32{1.0, 1.25, 1.5, 2.0} {
			ops := new(op.Ops)
			gtx := layout.Context{
				Ops: ops,
				Constraints: layout.Constraints{
					Max: image.Point{X: int(clientWidthDp * scale), Y: int(clientHeightDp * scale)},
				},
				Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			}
			ui := newUIForTest()
			dims := Layout(gtx, th, snap, ui)
			fmt.Printf("%-8s scale=%.2f row=%dx%d window=%dx%d\n", name, scale,
				dims.Size.X, dims.Size.Y, gtx.Constraints.Max.X, gtx.Constraints.Max.Y)
			if dims.Size.X != gtx.Constraints.Max.X {
				t.Fatalf("%s scale %.2f: width %d != %d", name, scale, dims.Size.X, gtx.Constraints.Max.X)
			}
			if dims.Size.Y <= 0 || dims.Size.Y > gtx.Constraints.Max.Y {
				t.Fatalf("%s scale %.2f: height %d out of window %d", name, scale, dims.Size.Y, gtx.Constraints.Max.Y)
			}
			if want := int(float32(LayoutHeightDp) * scale); dims.Size.Y != want {
				t.Fatalf("%s scale %.2f: height %d != %d", name, scale, dims.Size.Y, want)
			}
		}
	}
}

func TestSegmentBarBounds(t *testing.T) {
	for _, p := range []float64{-1, 0, 0.01, 0.5, 1, 2} {
		ops := new(op.Ops)
		gtx := layout.Context{
			Ops:    ops,
			Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		}
		drawSegments(gtx, 0, 0, 200, 6, p)
	}
}
