package httpx

import (
	"net/http"

	"transfer/internal/config"
)

type uploadPolicy struct {
	MaxFileBytes       int64 `json:"maxFileBytes"`
	ExpiryHours        []int `json:"expiryHours,omitempty"`
	DefaultExpiryHours int   `json:"defaultExpiryHours,omitempty"`
	ExpiryDays         []int `json:"expiryDays,omitempty"`
	DefaultExpiryDays  int   `json:"defaultExpiryDays,omitempty"`
}

func policyFor(c config.Config) uploadPolicy {
	if c.MaxFileBytes > 0 && len(c.ExpiryHours) > 0 && c.DefaultExpiryHours > 0 {
		return uploadPolicy{MaxFileBytes: c.MaxFileBytes, ExpiryHours: c.ExpiryHours, DefaultExpiryHours: c.DefaultExpiryHours}
	}
	return uploadPolicy{MaxFileBytes: 10 * 1024 * 1024 * 1024, ExpiryDays: []int{1, 3, 7}, DefaultExpiryDays: 7}
}

func (s *Server) handlePolicy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, policyFor(s.cfg))
}

func setExpiryUnit(info map[string]any, days, hours int) {
	if hours > 0 {
		info["expiryHours"] = hours
	} else {
		info["expiryDays"] = days
	}
}
