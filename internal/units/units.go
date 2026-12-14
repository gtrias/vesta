// Package units writes sizes and shares as text, one way for every message, table and log line. Durations are
// internal/duration.Short.
package units

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// GiB is a gibibyte in bytes.
const GiB = 1 << 30

// MiB is a mebibyte in bytes.
const MiB = 1 << 20

// Num is n bytes as a count of GiB with one decimal and no unit: "31.3". For a line that names the unit once, as in
// "card 32.0, other processes 0.0 GiB".
func Num(n uint64) string { return strconv.FormatFloat(float64(n)/GiB, 'f', 1, 64) }

// Bytes is n bytes in GiB with one decimal: "31.3 GiB".
func Bytes(n uint64) string { return Num(n) + " GiB" }

// GiBs is g gibibytes with one decimal: "25.9 GiB". For a size the Cookbook states in GiB.
func GiBs(g float64) string { return fmt.Sprintf("%.1f GiB", g) }

// Size is n bytes in GiB from 1 GiB up, else in MiB, with one decimal: "21.0 GiB", "512.0 MiB". For a download's progress.
func Size(n uint64) string {
	if n >= GiB {
		return Bytes(n)
	}
	return strconv.FormatFloat(float64(n)/MiB, 'f', 1, 64) + " MiB"
}

// Trim is g gibibytes with one decimal at most and no unit: "16", "25.9".
func Trim(g float64) string {
	return strconv.FormatFloat(math.Round(g*10)/10, 'f', -1, 64)
}

// Pct is a fraction of 1 as a percentage with no space before the sign: 0.364 is "36%".
func Pct(f float64) string { return fmt.Sprintf("%.0f%%", f*100) }

// TrimBytes is n bytes as Trim writes GiB: "16", "25.9".
func TrimBytes(n uint64) string { return Trim(float64(n) / GiB) }

// ParseSize reads a size written as a number and a binary unit: "48GiB", "48 GB", "48G", "49152MiB" (K, M, G and T, each
// 1024 times the one before). A number alone is an error: it would not say whether it counts bytes or GiB.
func ParseSize(s string) (uint64, error) {
	t := strings.TrimSpace(s)
	i := strings.IndexFunc(t, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i <= 0 {
		return 0, fmt.Errorf("size %q: write a number and a unit, such as \"48GiB\"", s)
	}
	n, err := strconv.ParseFloat(t[:i], 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("size %q: %q is not a positive number", s, t[:i])
	}
	unit := strings.ToUpper(strings.TrimSpace(t[i:]))
	unit = strings.TrimSuffix(strings.TrimSuffix(unit, "B"), "I")
	mult := map[string]float64{"K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[unit]
	if mult == 0 {
		return 0, fmt.Errorf("size %q: unit %q is not K, M, G or T (KiB, MiB, GiB, TiB)", s, strings.TrimSpace(t[i:]))
	}
	return uint64(n * mult), nil
}
