package config

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
)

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
	MaxUploads         int
	MaxDownloads       int
	Version            string
	CompressionMode    string // off, auto or force
	MaxFileBytes       int64
	ExpiryHours        []int
	DefaultExpiryHours int
}

const AWSMaxFileBytes int64 = 6442450944

// LoadUploadPolicy opts into the hourly profile only with a complete configuration.
func (c *Config) LoadUploadPolicy() error {
	size, a := os.LookupEnv("MAX_FILE_BYTES")
	list, b := os.LookupEnv("EXPIRY_HOURS")
	def, d := os.LookupEnv("DEFAULT_EXPIRY_HOURS")
	if !a && !b && !d {
		return nil
	}
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil || n != AWSMaxFileBytes || c.ShortExpirySeconds != 0 {
		return errors.New("hourly policy requires MAX_FILE_BYTES=6442450944 and no testing expiry override")
	}
	var hours []int
	for _, item := range strings.Split(list, ",") {
		h, err := strconv.Atoi(item)
		if err != nil || !slices.Contains([]int{1, 3, 5, 6, 9, 12, 24, 48}, h) || slices.Contains(hours, h) {
			return errors.New("invalid or duplicate EXPIRY_HOURS selection")
		}
		hours = append(hours, h)
	}
	h, err := strconv.Atoi(def)
	if err != nil || !slices.Contains(hours, h) {
		return errors.New("DEFAULT_EXPIRY_HOURS must be in EXPIRY_HOURS")
	}
	c.MaxFileBytes, c.ExpiryHours, c.DefaultExpiryHours = n, hours, h
	return nil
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
