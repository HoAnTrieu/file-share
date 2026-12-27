package config

import "testing"

func TestCompressionMode(t *testing.T) {
	if CompressionMode("", false) != "auto" {
		t.Fatal("unset must default to auto")
	}
	for value, want := range map[string]string{"auto": "auto", "force": "force", "off": "off", "": "off", "unknown": "off"} {
		if got := CompressionMode(value, true); got != want {
			t.Errorf("%q: got %q want %q", value, got, want)
		}
	}
}

func TestEnvInt(t *testing.T) {
	if got := EnvInt("MAX_UPLOADS", 1, 1, 4); got != 1 {
		t.Fatalf("missing: %d", got)
	}
	t.Setenv("MAX_UPLOADS", "2")
	if got := EnvInt("MAX_UPLOADS", 1, 1, 4); got != 2 {
		t.Fatalf("valid: %d", got)
	}
	t.Setenv("MAX_UPLOADS", "5")
	if got := EnvInt("MAX_UPLOADS", 1, 1, 4); got != 1 {
		t.Fatalf("out of range: %d", got)
	}
	t.Setenv("MAX_UPLOADS", "abc")
	if got := EnvInt("MAX_UPLOADS", 1, 1, 4); got != 1 {
		t.Fatalf("invalid: %d", got)
	}
}
