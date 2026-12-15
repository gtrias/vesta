package main

import "testing"

func TestPlural(t *testing.T) {
	for n, want := range map[int]string{0: "0 errors", 1: "1 error", 2: "2 errors"} {
		if got := plural(n, "error"); got != want {
			t.Errorf("plural(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestTallySummaryAndFailure(t *testing.T) {
	var tl tally
	for _, l := range []string{"ok", "ok", "warn", "error", "error", "other"} {
		tl.add(l)
	}
	if got := tl.summary(); got != "2 ok, 1 warn, 2 error" {
		t.Errorf("summary = %q", got)
	}
	if err := tl.failure("clients check"); err == nil || err.Error() != "clients check: 2 errors" {
		t.Errorf("failure = %v", err)
	}
	// doctor and host check call an error a blocking finding, as their summary does.
	if err := tl.failure("host check"); err == nil || err.Error() != "host check: 2 blocking" {
		t.Errorf("host check failure = %v", err)
	}
	if err := (tally{ok: 3, warn: 1}).failure("x"); err != nil {
		t.Errorf("failure without errors = %v", err)
	}
}
