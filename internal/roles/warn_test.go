package roles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
)

var warnNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func saveAudition(t *testing.T, dir, role, slug, body string) {
	t.Helper()
	p := filepath.Join(dir, "vesta", "auditions", role, slug+".json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// warnCatalog is rolesCatalog with a quota and a ceiling on Plan max, and Pool default's members opus (the
// reference), sonnet and the Alias inkling.
func warnCatalog(t *testing.T) *cookbook.Catalog {
	t.Helper()
	c := rolesCatalog(t)
	p := c.Plans["max"]
	p.Quota = &cookbook.Quota{Limit: "anthropic:7d", Days: 7}
	p.Ceiling = &cookbook.Ceiling{Limit: "anthropic:5h"}
	c.Plans["max"] = p
	return c
}

func allOmp() Omp {
	return Omp{
		Present: true,
		Models: quota.Models{
			"anthropic":    {"opus": true, "sonnet": true},
			"openai-codex": {"gpt": true},
		},
		Readings: []quota.Reading{
			{Provider: "anthropic", Limit: "anthropic:7d", RecordedAt: warnNow},
			{Provider: "anthropic", Limit: "anthropic:5h", RecordedAt: warnNow},
		},
	}
}

func TestWarningsNoneWhenEverythingResolves(t *testing.T) {
	dir := t.TempDir()
	saveAudition(t, dir, "default", "anthropic_sonnet", `{"reference":"anthropic/opus","stale":false}`)
	saveAudition(t, dir, "default", "vesta_inkling", `{"reference":"anthropic/sonnet","stale":false}`)
	if got := Warnings(warnCatalog(t), allOmp(), nil, dir, warnNow); len(got) != 0 {
		t.Fatalf("warnings = %q, want none", got)
	}
}

func TestWarningsNothingWithoutOmp(t *testing.T) {
	if got := Warnings(warnCatalog(t), Omp{}, nil, t.TempDir(), warnNow); got != nil {
		t.Fatalf("warnings = %q on a Host without omp, want none", got)
	}
}

// A limit omp stopped polling keeps its newest reading, so a ceiling would read "not full" for ever: the warning names
// every limit whose newest reading is older than its window, by its days (quota) or the hours its id ends in (ceiling).
func TestWarningsStaleLimitSource(t *testing.T) {
	cases := map[string]struct {
		ceiling, quota time.Duration // age of each newest reading
		want, not      []string
	}{
		"ceiling older than 5 h": {6 * time.Hour, time.Hour,
			[]string{`plan "max": ceiling limit anthropic:5h: omp's newest reading is 6h old, over its 5h window`}, []string{"quota limit"}},
		"exactly its window is not stale": {5 * time.Hour, 7 * 24 * time.Hour, nil, []string{"old, over"}},
		"quota older than its 7 days": {time.Hour, 7*24*time.Hour + time.Minute,
			[]string{`plan "max": quota limit anthropic:7d: omp's newest reading is 7d old, over its 7d window`}, []string{"ceiling limit"}},
	}
	for name, c := range cases {
		omp := allOmp()
		omp.Readings = []quota.Reading{
			{Provider: "anthropic", Limit: "anthropic:5h", RecordedAt: warnNow.Add(-c.ceiling)},
			{Provider: "anthropic", Limit: "anthropic:7d", RecordedAt: warnNow.Add(-c.quota)},
		}
		dir := t.TempDir()
		saveAudition(t, dir, "default", "anthropic_sonnet", `{"reference":"anthropic/opus"}`)
		saveAudition(t, dir, "default", "vesta_inkling", `{"reference":"anthropic/opus"}`)
		got := strings.Join(Warnings(warnCatalog(t), omp, nil, dir, warnNow), "\n")
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: warnings lack %q:\n%s", name, want, got)
			}
		}
		for _, not := range c.not {
			if strings.Contains(got, not) {
				t.Errorf("%s: warnings hold %q:\n%s", name, not, got)
			}
		}
	}
}

