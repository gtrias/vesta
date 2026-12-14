package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/exam/examtest"
)

// probeConfig points the config directory at a temp one, with the Exam Client's key when withKey.
func probeConfig(t *testing.T, withKey bool) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if withKey {
		keys := filepath.Join(dir, "vesta", "keys")
		if err := os.MkdirAll(keys, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(keys, "exam.key"), "vesta_examkey\n")
	}
}

func TestExamProbePassesAGoodModel(t *testing.T) {
	probeConfig(t, true)
	f := examtest.New(t, func(c exam.ProbeCase, _ int) examtest.Answer { return examtest.Good(c) })
	var out bytes.Buffer
	if err := runExam([]string{"probe", "--candidate", "qwen", "--url", f.URL}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "PASS: 20 of 20 turns right (100 %), 0 silent stops") {
		t.Errorf("output:\n%s", out.String())
	}
	if r := f.Requests(); len(r) != 20 || r[0].Auth != "Bearer vesta_examkey" || r[0].Model != "qwen" {
		t.Errorf("requests %+v", r)
	}
}

func TestExamProbeFailsABrokenModelAndSaysWhy(t *testing.T) {
	probeConfig(t, true)
	f := examtest.New(t, func(exam.ProbeCase, int) examtest.Answer { return examtest.Empty() })
	var out bytes.Buffer
	err := runExam([]string{"probe", "--candidate", "broken", "--url", f.URL}, &out)
	if err == nil || !strings.Contains(err.Error(), "the Probe failed: broken needs at least 90 % right turns and at most 0 silent stops") {
		t.Fatalf("error %v", err)
	}
	for _, want := range []string{"FAIL ", "silent: the turn ended with no text and no call", "FAIL: 0 of 1 turns right",
		"stopped after 1 of 20 turns: 1 silent stops"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if len(line) > 119 {
			t.Errorf("line over 119 columns: %q", line)
		}
	}
}

func TestExamProbeJSON(t *testing.T) {
	probeConfig(t, true)
	t.Cleanup(func() { jsonOut = false })
	jsonOut = true
	f := examtest.New(t, func(c exam.ProbeCase, _ int) examtest.Answer { return examtest.Good(c) })
	var out bytes.Buffer
	if err := runExam([]string{"probe", "--candidate", "qwen", "--url", f.URL}, &out); err != nil {
		t.Fatal(err)
	}
	var rep exam.ProbeReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.Pass || rep.Passed != 20 || len(rep.Results) != 20 {
		t.Fatalf("%v: %+v", err, rep)
	}
}

func TestExamProbeNeedsTheExamClient(t *testing.T) {
	probeConfig(t, false)
	err := runExam([]string{"probe", "--candidate", "qwen", "--url", "http://127.0.0.1:1/v1"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "next: vesta clients add exam --harness other") {
		t.Fatalf("error %v", err)
	}
	err = runExam([]string{"probe", "--url", "http://127.0.0.1:1/v1"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--candidate is required") {
		t.Fatalf("error %v", err)
	}
}
