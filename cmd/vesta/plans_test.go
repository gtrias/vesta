package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/quota"
)

func TestPrintPlanSaysResetPassedInsteadOfANumber(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local)
	old := quota.Reading{Host: "alpaca", Used: 0.42, ResetsAt: now.Add(-6 * 24 * time.Hour), RecordedAt: now.Add(-7 * 24 * time.Hour)}
	live := quota.Reading{Host: "alpaca", Used: 0.42, ResetsAt: now.Add(24 * time.Hour), RecordedAt: now.Add(-time.Minute)}

	var b bytes.Buffer
	printPlan(&b, quota.PlanState{
		Name: "max", Provider: "anthropic", Kind: "subscription", Effect: quota.EffectNone, Why: "anthropic:7d renewed since its newest reading",
		Quota:   &quota.QuotaState{Limit: "anthropic:7d", Reading: &old, Stale: true},
		Ceiling: &quota.CeilingState{Limit: "anthropic:5h", Reading: &old, Stale: true},
	}, now)
	got := b.String()
	if n := strings.Count(got, "reset passed, reading ignored"); n != 2 {
		t.Errorf("want both windows to say the reset passed, got %d in:\n%s", n, got)
	}
	for _, bad := range []string{"42", "% used", "resets", "stale"} {
		if strings.Contains(got, bad) {
			t.Errorf("output has %q for a window that renewed:\n%s", bad, got)
		}
	}

	b.Reset()
	printPlan(&b, quota.PlanState{
		Name: "max", Provider: "anthropic", Kind: "subscription", Effect: quota.EffectNone, Why: "on Pace",
		Quota: &quota.QuotaState{Limit: "anthropic:7d", Reading: &live, Elapsed: 0.86, Pace: -44},
	}, now)
	if got := b.String(); !strings.Contains(got, " 42% used") || !strings.Contains(got, "resets ") || strings.Contains(got, "reset passed") {
		t.Errorf("a live window lost its number or reset:\n%s", got)
	}
}
