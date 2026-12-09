package portcfg

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultPortIs8080(t *testing.T) {
	if DefaultPort != 8080 {
		t.Fatalf("DefaultPort=%d, want 8080", DefaultPort)
	}
}

func TestValidate(t *testing.T) {
	for _, p := range []int{1024, 18080, 65535} {
		if err := Validate(p); err != nil {
			t.Fatalf("%d should be valid: %v", p, err)
		}
	}
	for _, p := range []int{0, 80, 1023, 65536, -1} {
		if err := Validate(p); !errors.Is(err, ErrInvalidPort) {
			t.Fatalf("%d should be invalid, got %v", p, err)
		}
	}
}

func TestSaveLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := Save(path, 18080); err != nil {
		t.Fatal(err)
	}
	got, ok := Load(path)
	if !ok || got != 18080 {
		t.Fatalf("Load=%d,%v want 18080,true", got, ok)
	}
}

func TestLoadMissingOrInvalid(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Load(filepath.Join(dir, FileName)); ok {
		t.Fatal("missing file should not load")
	}
	path := filepath.Join(dir, FileName)
	os.WriteFile(path, []byte("nope\n"), 0644)
	if _, ok := Load(path); ok {
		t.Fatal("invalid file should not load")
	}
	os.WriteFile(path, []byte("70000\n"), 0644)
	if _, ok := Load(path); ok {
		t.Fatal("out-of-range port should not load")
	}
}

func TestPathNextToExe(t *testing.T) {
	got := PathNextToExe(filepath.Join("C:", "apps", "transfer.exe"))
	want := filepath.Join("C:", "apps", FileName)
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
