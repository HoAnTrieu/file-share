package config

import (
	"os"
	"strconv"
)

type Config struct {
	DataDir            string
	Listen             string
	BaseURL            string
	AdminToken         string
	ShortExpirySeconds int
	ChunkSize          int
	MaxUploadSize      int64
	DefaultExpiryDays  int
	// TrustProxy lets the rate limiter use X-Forwarded-For / X-Real-IP.
	// Only enable when the server sits behind a proxy you control.
	TrustProxy bool
	// Queue lane capacities, 1-4.
	MaxUploads      int
	MaxDownloads    int
	Version         string
	CompressionMode string // "auto" enables optional gzip uploads; default is off.
}

// EnvInt returns an environment integer clamped to [min,max], or def when the
// variable is missing/invalid.
func EnvInt(name string, def, min, max int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		return def
	}
	return n
}
