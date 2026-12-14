package endpoint

import (
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// feedByByte delivers s one byte at a time, so SSE lines split at every position.
func feedByByte(t *tally, s string) {
	for i := range len(s) {
		t.observe([]byte{s[i]})
	}
	t.finish()
}

func wantCounts(t *testing.T, got tally, prompt, cached, output int) {
	t.Helper()
	c := got.usage
	if got.timed {
		c = got.timings
	}
	if c.prompt != prompt || c.cached != cached || c.output != output {
		t.Fatalf("counts prompt/cached/output = %d/%d/%d, want %d/%d/%d",
			c.prompt, c.cached, c.output, prompt, cached, output)
	}
}

func TestTallyOpenAIStreamWithTimings(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"prompt_tokens_details\":{\"cached_tokens\":5}}}\n\n" +
		"data: {\"choices\":[{\"finish_reason\":\"stop\"}],\"timings\":{\"cache_n\":5,\"prompt_n\":7,\"predicted_n\":3,\"prompt_per_second\":200,\"predicted_per_second\":40,\"draft_n\":4,\"draft_n_accepted\":3}}\n\n" +
		"data: [DONE]\n\n"
	tl := newTally(time.Now(), "chat", "text/event-stream")
	feedByByte(tl, stream)

	wantCounts(t, *tl, 12, 5, 3)
	if tl.timings.prefillTPS != 200 || tl.timings.decodeTPS != 40 {
		t.Fatalf("tps = %v/%v, want 200/40", tl.timings.prefillTPS, tl.timings.decodeTPS)
	}
	if tl.timings.draftOffered != 4 || tl.timings.draftAccepted != 3 {
		t.Fatalf("draft = %d/%d, want 4/3", tl.timings.draftOffered, tl.timings.draftAccepted)
	}
}

func TestTallyOpenAIJSONBody(t *testing.T) {
	body := `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`
	tl := newTally(time.Now(), "chat", "application/json")
	feedByByte(tl, body)
	wantCounts(t, *tl, 10, 0, 2)
	if tl.timed {
		t.Fatal("timings reported without a timings object")
	}
}

func TestTallyAnthropicStream(t *testing.T) {
	stream := "event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7,\"cache_read_input_tokens\":5,\"output_tokens\":0}}}\n\n" +
		"event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"x\"}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n"
	tl := newTally(time.Now(), "messages", "text/event-stream")
	feedByByte(tl, stream)
	wantCounts(t, *tl, 12, 5, 9)
}

// Basalt sends the prompt as input on message_start and splits out the cached part on message_delta.
func TestTallyAnthropicStreamBasaltDelta(t *testing.T) {
	stream := "event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":7,\"cache_read_input_tokens\":5,\"output_tokens\":9}}\n\n"
	tl := newTally(time.Now(), "messages", "text/event-stream")
	feedByByte(tl, stream)
	wantCounts(t, *tl, 12, 5, 9)
}

func TestTallyAnthropicNonStream(t *testing.T) {
	body := `{"type":"message","usage":{"input_tokens":7,"cache_read_input_tokens":5,"output_tokens":9}}`
	tl := newTally(time.Now(), "messages", "application/json")
	feedByByte(tl, body)
	wantCounts(t, *tl, 12, 5, 9)
}

func TestTallyDropsOversizeLine(t *testing.T) {
	big := "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1},\"pad\":\"" + strings.Repeat("x", maxKeep) + "\"}\n"
	tl := newTally(time.Now(), "chat", "text/event-stream")
	tl.observe([]byte(big))
	tl.finish()
	wantCounts(t, *tl, 0, 0, 0)
}

func TestTallyIgnoresNonUsageSSELines(t *testing.T) {
	tl := newTally(time.Now(), "chat", "text/event-stream")
	feedByByte(tl, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
	wantCounts(t, *tl, 0, 0, 0)
}

// farStart makes any TTFT the tally sets at least an hour, so a test can tell it from zero.
func farStart() time.Time { return time.Now().Add(-time.Hour) }

func TestTTFTIsSetByFirstGeneratedEvent(t *testing.T) {
	cases := []struct {
		name, api, event string
	}{
		{"content", "chat", "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"},
		{"reasoning_content", "chat", "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"r\"}}]}\n\n"},
		{"vllm reasoning", "chat", "data: {\"choices\":[{\"delta\":{\"reasoning\":\"r\"}}]}\n\n"},
		{"tool call", "chat", "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0}]}}]}\n\n"},
		{"completion text", "completions", "data: {\"choices\":[{\"text\":\"a\"}]}\n\n"},
		{"anthropic delta", "messages", "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tl := newTally(farStart(), c.api, "text/event-stream")
			feedByByte(tl, c.event)
			if tl.ttft < time.Hour {
				t.Fatalf("ttft = %v, want set by the event", tl.ttft)
			}
		})
	}
}

func TestTTFTIgnoresNonGeneratingEvents(t *testing.T) {
	cases := []struct {
		name, api, event string
	}{
		{"role only", "chat", "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n"},
		{"empty content", "chat", "data: {\"choices\":[{\"delta\":{\"content\":\"\"}}]}\n\n"},
		{"empty vllm reasoning", "chat", "data: {\"choices\":[{\"delta\":{\"reasoning\":\"\"}}]}\n\n"},
		{"null tool calls", "chat", "data: {\"choices\":[{\"delta\":{\"tool_calls\":null}}]}\n\n"},
		{"keep-alive comment", "chat", ": keep-alive\n\n"},
		{"anthropic message_start", "messages", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":7}}}\n\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tl := newTally(farStart(), c.api, "text/event-stream")
			feedByByte(tl, c.event)
			if tl.ttft != 0 {
				t.Fatalf("ttft = %v, want unset", tl.ttft)
			}
		})
	}
}

