package control

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseWindow reads a report window: whole days as "7d", or a Go duration such as "12h". It must be positive.
func ParseWindow(s string) (time.Duration, error) {
	var span time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, fmt.Errorf("since %q: want days as 7d or a duration as 12h", s)
		}
		span = time.Duration(n) * 24 * time.Hour
	} else {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("since %q: want days as 7d or a duration as 12h", s)
		}
		span = d
	}
	if span <= 0 {
		return 0, fmt.Errorf("since %q: want a positive window", s)
	}
	return span, nil
}
