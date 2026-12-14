package duration

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDurationJSON(t *testing.T) {
	var v struct {
		A Duration `json:"a"`
	}
	if err := json.Unmarshal([]byte(`{"a":"1h30m"}`), &v); err != nil || v.A.D() != 90*time.Minute {
		t.Fatalf("got %v, %v", v.A, err)
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) != `{"a":"1h30m0s"}` {
		t.Fatalf("marshalled %s, %v", b, err)
	}
	for _, bad := range []string{`{"a":90}`, `{"a":"soon"}`} {
		if err := json.Unmarshal([]byte(bad), &v); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}

func TestShortIsWholeSecondsAndTwoUnits(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:                                  "0s",
		400 * time.Millisecond:                        "0s",
		47*time.Second + 600*time.Millisecond:         "48s",
		20*time.Minute + 11*time.Second + 412e6:       "20m11s",
		5*time.Hour + 52*time.Minute + 47*time.Second: "5h52m",
		5 * time.Hour:                                 "5h",
		11 * time.Minute:                              "11m",
		48 * time.Hour:                                "2d",
		7*24*time.Hour + 3*time.Hour + time.Hour/2:    "7d3h",
	} {
		if got := Short(d); got != want {
			t.Errorf("Short(%v) = %q, want %q", d, got, want)
		}
	}
}