func TestLimitWindow(t *testing.T) {
	for id, want := range map[string]time.Duration{
		"anthropic:5h": 5 * time.Hour, "rolling-5h": 5 * time.Hour, "zai:credits:1w": 7 * 24 * time.Hour,
		"anthropic:7d:fable": 0, "openai-codex:primary": 0, "monthly": 0, "": 0,
	} {
		if got := limitWindow(id); got != want {
			t.Errorf("limitWindow(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestWarningsReferencesOmpCannotResolve(t *testing.T) {
	omp := allOmp()
	omp.Models = quota.Models{"anthropic": {"opus": true}} // no sonnet, and no openai-codex at all
	omp.Readings = []quota.Reading{{Provider: "anthropic", Limit: "anthropic:5h", RecordedAt: warnNow},
		{Provider: "openai-codex", Limit: "anthropic:7d", RecordedAt: warnNow}}
	dir := t.TempDir()
	saveAudition(t, dir, "default", "anthropic_sonnet", `{"reference":"anthropic/opus"}`)
	saveAudition(t, dir, "default", "vesta_inkling", `{"reference":"anthropic/opus"}`)
	got := strings.Join(Warnings(warnCatalog(t), omp, nil, dir, warnNow), "\n")
	for _, want := range []string{
		`plan "max": model anthropic/sonnet is not in omp's model cache`,
		`plan "codex-plus": provider "openai-codex" is not in omp's model cache`,
		`plan "max": quota limit anthropic:7d has no reading`, // another Provider's reading of that id does not count
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings lack %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"anthropic/opus is not", "ceiling limit", "Audition"} {
		if strings.Contains(got, not) {
			t.Errorf("warnings hold %q:\n%s", not, got)
		}
	}
}

func TestWarningsCheckOnlyWhatOmpHolds(t *testing.T) {
	c := warnCatalog(t)
	p := c.Plans["max"]
	p.Harnesses = []string{"claude-code"} // omp does not hold it, so omp resolves none of its models
	c.Plans["max"] = p
	omp := allOmp()
	omp.Models = quota.Models{}
	got := strings.Join(Warnings(c, omp, nil, t.TempDir(), warnNow), "\n")
	if strings.Contains(got, `plan "max": model`) || strings.Contains(got, `plan "max": provider`) {
		t.Errorf("warnings name the model cache for a Plan omp does not hold:\n%s", got)
	}
}

func TestWarningsNoReadingsNoLimitWarnings(t *testing.T) {
	omp := allOmp()
	omp.Readings = nil
	if got := strings.Join(Warnings(warnCatalog(t), omp, nil, t.TempDir(), warnNow), "\n"); strings.Contains(got, "limit") {
		t.Errorf("an empty usage_history warns about limits:\n%s", got)
	}
}

func TestWarningsAuditionCoverage(t *testing.T) {
	dir := t.TempDir()
	// sonnet's Audition says stale; inkling's has no file.
	saveAudition(t, dir, "default", "anthropic_sonnet", `{"reference":"anthropic/opus","stale":true}`)
	got := strings.Join(Warnings(warnCatalog(t), allOmp(), nil, dir, warnNow), "\n")
	for _, want := range []string{
		`pool "default" member max:sonnet (omp Role default): its saved Audition vesta/auditions/default/anthropic_sonnet.json is stale`,
		`pool "default" member inkling (omp Role default): no saved Audition (vesta/auditions/default/vesta_inkling.json)`,
		"vesta audition run --role default --candidate vesta/inkling",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "max:opus") {
		t.Errorf("the Pool's first member, the reference, needs no Audition:\n%s", got)
	}

	// A fresh summary against a reference the Role no longer uses or may use is stale too.
	saveAudition(t, dir, "default", "anthropic_sonnet", `{"reference":"anthropic/gone","stale":false}`)
	got = strings.Join(Warnings(warnCatalog(t), allOmp(), nil, dir, warnNow), "\n")
	if !strings.Contains(got, "its reference anthropic/gone is no longer a model the Role uses or may use") {
		t.Errorf("a summary against a gone reference is not stale:\n%s", got)
	}
	// ...unless the Role uses that model now, which also exempts it as a candidate.
	got = strings.Join(Warnings(warnCatalog(t), allOmp(), map[string]map[string]string{"omp": {"default": "anthropic/gone"}}, dir, warnNow), "\n")
	if strings.Contains(got, "anthropic_sonnet") {
		t.Errorf("a summary against the model the Role uses now is stale:\n%s", got)
	}
	got = strings.Join(Warnings(warnCatalog(t), allOmp(), map[string]map[string]string{"omp": {"default": "anthropic/sonnet"}}, dir, warnNow), "\n")
	if strings.Contains(got, "member max:sonnet") {
		t.Errorf("the model the Role uses now is its reference and needs no Audition:\n%s", got)
	}

	saveAudition(t, dir, "default", "anthropic_sonnet", `{not json`)
	got = strings.Join(Warnings(warnCatalog(t), allOmp(), nil, dir, warnNow), "\n")
	if !strings.Contains(got, "anthropic_sonnet.json cannot be read") {
		t.Errorf("an unreadable summary is not reported:\n%s", got)
	}
}
