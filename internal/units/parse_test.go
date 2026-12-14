package units

import "testing"

func TestParseSize(t *testing.T) {
	for in, want := range map[string]uint64{"48GiB": 48 * GiB, "48 GB": 48 * GiB, "48g": 48 * GiB, "49152MiB": 48 * GiB, "1.5G": 3 * GiB / 2, "1T": 1 << 40} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "48", "GiB", "-4G", "4 parsecs", "0G"} {
		if _, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) succeeded", in)
		}
	}
}
