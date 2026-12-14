package audition

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeOmp puts an `omp` script on PATH that records its arguments and the attached transcript, then answers by model:
// fail/* reports an error, hang/* never answers, anything else answers with text and a tool call.
func fakeOmp(t *testing.T) (capture string) {
	t.Helper()
	dir := t.TempDir()
	capture = filepath.Join(dir, "capture")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$CAPTURE.args"
for a in "$@"; do case "$a" in @*) cat "${a#@}" > "$CAPTURE.transcript";; esac; done
case "$*" in
*hang/model*) exec sleep 5;;
*fail/model*)
  echo '{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"quota exceeded","content":[]}}'
  echo "noise on stderr" >&2
  exit 1;;
esac
echo '{"type":"message_update","message":{"role":"assistant","content":[{"type":"text","text":"par"}]}}'
echo '{"type":"message_end","message":{"role":"user","content":"x"}}'
echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":" Let me look. "},{"type":"toolCall","name":"read","arguments":{"path":"a.go"}}],"usage":{"input":7,"output":90,"cacheRead":0,"cacheWrite":5000,"cost":{"input":0.01,"output":0.2,"cacheRead":0,"cacheWrite":0.04,"total":0.25}},"duration":1500,"ttft":300}}'
`
	if err := os.WriteFile(filepath.Join(dir, "omp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CAPTURE", capture)
	return capture
}

func TestAskParsesTheLastAssistantMessage(t *testing.T) {
	capture := fakeOmp(t)
	x := Sample{ID: "abc", Transcript: "## User\nhi", Tools: "read, bash", Thinking: "high"}
	a, err := Runner{}.Ask(context.Background(), "anthropic/claude-sonnet-5-5", x)
	if err != nil {
		t.Fatal(err)
	}
	want := Answer{Model: "anthropic/claude-sonnet-5-5", Text: "Let me look.\n\n" + `<tool_call name="read">{"path": "a.go"}</tool_call>`,
		CostUSD: 0.25, Usage: use(7, 90, 0, 5000, 0.01, 0.2, 0, 0.04), DurationMS: 1500, TTFTMS: 300}
	if a != want {
		t.Fatalf("answer = %+v, want %+v", a, want)
	}
	if b, _ := os.ReadFile(capture + ".transcript"); string(b) != "## User\nhi" {
		t.Fatalf("omp read the transcript %q", b)
	}
	b, _ := os.ReadFile(capture + ".args")
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, flag := range []string{"-p", "--no-tools", "--no-session", "--no-extensions", "--no-skills", "--no-rules",
		"--no-context-files", "--no-title", "--no-lsp"} {
		if !contains(args, flag) {
			t.Errorf("omp was not given %s: %v", flag, args)
		}
	}
	if i := indexOf(args, "--model"); i < 0 || args[i+1] != "anthropic/claude-sonnet-5-5" {
		t.Errorf("omp was not given the model: %v", args)
	}
	if i := indexOf(args, "--thinking"); i < 0 || args[i+1] != "high" {
		t.Errorf("omp was not given the thinking level: %v", args)
	}
	if i := indexOf(args, "--mode"); i < 0 || args[i+1] != "json" {
		t.Errorf("omp was not asked for json: %v", args)
	}
	if !strings.Contains(string(b), "(among them: read, bash)") || !strings.Contains(string(b), `<tool_call name="TOOL">{JSON arguments}</tool_call>`) {
		t.Errorf("the system prompt is not the prototype's:\n%s", b)
	}
}

func TestAskReportsAnErrorAndNoAnswer(t *testing.T) {
	fakeOmp(t)
	_, err := Runner{}.Ask(context.Background(), "fail/model", Sample{ID: "abc", Transcript: "t"})
	if err == nil || err.Error() != "quota exceeded" {
		t.Fatalf("err = %v, want omp's error message", err)
	}
}

func TestAskTimesOut(t *testing.T) {
	fakeOmp(t)
	started := time.Now()
	_, err := Runner{Timeout: 200 * time.Millisecond}.Ask(context.Background(), "hang/model", Sample{ID: "abc", Transcript: "t"})
	if err == nil || !strings.Contains(err.Error(), "timeout") || time.Since(started) > 3*time.Second {
		t.Fatalf("err = %v after %v, want a timeout that does not wait for omp", err, time.Since(started))
	}
}

func TestTodoLeavesOutWhatTheCandidateAnswered(t *testing.T) {
	store := &Store{Dir: t.TempDir()}
	for _, x := range []Sample{{ID: "00000000aa", Role: RoleDefault}, {ID: "00000000bb", Role: RoleDefault}, {ID: "00000000cc", Role: RoleTask}} {
		if err := store.PutSample(x); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PutAnswer("00000000aa", Answer{Model: "p/m"}); err != nil {
		t.Fatal(err)
	}
	todo, total, err := store.Todo(RoleDefault, "p/m")
	if err != nil || len(todo) != 1 || todo[0].ID != "00000000bb" || total != 2 {
		t.Fatalf("todo = %+v, %v; want b only", todo, err)
	}
	if other, _, _ := store.Todo(RoleDefault, "p/other"); len(other) != 2 {
		t.Fatalf("another candidate has %d to answer, want 2", len(other))
	}
}

func contains(xs []string, s string) bool { return indexOf(xs, s) >= 0 }

func indexOf(xs []string, s string) int {
	for i, x := range xs {
		if x == s {
			return i
		}
	}
	return -1
}
