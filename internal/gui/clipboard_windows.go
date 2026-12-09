//go:build windows

package gui

import (
	"os/exec"
	"strings"
)

func copyToClipboard(s string) {
	cmd := exec.Command("clip")
	cmd.Stdin = strings.NewReader(s)
	_ = cmd.Run()
}
