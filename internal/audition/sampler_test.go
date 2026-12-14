package audition

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const opus = "anthropic/claude-opus-5-5"

// sessionFile writes entries as the JSONL of an omp session, one JSON document per line.
func sessionFile(t *testing.T, path string, entries ...map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(b)
		sb.WriteByte('\n')
	}
	sb.WriteString("not json at all\n")
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func user(id, parent, text string) map[string]any {
	return map[string]any{"type": "message", "id": id, "parentId": parent,
		"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": text}}}}
}

func toolResult(id, parent, tool, text string) map[string]any {
	return map[string]any{"type": "message", "id": id, "parentId": parent,
		"message": map[string]any{"role": "toolResult", "toolName": tool, "content": []map[string]any{{"type": "text", "text": text}}}}
}

// step is an assistant message by model; a toolCall makes it a tool step, text a reply.
func step(id, parent, model string, ctx int, stop string, blocks ...map[string]any) map[string]any {
	provider, bare, _ := strings.Cut(model, "/")
	return map[string]any{"type": "message", "id": id, "parentId": parent, "message": map[string]any{
		"role": "assistant", "provider": provider, "model": bare, "stopReason": stop, "content": blocks,
		"usage":    map[string]any{"input": ctx, "cacheRead": 0, "cacheWrite": 0, "cost": map[string]any{"total": 0.5}},
		"duration": 4200, "ttft": 900}}
}

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func call(name string, args json.RawMessage) map[string]any {
	return map[string]any{"type": "toolCall", "name": name, "arguments": args}
}

func sampleOpts(root, role string) SampleOptions {
	return SampleOptions{Role: role, Reference: opus, Sessions: root, N: 100, Days: 14, Seed: 1, Short: 100_000,
		MaxContext: 420_000, Now: time.Now()}
}

func TestSampleSessionsGroupsSteps(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "-proj", "2026-12-01_main.jsonl")
	sessionFile(t, main,
		map[string]any{"type": "session", "id": "s0"},
		user("u1", "", "build the thing"),
		map[string]any{"type": "thinking_level_change", "id": "t1", "parentId": "u1", "thinkingLevel": "high"},
		map[string]any{"type": "model_change", "id": "m1", "parentId": "t1", "model": opus, "role": "temporary"},
		step("a1", "m1", opus, 5000, "toolUse", call("read", json.RawMessage(`{"path": "a.go", "n": 1}`))),
		toolResult("r1", "a1", "read", "package a"),
		step("a2", "r1", opus, 5100, "toolUse", call("read", json.RawMessage(`{"path":"b.go"}`))),
		toolResult("r2", "a2", "read", "package b"),
		step("a3", "r2", opus, 5200, "toolUse", call("bash", json.RawMessage(`{"command":"ls"}`))),
		toolResult("r3", "a3", "bash", "a.go b.go"),
		step("a4", "r3", opus, 6000, "toolUse", call("edit", json.RawMessage(`{"path":"é.go"}`))), // past the switch: tool-short
		toolResult("r4", "a4", "edit", "ok"),
		step("a5", "r4", opus, 150_000, "stop", text("All done.")), // reply-long
		step("a6", "a5", "anthropic/claude-sonnet-5-5", 150_000, "stop", text("someone else's step")),
		step("a7", "a6", opus, 1_000, "stop", text("too little context")),
		step("a8", "a7", opus, 6000, "error", text("failed")),
		step("a9", "a8", opus, 500_000, "stop", text("more than candidates take")),
	)
	sub := filepath.Join(root, "-proj", "2026-12-01_main", "0-Worker.jsonl")
	sessionFile(t, sub,
		user("su1", "", "Assignment: fix the parser"),
		step("sa1", "su1", opus, 8000, "toolUse", call("grep", json.RawMessage(`{}`))),
	)
	store := &Store{Dir: t.TempDir()}

	rep, err := store.SampleSessions(sampleOpts(root, RoleDefault))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]GroupReport{}
	for _, g := range rep.Groups {
		got[g.Group] = g
	}
	// Three after-switch steps, of which a session gives two; the sub-agent's transcript is not a main session.
	want := map[string]GroupReport{
		"after-switch": {"after-switch", 3, 2},
		"tool-short":   {"tool-short", 1, 1},
		"reply-long":   {"reply-long", 1, 1},
	}
	if len(got) != len(want) || got["after-switch"] != want["after-switch"] || got["tool-short"] != want["tool-short"] ||
		got["reply-long"] != want["reply-long"] || rep.Picked != 4 {
		t.Fatalf("groups = %+v, picked %d; want %+v, 4", got, rep.Picked, want)
	}

	idx, err := store.Index()
	if err != nil || len(idx) != 4 {
		t.Fatalf("index %d, %v; want 4 samples", len(idx), err)
	}
	tool, ok, err := store.Sample(SampleID(main, "a4"))
	if err != nil || !ok {
		t.Fatalf("sample of a4: %v, %v", ok, err)
	}
	if tool.Role != RoleDefault || tool.Group != "tool-short" || tool.Project != "-proj" || tool.ContextTokens != 6000 ||
		tool.Thinking != "high" || tool.Task != "build the thing" || tool.Reference.Model != opus ||
		tool.Reference.CostUSD != 0.5 || tool.Reference.DurationMS != 4200 || tool.Reference.TTFTMS != 900 {
		t.Fatalf("sample = %+v", tool)
	}
	if tool.Reference.Text != `<tool_call name="edit">{"path": "é.go"}</tool_call>` {
		t.Fatalf("reference text %q: tool calls are written like Python's json.dumps", tool.Reference.Text)
	}
	if !strings.HasPrefix(tool.Tools, "read, ") || !strings.Contains(tool.Tools, "bash") {
		t.Fatalf("tools %q: most used first", tool.Tools)
	}
	if want := `<tool_call name="read">{"path": "a.go", "n": 1}</tool_call>`; !strings.Contains(tool.Transcript, want) {
		t.Fatalf("transcript lacks %s:\n%s", want, tool.Transcript)
	}
	if !strings.HasSuffix(tool.Transcript, "## Tool result: bash\na.go b.go") || strings.Contains(tool.Transcript, "All done") {
		t.Fatalf("transcript is the session before the step:\n%s", tool.Transcript)
	}
	if tool.Start != "## User\nbuild the thing" {
		t.Fatalf("start = %q, want the session up to its first assistant turn", tool.Start)
	}

	// The same call again finds nothing new: a step sampled before keeps its group and its verdicts.
	if rep, err = store.SampleSessions(sampleOpts(root, RoleDefault)); err != nil || rep.Picked != 1 {
		t.Fatalf("second run picked %d (%v), want only the after-switch step the cap left out", rep.Picked, err)
	}
}

