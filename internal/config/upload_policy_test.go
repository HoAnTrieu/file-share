package config

import "testing"

func TestUploadPolicy(t *testing.T) {
	for _, tc := range []struct {
		size, hours, def string
		ok               bool
	}{
		{"6442450944", "1,3,5,6,9,12,24,48", "5", true},
		{"6442450945", "1,5", "5", false},
		{"6442450944", "1,3", "5", false},
		{"6442450944", "1,5,5", "5", false},
		{"6442450944", "1,5,49", "5", false},
		{"18446744073709551616", "1,5", "5", false},
		{"6442450944", "", "", false},
	} {
		t.Setenv("MAX_FILE_BYTES", tc.size)
		t.Setenv("EXPIRY_HOURS", tc.hours)
		t.Setenv("DEFAULT_EXPIRY_HOURS", tc.def)
		var c Config
		if err := c.LoadUploadPolicy(); (err == nil) != tc.ok {
			t.Errorf("%v: %v", tc, err)
		}
		if tc.ok && (c.MaxFileBytes != 6442450944 || c.DefaultExpiryHours != 5 || len(c.ExpiryHours) != 8) {
			t.Fatal(c)
		}
	}
}
