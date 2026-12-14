// Package duration is a time.Duration that reads from and writes to JSON as a Go duration string ("90s", "15m").
package duration

import (
	"encoding/json"
	"fmt"
	"time"
)

// Duration is a time.Duration that JSON holds as a string time.ParseDuration reads.
type Duration time.Duration

// D is d as a time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// MarshalJSON writes d as a duration string.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// UnmarshalJSON reads a duration string; anything else, a bare number included, is an error.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a duration is a string such as \"90s\" or \"15m\", not %s", b)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("%q is not a duration such as \"90s\" or \"15m\"", s)
	}
	*d = Duration(v)
	return nil
}

// Or is d, or def when d is nil.
func (d *Duration) Or(def time.Duration) time.Duration {
	if d == nil {
		return def
	}
	return d.D()
}

// Short writes d for a reader at the precision it needs, to whole seconds: "47s", "20m11s", "5h52m", and a unit that would be zero is left off ("11m", "5h"); a day or
// more adds the days ("2d4h"). The one format for ages, elapsed times and windows; a negative d is 0s.
func Short(d time.Duration) string {
	s := int64(max(d, 0).Round(time.Second) / time.Second)
	days, hours, mins, secs := s/86400, s/3600%24, s/60%60, s%60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case days > 0:
		return fmt.Sprintf("%dd", days)
	case s >= 3600 && mins > 0:
		return fmt.Sprintf("%dh%dm", hours, mins)
	case s >= 3600:
		return fmt.Sprintf("%dh", hours)
	case s >= 60 && secs > 0:
		return fmt.Sprintf("%dm%ds", mins, secs)
	case s >= 60:
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%ds", secs)
}