func TestSampleSessionsTaskTakesSubagentTranscripts(t *testing.T) {
	root := t.TempDir()
	sessionFile(t, filepath.Join(root, "-proj", "2026-12-01_main.jsonl"),
		user("u1", "", "main session"), step("a1", "u1", opus, 8000, "toolUse", call("grep", json.RawMessage(`{}`))))
	sub := filepath.Join(root, "-proj", "2026-12-01_main", "0-Worker.jsonl")
	sessionFile(t, sub,
		user("su1", "", "Assignment: fix the parser"),
		step("sa1", "su1", opus, 8000, "toolUse", call("grep", json.RawMessage(`{}`))),
		toolResult("sr1", "sa1", "grep", "hit"),
		step("sa2", "sr1", opus, 9000, "stop", text("fixed")))
	store := &Store{Dir: t.TempDir()}
	rep, err := store.SampleSessions(sampleOpts(root, RoleTask))
	if err != nil || rep.Picked != 2 {
		t.Fatalf("picked %d, %v; want the subagent's two steps", rep.Picked, err)
	}
	x, ok, _ := store.Sample(SampleID(sub, "sa2"))
	if !ok || x.Role != RoleTask || x.Project != "-proj" {
		t.Fatalf("sample = %+v", x)
	}
	if x.Start != "## User\nAssignment: fix the parser" {
		t.Fatalf("start = %q, want the subagent's assignment", x.Start)
	}
	if x.Task != "Assignment: fix the parser" {
		t.Fatalf("task = %q", x.Task)
	}
}

func TestSampleStartOfACompactedSessionIsItsSummary(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "-proj", "2026-12-01_main.jsonl")
	sessionFile(t, path,
		user("u1", "", "dropped goal"),
		step("a1", "u1", opus, 9000, "stop", text("dropped answer")),
		user("u2", "a1", "kept question"),
		step("a2", "u2", opus, 9000, "stop", text("kept answer")),
		map[string]any{"type": "compaction", "id": "c1", "parentId": "a2", "summary": "The goal was X.", "firstKeptEntryId": "u2"},
		user("u3", "c1", "next question"),
		step("a3", "u3", opus, 150_000, "stop", text("the step")),
	)
	store := &Store{Dir: t.TempDir()}
	if _, err := store.SampleSessions(sampleOpts(root, RoleDefault)); err != nil {
		t.Fatal(err)
	}
	x, ok, _ := store.Sample(SampleID(path, "a3"))
	if !ok {
		t.Fatal("the step after the compaction was not sampled")
	}
	if want := "## Summary of the earlier part of the session\nThe goal was X.\n\n## User\nkept question"; x.Start != want {
		t.Fatalf("start = %q, want %q", x.Start, want)
	}
	if strings.Contains(x.Transcript, "dropped") || !strings.Contains(x.Transcript, "kept answer") ||
		!strings.HasSuffix(x.Transcript, "## User\nnext question") {
		t.Fatalf("transcript keeps what compaction kept, summary first:\n%s", x.Transcript)
	}
	if x.Task != "next question" {
		t.Fatalf("task = %q", x.Task)
	}
}

func TestSampleSessionsLeavesOldSessionsOut(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "-proj", "old.jsonl")
	sessionFile(t, path, user("u1", "", "hi"), step("a1", "u1", opus, 8000, "stop", text("hello")))
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	rep, err := (&Store{Dir: t.TempDir()}).SampleSessions(sampleOpts(root, RoleDefault))
	if err != nil || rep.Picked != 0 || len(rep.Groups) != 0 {
		t.Fatalf("report %+v, %v; want nothing from a session older than --days", rep, err)
	}
}

func TestPyJSONKeepsKeyOrderAndNonASCII(t *testing.T) {
	in := json.RawMessage(`{"b":1,"a":["x",true,null,{"é":"\u00e9\n\"q\""}],"c":1.50}`)
	if got, want := pyJSON(in), `{"b": 1, "a": ["x", true, null, {"é": "é\n\"q\""}], "c": 1.50}`; got != want {
		t.Fatalf("pyJSON = %s, want %s", got, want)
	}
	if got := pyJSON(nil); got != "null" {
		t.Fatalf("pyJSON(nil) = %s", got)
	}
}
