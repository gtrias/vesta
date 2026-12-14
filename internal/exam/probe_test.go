package exam_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/exam/examtest"
)

func probe(t *testing.T, f *examtest.Fake) (exam.ProbeReport, error) {
	t.Helper()
	return exam.Prober{BaseURL: f.URL, Key: "vesta_k", Model: "m", Timeout: 5 * time.Second}.Run(context.Background(), exam.ProbeCases())
}

func TestAGoodModelPassesAllTwentyTurns(t *testing.T) {
	f := examtest.New(t, func(c exam.ProbeCase, _ int) examtest.Answer { return examtest.Good(c) })
	rep, err := probe(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Pass || rep.Total != 20 || rep.Ran != 20 || rep.Passed != 20 || rep.Silent != 0 || rep.Accuracy != 1 {
		for _, r := range rep.Results {
			if r.Outcome != exam.OutcomePass {
				t.Errorf("%s: %s: %s", r.Case, r.Outcome, r.Detail)
			}
		}
		t.Fatalf("report %+v", rep)
	}
	for _, s := range f.Requests() {
		if s.Auth != "Bearer vesta_k" || s.Model != "m" || s.Tools != len(exam.ProbeTools) || s.Case == "" {
			t.Fatalf("request %+v", s)
		}
	}
}

// A broken chat template makes a model write its calls as text: the Probe ends after the third wrong turn, which puts
// accuracy out of reach, and runs no more of the script.
func TestACallWrittenAsTextEndsTheProbeEarly(t *testing.T) {
	f := examtest.New(t, func(exam.ProbeCase, int) examtest.Answer {
		return examtest.Text(`<tool_call>{"name": "read", "arguments": {"path": "a"}}</tool_call>`)
	})
	rep, err := probe(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass || rep.Ran != 3 || rep.Stopped == "" || rep.Results[0].Outcome != exam.OutcomeProse ||
		!strings.Contains(rep.Results[0].Detail, "written as text") {
		t.Fatalf("report %+v", rep)
	}
	if n := len(f.Requests()); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

func TestOneSilentStopFailsTheProbeAtOnce(t *testing.T) {
	f := examtest.New(t, func(c exam.ProbeCase, n int) examtest.Answer {
		if n == 4 {
			return examtest.Empty()
		}
		return examtest.Good(c)
	})
	rep, err := probe(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass || rep.Silent != 1 || rep.Ran != 5 || !strings.Contains(rep.Stopped, "silent") {
		t.Fatalf("report %+v", rep)
	}
}

// 18 of 20 is exactly the floor; with a third wrong turn it is out of reach and the Probe stops there.
func TestTheAccuracyFloorIsNinetyPercent(t *testing.T) {
	broken := []string{"read a file", "run the tests", "search for a symbol"}
	for _, c := range []struct {
		wrong int
		pass  bool
		ran   int
	}{{0, true, 20}, {2, true, 20}, {3, false, 3}} {
		f := examtest.New(t, func(k exam.ProbeCase, _ int) examtest.Answer {
			if slices.Contains(broken[:c.wrong], k.Name) {
				return examtest.ToolCall("todo", map[string]string{"op": "add", "text": "x"})
			}
			return examtest.Good(k)
		})
		rep, err := probe(t, f)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Pass != c.pass || rep.Ran != c.ran || rep.Passed != c.ran-c.wrong {
			t.Errorf("%d wrong: report %+v", c.wrong, rep)
		}
	}
}

func TestRefusedAnswersEndTheProbeWithAnError(t *testing.T) {
	for status, want := range map[int]string{401: "401", 404: "404", 409: "409", 503: "503"} {
		f := examtest.New(t, func(exam.ProbeCase, int) examtest.Answer {
			return examtest.Answer{Status: status, Body: `{"error":{"message":"nope"}}`}
		})
		_, err := probe(t, f)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "nope") {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

// An engine that fails the request (a template that crashes it) is a wrong turn, not an error of the Probe.
func TestAnEngineErrorIsAWrongTurn(t *testing.T) {
	f := examtest.New(t, func(exam.ProbeCase, int) examtest.Answer {
		return examtest.Answer{Status: http.StatusInternalServerError, Body: `{"error":{"message":"template exploded"}}`}
	})
	rep, err := probe(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass || rep.Results[0].Outcome != exam.OutcomeError || !strings.Contains(rep.Results[0].Detail, "template exploded") {
		t.Fatalf("report %+v", rep)
	}
}

func TestASlowAnswerIsAWrongTurn(t *testing.T) {
	f := examtest.New(t, func(c exam.ProbeCase, _ int) examtest.Answer {
		time.Sleep(300 * time.Millisecond)
		return examtest.Good(c)
	})
	rep, err := exam.Prober{BaseURL: f.URL, Key: "k", Model: "m", Timeout: 50 * time.Millisecond}.Run(context.Background(), exam.ProbeCases())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pass || rep.Results[0].Outcome != exam.OutcomeError || !strings.Contains(rep.Results[0].Detail, "no answer in") {
		t.Fatalf("report %+v", rep)
	}
}

func TestCancellingStopsTheProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := examtest.New(t, func(c exam.ProbeCase, _ int) examtest.Answer {
		cancel()
		return examtest.Good(c)
	})
	_, err := exam.Prober{BaseURL: f.URL, Key: "k", Model: "m"}.Run(ctx, exam.ProbeCases())
	if err == nil {
		t.Fatal("no error after cancel")
	}
}
