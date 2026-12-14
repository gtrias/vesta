package endpoint

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// maxKeep bounds what the tally holds of a response it parses: a streamed line, or a whole non-stream body, over this
// size is skipped, so its tokens count as zero.
const maxKeep = 1 << 20

// tally reads usage out of the bytes the proxy copies, without changing them. Parsing is best effort: a response
// that cannot be parsed records zero tokens and is still forwarded.
type tally struct {
	started time.Time // the engine call; TTFT is measured from it
	api     string
	sse     bool
	ttft    time.Duration // streams: up to the first event with generated output; zero if there is none

	line         []byte // SSE: the line being read
	skip         bool   // SSE: the current line is over maxKeep
	body         []byte // non-SSE: the whole body
	bodyOverflow bool

	failed bool // an in-band error event: the response is an error even when its status is 200

	usage   counts // OpenAI usage or Anthropic usage
	timings counts // llama.cpp timings; win over usage when timed
	timed   bool
}

// counts is one call's token and speed figures.
type counts struct {
	prompt, cached, output      int
	prefillTPS, decodeTPS       float64
	draftOffered, draftAccepted int
}

func newTally(started time.Time, api, contentType string) *tally {
	return &tally{
		started: started,
		api:     api,
		sse:     strings.HasPrefix(contentType, "text/event-stream"),
	}
}

// observe takes the next bytes of the response body.
func (t *tally) observe(p []byte) {
	if !t.sse {
		if t.bodyOverflow {
			return
		}
		if len(t.body)+len(p) > maxKeep {
			t.bodyOverflow = true
			t.body = nil
			return
		}
		t.body = append(t.body, p...)
		return
	}
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			t.addLine(p)
			return
		}
		t.addLine(p[:i])
		t.endLine()
		p = p[i+1:]
	}
}

// addLine appends part of an SSE line, dropping the whole line once it is over maxKeep.
func (t *tally) addLine(p []byte) {
	if t.skip {
		return
	}
	if len(t.line)+len(p) > maxKeep {
		t.skip = true
		t.line = t.line[:0]
		return
	}
	t.line = append(t.line, p...)
}

// endLine reads the SSE line just finished, if it is a data line.
func (t *tally) endLine() {
	line, skipped := t.line, t.skip
	t.line, t.skip = t.line[:0], false
	if skipped {
		return
	}
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return
	}
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("[DONE]")) {
		return
	}
	if t.ttft != 0 && !carriesTelemetry(data) {
		return // a token delta after the first output: nothing in it to read
	}
	var w wire
	if json.Unmarshal(data, &w) != nil {
		return
	}
	t.event(w)
	t.read(w)
}

// telemetryMarks are the spellings an event needs to carry something the tally reads once TTFT is set: usage,
// llama.cpp timings, or an in-band error (an "error" member, or the Responses type response.failed).
var telemetryMarks = [][]byte{[]byte(`"usage"`), []byte(`"timings"`), []byte(`"error"`), []byte(`response.failed`)}

// carriesTelemetry reports whether the SSE event data may hold usage, timings or an error. It is a scan, not a parse,
// so it may say yes to an event that holds none (a delta whose text spells one); it never says no to one that does.
func carriesTelemetry(data []byte) bool {
	for _, m := range telemetryMarks {
		if bytes.Contains(data, m) {
			return true
		}
	}
	return false
}

// finish parses what the copy left behind: a final SSE line without its newline, or the whole non-stream body.
func (t *tally) finish() {
	if t.sse {
		if len(t.line) > 0 && !t.skip {
			t.endLine()
		}
		return
	}
	if !t.bodyOverflow {
		t.parse(t.body)
	}
}

