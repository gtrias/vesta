package audition

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// resultCap is how many characters of each tool result the transcript keeps.
	resultCap = 30_000
	// switchSteps is how many steps right after a manual switch to the reference count as "after-switch".
	switchSteps = 3
	// startCap is how many characters of the session's start a Sample keeps.
	startCap = 8000
	// taskCap is how many trailing characters of the last user message a Sample keeps.
	taskCap = 4000
)

// entry is one line of an omp session JSONL, the fields the sampler reads.
type entry struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	ParentID         string          `json:"parentId"`
	Model            string          `json:"model"` // model_change: provider/model
	Role             string          `json:"role"`  // model_change: "default", "temporary"...
	CustomType       string          `json:"customType"`
	Content          json.RawMessage `json:"content"` // custom_message
	Summary          string          `json:"summary"` // compaction, branch_summary
	FirstKeptEntryID string          `json:"firstKeptEntryId"`
	ThinkingLevel    string          `json:"thinkingLevel"`
	Message          *message        `json:"message"`
}

// message is the message of a "message" entry.
type message struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"` // a string, or a list of blocks
	Provider     string          `json:"provider"`
	Model        string          `json:"model"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	ToolName     string          `json:"toolName"`
	IsError      bool            `json:"isError"`
	Usage        Usage           `json:"usage"`
	Duration     float64         `json:"duration"`
	TTFT         float64         `json:"ttft"`
}

// block is one block of a message's content.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// session is the entries of one omp session file, with the ones that carry an id by id.
type session struct {
	entries []*entry
	byID    map[string]*entry
}

// loadSession reads an omp session JSONL; lines that are not JSON are skipped, as omp does.
func loadSession(path string) (*session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &session{byID: map[string]*entry{}}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var e entry
			if json.Unmarshal(line, &e) == nil {
				s.entries = append(s.entries, &e)
				if e.ID != "" {
					s.byID[e.ID] = &e
				}
			}
		}
		if err == io.EOF {
			return s, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// chain is the entries from the root down to the entry id, following parents.
func (s *session) chain(id string) []*entry {
	var out []*entry
	for seen := 0; id != "" && seen <= len(s.byID); seen++ {
		e, ok := s.byID[id]
		if !ok {
			break
		}
		out = append(out, e)
		id = e.ParentID
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// blocks decodes a message's content as a list of blocks; a string or anything else has none.
func blocks(content json.RawMessage) []block {
	var bs []block
	if json.Unmarshal(content, &bs) != nil {
		return nil
	}
	return bs
}

// textOf is the text of a content: the string itself, or its text blocks joined by newlines with "[image]" for an
// image.
func textOf(content json.RawMessage) string {
	var str string
	if json.Unmarshal(content, &str) == nil {
		return str
	}
	var parts []string
	for _, b := range blocks(content) {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// renderStep writes an assistant message as the judge sees it: its text, and each tool call as
// <tool_call name="TOOL">{arguments}</tool_call>, separated by blank lines.
func renderStep(m *message) string {
	var parts []string
	for _, b := range blocks(m.Content) {
		switch {
		case b.Type == "text" && strings.TrimSpace(b.Text) != "":
			parts = append(parts, strings.TrimSpace(b.Text))
		case b.Type == "toolCall":
			parts = append(parts, `<tool_call name="`+b.Name+`">`+pyJSON(b.Arguments)+`</tool_call>`)
		}
	}
	return strings.Join(parts, "\n\n")
}

// compacted returns the entries the model saw: after the last compaction, its summary plus the entries it kept. A
// path with no compaction is returned whole, with no summary.
func compacted(path []*entry) (kept []*entry, summary string) {
	last := -1
	for i, e := range path {
		if e.Type == "compaction" {
			last = i
		}
	}
	if last < 0 {
		return path, ""
	}
	comp := path[last]
	from := last + 1
	for i, e := range path {
		if e.ID == comp.FirstKeptEntryID {
			from = i
			break
		}
	}
	for _, e := range path[from:] {
		if e.Type != "compaction" {
			kept = append(kept, e)
		}
	}
	return kept, comp.Summary
}

// render writes entries as the transcript a model reads, under the summary of the part compaction dropped.
func render(entries []*entry, summary string) string {
	var out []string
	if summary != "" {
		out = append(out, "## Summary of the earlier part of the session\n"+summary)
	}
	for _, e := range entries {
		switch e.Type {
		case "custom_message":
			out = append(out, fmt.Sprintf("## Harness note (%s)\n%s", e.CustomType, textOf(e.Content)))
		case "branch_summary":
			if e.Summary != "" {
				out = append(out, "## Summary of another branch\n"+e.Summary)
			}
		case "message":
			if e.Message == nil {
				continue
			}
			m := e.Message
			switch m.Role {
			case "user":
				out = append(out, "## User\n"+textOf(m.Content))
			case "assistant":
				if body := renderStep(m); body != "" {
					out = append(out, "## Assistant\n"+body)
				}
			case "toolResult":
				body := textOf(m.Content)
				if len(body) > resultCap {
					if n := utf8.RuneCountInString(body); n > resultCap {
						body = string([]rune(body)[:resultCap]) + fmt.Sprintf("\n[... %d more characters cut]", n-resultCap)
					}
				}
				errNote := ""
				if m.IsError {
					errNote = " (error)"
				}
				out = append(out, fmt.Sprintf("## Tool result: %s%s\n%s", m.ToolName, errNote, body))
			case "custom":
				out = append(out, "## Harness note\n"+textOf(m.Content))
			}
		}
	}
	return strings.Join(out, "\n\n")
}

// contextTokens is the context an assistant message was given: input plus cache reads and writes.
func contextTokens(m *message) int {
	return m.Usage.Input + m.Usage.CacheRead + m.Usage.CacheWrite
}

// modelOf names the model that wrote an assistant message as provider/model; omp leaves out the provider of Anthropic's.
func modelOf(m *message) string {
	p := m.Provider
	if p == "" {
		p = "anthropic"
	}
	return p + "/" + m.Model
}

// afterSwitch reports whether e is one of the first steps of ref after a manual (temporary) switch to it.
func (s *session) afterSwitch(e *entry, ref string) bool {
	steps := 0
	cur := s.byID[e.ParentID]
	for seen := 0; cur != nil && seen <= len(s.byID); seen++ {
		switch {
		case cur.Type == "model_change":
			return cur.Role == "temporary" && strings.Contains(cur.Model, ref) && steps < switchSteps
		case cur.Type == "message" && cur.Message != nil && cur.Message.Model != "" && modelOf(cur.Message) == ref:
			if steps++; steps >= switchSteps {
				return false
			}
		}
		cur = s.byID[cur.ParentID]
	}
	return false
}

// sessionStart is the start of the session up to its first assistant turn: a subagent's assignment, or the summary
// compaction left in place of the turns it dropped.
func sessionStart(transcript string) string {
	start, _, _ := strings.Cut(transcript, "\n## Assistant")
	start = strings.TrimRight(start, "\n")
	if utf8.RuneCountInString(start) > startCap {
		start = string([]rune(start)[:startCap])
	}
	return start
}

// lastRunes is the last n characters of s.
func lastRunes(s string, n int) string {
	if len(s) <= n || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

// pyJSON writes raw as Python's json.dumps(v, ensure_ascii=False) does: object keys in source order, ", " and ": "
// separators, non-ASCII characters left as they are. A document that does not parse is written as it is.
func pyJSON(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "null"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var sb strings.Builder
	if err := pyValue(&sb, dec); err != nil {
		return string(raw)
	}
	return sb.String()
}

func pyValue(sb *strings.Builder, dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		closer := byte(']')
		if t == '{' {
			closer = '}'
		}
		sb.WriteByte(byte(t))
		for i := 0; dec.More(); i++ {
			if i > 0 {
				sb.WriteString(", ")
			}
			if t == '{' {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				pyString(sb, key.(string))
				sb.WriteString(": ")
			}
			if err := pyValue(sb, dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
		sb.WriteByte(closer)
	case string:
		pyString(sb, t)
	case json.Number:
		sb.WriteString(t.String())
	case bool:
		sb.WriteString(strconv.FormatBool(t))
	case nil:
		sb.WriteString("null")
	}
	return nil
}

// pyString writes s as a JSON string the way Python does with ensure_ascii=False.
func pyString(sb *strings.Builder, s string) {
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			sb.WriteString(`\"`)
		case r == '\\':
			sb.WriteString(`\\`)
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\t':
			sb.WriteString(`\t`)
		case r == '\b':
			sb.WriteString(`\b`)
		case r == '\f':
			sb.WriteString(`\f`)
		case r < 0x20:
			fmt.Fprintf(sb, `\u%04x`, r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
}
