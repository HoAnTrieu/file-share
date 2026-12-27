package config

import (
	"fmt"
	"os"
	"strconv"
)

func ParseMaxStorageBytes(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("MAX_STORAGE_BYTES must be a non-negative int64")
	}
	return n, nil
}

type Config struct {
	DataDir            string
	Listen             string
	BaseURL            string
	AdminToken         string
	ShortExpirySeconds int
	ChunkSize          int
	// TrustProxy lets the rate limiter use X-Forwarded-For / X-Real-IP.
	// Only enable when the server sits behind a proxy you control.
	TrustProxy bool
	// Queue lane capacities, 1-4.
	MaxUploads      int
	MaxDownloads    int
	Version         string
	CompressionMode string // off, auto or force
	MaxStorageBytes int64
}

// CompressionMode defaults to auto only when COMPRESS wasn't supplied.
func CompressionMode(value string, wasSet bool) string {
	if !wasSet {
		return "auto"
	}
	if value == "auto" || value == "force" {
		return value
	}
	return "off"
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
