package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestFmtCtxFollowsHowTheCookbookNamesAWindow(t *testing.T) {
	for n, want := range map[int]string{0: "?", 131072: "128k", 262144: "256k", 150000: "150k", 204800: "200k", 40000: "40k", 8192: "8k"} {
		if got := fmtCtx(n); got != want {
			t.Errorf("fmtCtx(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestFmtTokensKeepsOneScale(t *testing.T) {
	for n, want := range map[int]string{0: "0", 842: "842", 1500: "2k", 575896: "576k", 46659689: "46.7M",
		999_499: "999k", 999_500: "1.0M", 999_999: "1.0M", 1_000_000: "1.0M"} {
		if got := fmtTokens(n); got != want {
			t.Errorf("fmtTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestWrapTextKeepsEveryLineWithinMaxColsAndLosesNoWord(t *testing.T) {
	text := strings.Repeat("behind Pace by 21 points: 22% would be left when it resets Tue 2026-12-08 10:59 → ", 6)
	got := wrapText("  pool task: ", "    ", text)
	lines := strings.Split(got, "\n")
	if len(lines) < 2 {
		t.Fatalf("a %d-column text was not wrapped:\n%s", utf8.RuneCountInString(text), got)
	}
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n > maxCols {
			t.Errorf("line %d has %d columns, want at most %d: %q", i, n, maxCols, l)
		}
		if i > 0 && !strings.HasPrefix(l, "    ") {
			t.Errorf("continuation line %d lost its indent: %q", i, l)
		}
	}
	if strings.Join(strings.Fields(got), " ") != "pool task: "+strings.Join(strings.Fields(text), " ") {
		t.Errorf("wrapping changed the words:\n%s", got)
	}
	if one := wrapText("a: ", "  ", "short"); one != "a: short" {
		t.Errorf("a short text = %q, want it on one line", one)
	}
	if long := strings.Repeat("x", 200); wrapText("", "  ", long) != long {
		t.Error("a word longer than a line must stay whole")
	}
}

func TestTruncateTimesReachesEveryTimeAndLeavesZeroOnesBe(t *testing.T) {
	at := time.Date(2026, 12, 8, 8, 0, 28, 387_000_000, time.UTC)
	m := control.MetricsReply{
		Now:    at,
		Sample: &telemetry.Sample{At: at},
		Speeds: map[string]telemetry.Speed{"r": {Last: at}},
		Plans:  []quota.PlanState{{Quota: &quota.QuotaState{Reading: &quota.Reading{RecordedAt: at}}}},
	}
	truncateTimes(&m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), ".387") || strings.Count(string(b), "2026-12-08T08:00:28Z") != 4 {
		t.Errorf("times not cut to whole seconds: %s", b)
	}
	if !m.Plans[0].Quota.Reading.ResetsAt.IsZero() || strings.Contains(string(b), "resets_at") {
		t.Errorf("a reading without a reset must not print one: %s", b)
	}
}

func TestFmtTimeIsLocalToTheMinuteAndDashForZero(t *testing.T) {
	at := time.Date(2026, 12, 10, 8, 51, 4, 0, time.Local)
	if got := fmtTime(at); got != "2026-12-10 08:51" {
		t.Errorf("fmtTime = %q", got)
	}
	if got := fmtReset(at); got != "Thu 2026-12-10 08:51" {
		t.Errorf("fmtReset = %q", got)
	}
	if fmtTime(time.Time{}) != "-" || fmtReset(time.Time{}) != "-" {
		t.Error("a zero time must print as -")
	}
	if got := fmtAgo(at.Add(5*time.Hour+52*time.Minute+47*time.Second), at); got != "5h52m ago" {
		t.Errorf("fmtAgo = %q", got)
	}
}
