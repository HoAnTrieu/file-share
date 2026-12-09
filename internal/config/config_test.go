package config

import "testing"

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