// TestTTFTSkipsRoleAndKeepAlive: a Basalt-like stream sends a role chunk and a keep-alive before the first token.
func TestTTFTSkipsRoleAndKeepAlive(t *testing.T) {
	tl := newTally(farStart(), "chat", "text/event-stream")
	tl.observe([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n"))
	tl.observe([]byte(": keep-alive\n\n"))
	if tl.ttft != 0 {
		t.Fatalf("ttft = %v before generated output, want unset", tl.ttft)
	}
	tl.observe([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
	if tl.ttft < time.Hour {
		t.Fatalf("ttft = %v after first content, want set", tl.ttft)
	}
}

func TestTTFTIsZeroForNonStream(t *testing.T) {
	tl := newTally(farStart(), "chat", "application/json")
	feedByByte(tl, `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	if tl.ttft != 0 {
		t.Fatalf("ttft = %v for a non-stream body, want unset", tl.ttft)
	}
}

func TestInBandStreamErrorIsFailed(t *testing.T) {
	tl := newTally(time.Now(), "chat", "text/event-stream")
	feedByByte(tl, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"error\":{\"message\":\"boom\",\"type\":\"server_error\"}}\n\ndata: [DONE]\n\n")
	if !tl.failed {
		t.Fatal("failed = false after an in-band error event")
	}
}

func TestAnthropicInBandErrorIsFailed(t *testing.T) {
	tl := newTally(time.Now(), "messages", "text/event-stream")
	feedByByte(tl, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"x\"}}\n\n")
	if !tl.failed {
		t.Fatal("failed = false after an Anthropic error event")
	}
}

func TestWordErrorInContentIsNotFailed(t *testing.T) {
	tl := newTally(time.Now(), "chat", "text/event-stream")
	feedByByte(tl, "data: {\"choices\":[{\"delta\":{\"content\":\"error\"}}]}\n\ndata: [DONE]\n\n")
	if tl.failed {
		t.Fatal("failed = true for the word error inside content")
	}
}

func TestSSEUsageStillRead(t *testing.T) {
	tl := newTally(time.Now(), "chat", "text/event-stream")
	feedByByte(tl, strings.Join([]string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}",
		"",
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}",
		"",
		"data: [DONE]",
		"",
		"",
	}, "\n"))
	wantCounts(t, *tl, 4, 0, 2)
}

func TestTallyResponsesStream(t *testing.T) {
	stream := "event: response.created\n" +
		"data: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\",\"usage\":null}}\n\n" +
		"event: response.output_text.delta\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hola\"}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":50,\"input_tokens_details\":{\"cached_tokens\":20},\"output_tokens\":9}}}\n\n"
	tl := newTally(farStart(), "responses", "text/event-stream")
	feedByByte(tl, stream)
	wantCounts(t, *tl, 50, 20, 9)
	if tl.ttft < time.Hour {
		t.Fatalf("ttft = %v, want it set by the text delta", tl.ttft)
	}
	if tl.failed {
		t.Fatal("completed response marked failed")
	}
}

func TestTallyResponsesNonStream(t *testing.T) {
	body := `{"object":"response","status":"completed","error":null,"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2}}`
	tl := newTally(time.Now(), "responses", "application/json")
	feedByByte(tl, body)
	wantCounts(t, *tl, 10, 4, 2)
}

func TestTTFTResponsesDeltas(t *testing.T) {
	for _, typ := range []string{
		"response.reasoning_text.delta",
		"response.reasoning_summary_text.delta",
		"response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta",
	} {
		tl := newTally(farStart(), "responses", "text/event-stream")
		feedByByte(tl, "data: {\"type\":\""+typ+"\",\"delta\":\"x\"}\n\n")
		if tl.ttft < time.Hour {
			t.Fatalf("%s did not set TTFT", typ)
		}
	}
	tl := newTally(farStart(), "responses", "text/event-stream")
	feedByByte(tl, "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"message\"}}\n\n")
	if tl.ttft != 0 {
		t.Fatal("an item without output set TTFT")
	}
}

func TestResponsesFailedIsFailed(t *testing.T) {
	tl := newTally(time.Now(), "responses", "text/event-stream")
	feedByByte(tl, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"x\"}}}\n\n")
	if !tl.failed {
		t.Fatal("response.failed not marked failed")
	}
}

// Once the first output is in, a plain token delta is not parsed at all; the usage, timings and errors that follow
// still are.
func TestTallyDoesNotParseTokenDeltasAfterFirstOutput(t *testing.T) {
	tl := newTally(farStart(), "chat", "text/event-stream")
	delta := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"token\"}}]}\n\n")
	tl.observe(delta)
	if tl.ttft == 0 {
		t.Fatal("first output did not set TTFT")
	}
	if n := testing.AllocsPerRun(100, func() { tl.observe(delta) }); n != 0 {
		t.Fatalf("a token delta allocated %v times, want it skipped", n)
	}
	tl.observe([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\n"))
	wantCounts(t, *tl, 9, 0, 4)
	tl.observe([]byte("data: {\"error\":{\"message\":\"boom\"}}\n\n"))
	if !tl.failed {
		t.Fatal("an error event after the first output was not seen")
	}
}

// BenchmarkTallyStream feeds a 2000-token chat stream, the way relay hands it over in reads, then its usage event.
func BenchmarkTallyStream(b *testing.B) {
	var s strings.Builder
	for range 2000 {
		s.WriteString("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" token\"}}]}\n\n")
	}
	s.WriteString("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":2000}}\n\ndata: [DONE]\n\n")
	stream := []byte(s.String())
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for b.Loop() {
		tl := newTally(time.Now(), "chat", "text/event-stream")
		for p := stream; len(p) > 0; {
			n := min(len(p), 32<<10)
			tl.observe(p[:n])
			p = p[n:]
		}
		tl.finish()
	}
}

// A vLLM stream reports no decode speed, so fill derives one from the engine call: the output tokens over the time
// after the first generated event. q.DurationMS, set later from the handler start, would also count the engine's
// load, which is not generation.
func TestFillDerivesDecodeFromTheEngineCall(t *testing.T) {
	tl := newTally(time.Now().Add(-5*time.Second-200*time.Millisecond), "chat", "text/event-stream")
	tl.ttft = 5 * time.Second
	tl.usage.output = 100
	var q telemetry.Request
	tl.fill(&q)
	if q.DecodeTPS <= 50 || q.DecodeTPS > 500 {
		t.Fatalf("decode = %v tok/s, want 100 tokens over the 0.2 s after the first token (at most 500)", q.DecodeTPS)
	}

	// The engine's own figure wins; an answer with no known TTFT (not streamed) gets none.
	tl.timed, tl.timings.output, tl.timings.decodeTPS = true, 100, 40
	q = telemetry.Request{}
	tl.fill(&q)
	if q.DecodeTPS != 40 {
		t.Fatalf("decode = %v, want the engine's 40", q.DecodeTPS)
	}
	nt := newTally(time.Now().Add(-time.Hour), "chat", "application/json")
	nt.usage.output = 100
	q = telemetry.Request{}
	nt.fill(&q)
	if q.DecodeTPS != 0 || q.TTFTMS != 0 {
		t.Fatalf("not streamed: decode %v ttft %d, want both 0", q.DecodeTPS, q.TTFTMS)
	}
}
