package units

import "testing"

func TestText(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{Num(33_600_000_000), "31.3"},
		{Bytes(0), "0.0 GiB"},
		{Bytes(21 * GiB), "21.0 GiB"},
		{GiBs(25.94), "25.9 GiB"},
		{Size(512 * MiB), "512.0 MiB"},
		{Size(GiB + GiB/2), "1.5 GiB"},
		{Trim(16), "16"},
		{Trim(25.94), "25.9"},
		{TrimBytes(16 * GiB), "16"},
		{Pct(0.364), "36%"},
		{Pct(1), "100%"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}
