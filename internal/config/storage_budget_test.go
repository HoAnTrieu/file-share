package config

import "testing"

func TestParseMaxStorageBytes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		bad  bool
	}{{"", 0, false}, {"0", 0, false}, {"123", 123, false}, {"-1", 0, true}, {"9223372036854775808", 0, true}, {"wat", 0, true}} {
		got, err := ParseMaxStorageBytes(tc.in)
		if (err != nil) != tc.bad || err == nil && got != tc.want {
			t.Errorf("ParseMaxStorageBytes(%q) = %d, %v", tc.in, got, err)
		}
	}
}
