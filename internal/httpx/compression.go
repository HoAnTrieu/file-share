package httpx

import (
	"fmt"
	"net/http"

	"transfer/internal/status"
	"transfer/internal/storage"
)

func compressionOffer(mode string) string {
	if mode == "auto" || mode == "force" {
		return "gzip"
	}
	return "none"
}

// Check both before reading a body and at publication. Different indices
// may use different encodings, but an acknowledged index is immutable.
func (s *Server) validPartEncoding(w http.ResponseWriter, u *storage.Upload, partNo int, encoding string) bool {
	switch u.CompressionMode {
	case "auto":
		return true
	case "force":
		if encoding == "gzip" {
			return true
		}
	case "off":
		if encoding == storage.EncodingRaw {
			return true
		}
	}
	jsonErr(w, "bad_request", fmt.Sprintf("encoding for part %d not allowed by upload policy", partNo), 400)
	return false
}

func compressionStats(parts []storage.Part) status.CompressionStats {
	var c status.CompressionStats
	for _, p := range parts {
		if p.Encoding == "gzip" {
			c.GzipParts++
		} else {
			c.RawParts++
		}
		c.OriginalBytes += p.Size
		c.StoredBytes += p.StoredSize
	}
	return c
}
