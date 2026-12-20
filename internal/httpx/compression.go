package httpx

import "strings"

// validCompressionMode reports whether mode is one of the fixed per-upload
// compression policies. rc.5 never accepts per-part HTTP compression headers
// from upload clients; the encrypted payload flags are handled in the browser.
func validCompressionMode(mode string) bool {
	return mode == "off" || mode == "auto" || mode == "force"
}

func normalizeCompressionMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case "auto", "force":
		return strings.TrimSpace(mode)
	default:
		return "off"
	}
}
