package portcfg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	DefaultPort = 8080
	MinPort     = 1024
	MaxPort     = 65535
	FileName    = "transfer.port"
)

var ErrInvalidPort = errors.New("port must be between 1024 and 65535")

func Validate(port int) error {
	if port < MinPort || port > MaxPort {
		return fmt.Errorf("%w: %d", ErrInvalidPort, port)
	}
	return nil
}

// PathNextToExe returns the config path next to the executable.
func PathNextToExe(exe string) string {
	return filepath.Join(filepath.Dir(exe), FileName)
}

// Load returns a saved port, or false when the file is missing/invalid.
func Load(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || Validate(n) != nil {
		return 0, false
	}
	return n, true
}

func Save(path string, port int) error {
	if err := Validate(port); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(port)+"\n"), 0644)
}
