package main

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestPrintPoolLabelsItsColumnsAndShowsWindowsAsTheCookbookNamesThem(t *testing.T) {
	var out bytes.Buffer
	printPool(&out, control.PoolReport{Name: "auto", Members: []control.PoolMember{
		{Alias: "qwen", Host: "vicuna", Recipe: "r", Ctx: 150000, DecodeTPS: 59, Requests: map[string]int{"ready": 1168, "first": 10}, Loads: 55},
		{Alias: "inkling", Host: "alpaca", Recipe: "r", Ctx: 262144, Vision: true, Requests: map[string]int{"context": 3}},
		{Alias: "qwen4-3090", Host: "vicuna", Recipe: "r", Ctx: 262144, DecodeTPS: 67, CannotStart: "not installed"},
		{Alias: "qwen4-4060"},
		{Alias: "max:claude-opus-5-5", Plan: "max", Calls: 215, Tokens: 47_700_000, DurationMS: 1_232_000},
	}, Avoidable: map[string]int{"omp": 41, "pi": 1}, Advice: []string{"qwen4-3090 cannot start on vicuna: not installed"}})
	got := out.String()
	for _, want := range []string{
		"ALIAS", "READY  FIRST  CONTEXT  LOADS", "150k", "256k", "59 tok/s", "unmeasured", "cannot start (see advice)",
		"no Host", "plan max", "called by Harnesses: 215 calls, 47.7M tokens, 20m32s", "switches it would have avoided: 42 (omp 41, pi 1)",
		"  advice: qwen4-3090 cannot start",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("pool output lacks %q:\n%s", want, got)
		}
	}
	for _, l := range strings.Split(got, "\n") {
		if l != strings.TrimRight(l, " ") || utf8.RuneCountInString(l) > maxCols {
			t.Errorf("line %q has trailing blanks or passes %d columns", l, maxCols)
		}
	}
}

func TestPrintPoolShowsTheSignalsOfTheMembersThatHaveAnyAndEachRolesKeptShare(t *testing.T) {
	var out bytes.Buffer
	printPool(&out, control.PoolReport{Name: "default", Members: []control.PoolMember{
		{Alias: "max:claude-opus-5-5", Plan: "max", Signals: telemetry.Signals{Steps: 40, Overrides: 6, Cancels: 3, Retries: 2, Errors: 1}},
		{Alias: "inkling", Host: "alpaca", Recipe: "r", Requests: map[string]int{}},
	}, Kept: []control.RoleShare{
		{Harness: "omp", Role: "default", Steps: 60, Kept: 50, Share: 50.0 / 60},
		{Harness: "omp", Role: "plan"},
	}})
	got := out.String()
	for _, want := range []string{
		"MEMBER", "STEPS  OVERRIDES  CANCELS  RETRIES  ERRORS", "max:claude-opus-5-5     40          6        3        2       1",
		"kept, omp default: 83% of 60 steps in 7 days", "kept, omp plan: no steps in 7 days",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("pool output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "inkling") != 1 {
		t.Errorf("a member with no steps has a row in the signals table:\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if l != strings.TrimRight(l, " ") || utf8.RuneCountInString(l) > maxCols {
			t.Errorf("line %q has trailing blanks or passes %d columns", l, maxCols)
		}
	}
	out.Reset()
	printPool(&out, control.PoolReport{Name: "idle", Members: []control.PoolMember{{Alias: "inkling"}}})
	if !strings.Contains(out.String(), "no steps reported on its members") {
		t.Errorf("a Pool with no steps says so:\n%s", out.String())
	}
}
