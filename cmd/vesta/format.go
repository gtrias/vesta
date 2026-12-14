package main

import (
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/duration"
)

// How the commands write times, durations, shares and sizes, so one thing reads the same in every table:
//
//	time       2026-12-08 07:56      local, to the minute (fmtTime)
//	reset      Thu 2026-12-10 08:51  the same with its weekday, for when a window renews (fmtReset)
//	duration   47s, 20m11s, 5h52m    whole seconds, two units at most (internal/duration.Short)
//	share      36%                   a 0 to 1 fraction, no space before the sign (internal/units.Pct)
//	tokens     46.7M, 575k, 842      what a Harness sent or got (fmtTokens)
//	context    256k                  a window's size, as the Cookbook names it (fmtCtx)
//
// A line of prose longer than maxCols is wrapped onto indented lines (printWrapped), so no table or note passes it.

// maxCols is the widest line a command writes, in columns.
const maxCols = 119

// fmtTime is t in the reader's time zone to the minute; "-" for the zero time.
func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// fmtReset is fmtTime with the weekday, for the moment a quota window resets.
func fmtReset(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("Mon 2006-01-02 15:04")
}

// fmtAgo is how long before now t was: "2m ago".
func fmtAgo(now, t time.Time) string {
	return duration.Short(now.Sub(t)) + " ago"
}

// fmtTokens is a token count at the precision a reader needs: 842, 575k, 46.7M.
func fmtTokens(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 999_500: // from 999,500 the rounding below would say "1000k"
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1e6)
}

// fmtCtx is a context window in tokens as the Cookbook names it: a power-of-two size such as 262144 is "256k" (names
// count 1024), any other such as 150000 is "150k" (they count 1000). 0 is unknown.
func fmtCtx(n int) string {
	switch {
	case n <= 0:
		return "?"
	case n%1024 == 0:
		return fmt.Sprintf("%dk", n/1024)
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

// wrapText breaks text at spaces into lines of at most maxCols columns, the first led by first and the rest by indent,
// and returns them joined by newlines. A word longer than a line stays whole on a line of its own.
func wrapText(first, indent, text string) string {
	var b strings.Builder
	line, width := first, utf8.RuneCountInString(first)
	empty := true // line holds no word yet
	for _, w := range strings.Fields(text) {
		n := utf8.RuneCountInString(w)
		if !empty && width+1+n > maxCols {
			b.WriteString(line + "\n")
			line, width, empty = indent, utf8.RuneCountInString(indent), true
		}
		if !empty {
			line += " "
			width++
		}
		line += w
		width += n
		empty = false
	}
	return b.String() + line
}

// printWrapped writes wrapText's lines to out.
func printWrapped(out io.Writer, first, indent, text string) {
	fmt.Fprintln(out, wrapText(first, indent, text))
}

var timeType = reflect.TypeOf(time.Time{})

// truncateTimes cuts every time.Time in *v (a reply a command is about to print as JSON) to whole seconds, so a
// reading is not stamped with the nanosecond the daemon took it. It leaves zero times alone: their fields carry
// omitzero where a zero is possible.
func truncateTimes(v any) {
	walkTimes(reflect.ValueOf(v))
}

func walkTimes(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			walkTimes(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			walkTimes(v.Index(i))
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(v.MapIndex(k))
			walkTimes(e)
			v.SetMapIndex(k, e)
		}
	case reflect.Struct:
		if v.Type() == timeType {
			if v.CanSet() {
				v.Set(reflect.ValueOf(v.Interface().(time.Time).Truncate(time.Second)))
			}
			return
		}
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				walkTimes(v.Field(i))
			}
		}
	}
}
