package roles

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		s    Shape
		want Class
	}{
		{Shape{Tools: true, Tokens: 10}, ToolShort},
		{Shape{Tools: true, Tokens: ShortTokens - 1}, ToolShort},
		{Shape{Tools: true, Tokens: ShortTokens}, ToolLong},
		{Shape{Tokens: 10}, ReplyShort},
		{Shape{Tokens: ShortTokens}, ReplyLong},
	} {
		if got := Classify(c.s); got != c.want {
			t.Errorf("Classify(%+v) = %s, want %s", c.s, got, c.want)
		}
	}
}

// aud is a member's evidence: an Audition with n judged pairs in group, of which won are wins or ties.
func aud(group string, n, won int) MemberEvidence {
	return MemberEvidence{Auditions: []audition.Body{{Groups: map[string]audition.Tally{group: {N: n, Win: won, Loss: n - won}}}}}
}

func TestStepKeepsOnlyWhatTheEvidenceDoesNotRuleOut(t *testing.T) {
	members := []string{"a", "b", "c"}
	ev := map[string]MemberEvidence{
		"a": aud("tool-short", 10, 3), // unfit: 30 % < 70 %
		"b": aud("tool-short", 10, 7), // fit: 70 %
		// c: no evidence
	}
	sh := Shape{Tools: true, Tokens: 10}
	pool := cookbook.Pool{Strategies: []string{"step"}}
	keep, d := Step(pool, members, ev, sh)
	if !slices.Equal(keep, []bool{false, true, true}) || !slices.Equal(d.Dropped, []string{"a"}) || d.Class != ToolShort {
		t.Fatalf("keep %v decision %+v", keep, d)
	}
	pool.Unknown = cookbook.UnknownDrop
	if keep, _ = Step(pool, members, ev, sh); !slices.Equal(keep, []bool{false, true, false}) {
		t.Fatalf("unknown drop: keep %v, want only b", keep)
	}
}

func TestStepNeedsMinVerdictsBeforeAnAuditionCounts(t *testing.T) {
	ev := map[string]MemberEvidence{"a": aud("tool-short", 4, 0)} // loses all 4 pairs, but 5 are needed
	pool := cookbook.Pool{Strategies: []string{"step"}}
	if keep, _ := Step(pool, []string{"a", "b"}, ev, Shape{Tools: true}); !slices.Equal(keep, []bool{true, true}) {
		t.Fatalf("4 pairs under the default 5: keep %v, want both", keep)
	}
	pool.MinVerdicts = 4
	if keep, _ := Step(pool, []string{"a", "b"}, ev, Shape{Tools: true}); !slices.Equal(keep, []bool{false, true}) {
		t.Fatalf("min_verdicts 4: keep %v, want only b", keep)
	}
}

func TestStepNeverLeavesAPoolEmptyAndShadowDropsNothing(t *testing.T) {
	ev := map[string]MemberEvidence{"a": aud("tool-short", 10, 0), "b": aud("tool-short", 10, 0)}
	sh := Shape{Tools: true}
	keep, d := Step(cookbook.Pool{Strategies: []string{"step"}}, []string{"a", "b"}, ev, sh)
	if !slices.Equal(keep, []bool{true, true}) || !d.NoneFit || len(d.Dropped) != 0 {
		t.Fatalf("every member unfit: keep %v decision %+v, want both kept with NoneFit", keep, d)
	}
	ev["b"] = aud("tool-short", 10, 9)
	keep, d = Step(cookbook.Pool{Strategies: []string{"step?"}}, []string{"a", "b"}, ev, sh)
	if !slices.Equal(keep, []bool{true, true}) || !slices.Equal(d.Dropped, []string{"a"}) || !d.Shadow {
		t.Fatalf("shadow: keep %v decision %+v, want both kept and a reported", keep, d)
	}
}

func TestAPassingExamMakesAMemberFitForEveryClass(t *testing.T) {
	ev := MemberEvidence{Exam: true, ExamWhy: "passed", Auditions: aud("tool-short", 10, 0).Auditions}
	for _, c := range Classes {
		if f, _ := ev.Of(c, 5); f != Fit {
			t.Errorf("%s: %v, want fit", c, f)
		}
	}
}

func TestStepEvidenceReadsSavedAuditionsAndSkipsStaleOnes(t *testing.T) {
	cat := &cookbook.Catalog{Pools: cookbooktest.Pools(map[string][]string{"default": {"a", "b"}}),
		Roles: map[string]map[string]string{"omp": {"default": "default"}}}
	dir := t.TempDir()
	write := func(cand string, stale bool) {
		b := audition.Body{Role: "default", Candidate: cand, Groups: map[string]audition.Tally{"tool-long": {N: 8, Win: 1, Loss: 7}}, Stale: stale}
		raw, _ := b.File()
		path := filepath.Join(dir, filepath.FromSlash(b.Path()))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("vesta/a", false)
	write("vesta/b", true)
	ev := StepEvidence(cat, dir, "default")
	if f, _ := ev["a"].Of(ToolLong, 5); f != Unfit {
		t.Errorf("a: %v, want unfit", f)
	}
	if f, _ := ev["b"].Of(ToolLong, 5); f != Unknown {
		t.Errorf("b has a stale Audition: %v, want unknown", f)
	}
}

func TestStepOrderPutsTheMemberFitForMostClassesFirst(t *testing.T) {
	pool := cookbook.Pool{Members: []cookbook.PoolMember{{Alias: "a"}, {Alias: "b"}}}
	ev := map[string]MemberEvidence{"a": aud("tool-short", 10, 1), "b": aud("tool-short", 10, 9)}
	order, line := StepOrder(pool, "p", ev)
	if !slices.Equal(order, []string{"b", "a"}) || line == "" {
		t.Fatalf("order %v line %q", order, line)
	}
	if order, line = StepOrder(pool, "p", nil); !slices.Equal(order, []string{"a", "b"}) || line != "" {
		t.Fatalf("no evidence: order %v line %q, want the Pool's own and no advice", order, line)
	}
}