// wire is the subset of an OpenAI or Anthropic response, or a llama.cpp stream event, that telemetry reads.
type wire struct {
	Type    string     `json:"type"`
	Error   any        `json:"error"`
	Usage   *usageJSON `json:"usage"`
	Message *struct {
		Usage *usageJSON `json:"usage"`
	} `json:"message"`
	Response *struct { // Responses stream events carry the response object
		Usage *usageJSON `json:"usage"`
	} `json:"response"`
	Timings *timingsJSON `json:"timings"`
	Choices []struct {
		Text  string `json:"text"`
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"` // llama.cpp, Basalt
			Reasoning        string `json:"reasoning"`         // vLLM since 0.22.1
			ToolCalls        []any  `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

// responsesDeltas are the Responses stream events that carry generated output.
var responsesDeltas = map[string]bool{
	"response.output_text.delta":             true,
	"response.reasoning_text.delta":          true,
	"response.reasoning_summary_text.delta":  true,
	"response.function_call_arguments.delta": true,
	"response.custom_tool_call_input.delta":  true,
}

// generates reports whether an event carries generated output: text, reasoning, a tool call, an Anthropic content
// delta, or a Responses output delta. Role-only chunks and empty deltas do not.
func (w wire) generates() bool {
	if w.Type == "content_block_delta" || responsesDeltas[w.Type] {
		return true
	}
	for _, c := range w.Choices {
		d := c.Delta
		if c.Text != "" || d.Content != "" || d.ReasoningContent != "" || d.Reasoning != "" || len(d.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

type usageJSON struct {
	PromptTokens  int `json:"prompt_tokens"`
	Completion    int `json:"completion_tokens"`
	PromptDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokens  int       `json:"input_tokens"`
	CacheRead    int       `json:"cache_read_input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	InputDetails *struct { // Responses: the cached part of input_tokens
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

type timingsJSON struct {
	CacheN             int     `json:"cache_n"`
	PromptN            int     `json:"prompt_n"`
	PredictedN         int     `json:"predicted_n"`
	PromptPerSecond    float64 `json:"prompt_per_second"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
	DraftN             int     `json:"draft_n"`
	DraftNAccepted     int     `json:"draft_n_accepted"`
}

// event reads one SSE data event: the first with generated output sets TTFT, and an in-band error marks the response
// failed.
func (t *tally) event(w wire) {
	if t.ttft == 0 && w.generates() {
		t.ttft = time.Since(t.started)
	}
	if w.Error != nil || w.Type == "error" || w.Type == "response.failed" {
		t.failed = true
	}
}

// parse reads one whole non-stream JSON value. Anything that is not the expected shape is ignored.
func (t *tally) parse(data []byte) {
	var w wire
	if json.Unmarshal(data, &w) != nil {
		return
	}
	t.read(w)
}

// read takes usage and timings from one decoded body or event.
func (t *tally) read(w wire) {
	switch t.api {
	case "messages":
		t.anthropic(w)
	case "count_tokens":
		// count_tokens answers with input_tokens only, which telemetry does not keep.
	case "responses":
		t.responses(w)
	default:
		t.openAI(w)
	}
}

func (t *tally) openAI(w wire) {
	if tm := w.Timings; tm != nil {
		t.timed = true
		t.timings = counts{
			prompt:        tm.PromptN + tm.CacheN,
			cached:        tm.CacheN,
			output:        tm.PredictedN,
			prefillTPS:    tm.PromptPerSecond,
			decodeTPS:     tm.PredictedPerSecond,
			draftOffered:  tm.DraftN,
			draftAccepted: tm.DraftNAccepted,
		}
	}
	if u := w.Usage; u != nil {
		t.usage = counts{prompt: u.PromptTokens, output: u.Completion}
		if u.PromptDetails != nil {
			t.usage.cached = u.PromptDetails.CachedTokens
		}
	}
}

// anthropic reads Anthropic usage. llama.cpp sends input and cache reads on message_start and only output on
// message_delta; Basalt sends input and cache reads on message_delta (message_start has the whole prompt as input).
// A message_delta that carries input or cache reads replaces the prompt figures; one that does not only sets output.
func (t *tally) anthropic(w wire) {
	switch {
	case w.Type == "message_delta" && w.Usage != nil:
		u := w.Usage
		if u.InputTokens > 0 || u.CacheRead > 0 {
			t.setAnthropic(u)
		}
		t.usage.output = u.OutputTokens
	case w.Type == "message_start" && w.Message != nil && w.Message.Usage != nil:
		t.setAnthropic(w.Message.Usage)
	case w.Type != "message_delta" && w.Usage != nil:
		t.setAnthropic(w.Usage) // a whole, non-streamed message
	}
}

// setAnthropic records Anthropic usage: input_tokens excludes cached reads, so the prompt is input plus cache read.
func (t *tally) setAnthropic(u *usageJSON) {
	t.usage = counts{
		prompt: u.InputTokens + u.CacheRead,
		cached: u.CacheRead,
		output: u.OutputTokens,
	}
}

// responses reads Responses usage from the response object a stream's events carry (it is set on response.completed
// and response.incomplete) or from a whole, non-streamed response. input_tokens is the whole prompt, cached part
// included.
func (t *tally) responses(w wire) {
	u := w.Usage
	if w.Response != nil {
		u = w.Response.Usage
	}
	if u == nil {
		return
	}
	t.usage = counts{prompt: u.InputTokens, output: u.OutputTokens}
	if u.InputDetails != nil {
		t.usage.cached = u.InputDetails.CachedTokens
	}
}

// fill copies the parsed figures and TTFT onto q. An engine that reports no decode speed (vLLM) gets one from the
// output tokens over the time from the first generated event to now, both measured from the engine call: q's
// duration also holds the wait for the engine to load, which is no generation time. fill runs when the stream ended.
func (t *tally) fill(q *telemetry.Request) {
	c := t.usage
	if t.timed {
		c = t.timings
	}
	q.PromptTokens = c.prompt
	q.CachedTokens = c.cached
	q.OutputTokens = c.output
	q.PrefillTPS = c.prefillTPS
	q.DecodeTPS = c.decodeTPS
	q.DraftOffered = c.draftOffered
	q.DraftAccepted = c.draftAccepted
	q.TTFTMS = t.ttft.Milliseconds()
	if q.DecodeTPS == 0 && t.ttft > 0 && q.OutputTokens > 0 {
		if gen := time.Since(t.started) - t.ttft; gen > 0 {
			q.DecodeTPS = float64(q.OutputTokens) / gen.Seconds()
		}
	}
}
