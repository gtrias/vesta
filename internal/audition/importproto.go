package audition

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// ImportReport counts what ImportPrototype added.
type ImportReport struct {
	Samples  int `json:"samples"`
	Answers  int `json:"answers"`
	Verdicts int `json:"verdicts"`
}

// protoSample is a Sample file of the throwaway prototype.
type protoSample struct {
	ID            string  `json:"id"`
	Project       string  `json:"project"`
	Session       string  `json:"session"`
	Entry         string  `json:"entry"`
	Group         string  `json:"group"`
	ContextTokens int     `json:"context_tokens"`
	Thinking      *string `json:"thinking"`
	Tools         string  `json:"tools"`
	Task          string  `json:"task"`
	Tail          string  `json:"tail"`
	Transcript    string  `json:"transcript"`
	Reference     struct {
		Model      string   `json:"model"`
		Text       string   `json:"text"`
		Cost       *float64 `json:"cost"`
		Usage      Usage    `json:"usage"`
		DurationMS *float64 `json:"duration_ms"`
		TTFTMS     *float64 `json:"ttft_ms"`
	} `json:"reference"`
}

// protoResult is a candidate's result file of the prototype.
type protoResult struct {
	Error      string   `json:"error"`
	Sample     string   `json:"sample"`
	Model      string   `json:"model"`
	Text       string   `json:"text"`
	DurationMS *float64 `json:"duration_ms"`
	TTFTMS     *float64 `json:"ttft_ms"`
	Usage      *Usage   `json:"usage"`
}

// protoVerdict is a line of the prototype's verdicts.jsonl.
type protoVerdict struct {
	Sample  string  `json:"sample"`
	Model   string  `json:"model"`
	Pick    string  `json:"pick"`
	Verdict string  `json:"verdict"`
	Note    string  `json:"note"`
	At      float64 `json:"at"` // Unix seconds
}

// roleOfGroup splits a prototype group name into its Role and the group: "task-X" is Role task, "default-X" and a
// bare "X" are Role default.
func roleOfGroup(g string) (role, group string) {
	if rest, ok := strings.CutPrefix(g, "task-"); ok {
		return RoleTask, rest
	}
	return RoleDefault, strings.TrimPrefix(g, "default-")
}

func ms(p *float64) int64 {
	if p == nil {
		return 0
	}
	return int64(*p)
}

// ImportPrototype brings in the throwaway prototype's data from dir (samples/*.json, results/*.json, verdicts.jsonl):
// its Samples with their Role and group, the answers of its candidates and its Verdicts into tel. What a Store or tel
// already holds is left alone, so importing twice adds nothing. A Verdict that disagrees with CandidateIsA fails the
// import before any Verdict is written. Its usage is kept on every Sample and answer, and the Store's prices learn
// from it.
func (s *Store) ImportPrototype(dir string, tel *telemetry.Store) (ImportReport, error) {
	var rep ImportReport
	paths, err := filepath.Glob(filepath.Join(dir, "samples", "*.json"))
	if err != nil {
		return rep, err
	}
	var vs []telemetry.Verdict
	if b, err := os.ReadFile(filepath.Join(dir, "verdicts.jsonl")); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, 1<<24)
		for sc.Scan() {
			if len(bytes.TrimSpace(sc.Bytes())) == 0 {
				continue
			}
			var pv protoVerdict
			if err := json.Unmarshal(sc.Bytes(), &pv); err != nil {
				return rep, fmt.Errorf("verdicts.jsonl: %w", err)
			}
			if pv.Pick != PickA && pv.Pick != PickB && pv.Pick != PickTie {
				continue // a skip is no verdict
			}
			want, _ := Judge(pv.Sample, pv.Model, pv.Pick)
			if pv.Verdict != want {
				return rep, fmt.Errorf("verdict on %s by %s: pick %s means %q, the file says %q", pv.Sample, pv.Model,
					pv.Pick, want, pv.Verdict)
			}
			vs = append(vs, telemetry.Verdict{At: time.UnixMilli(int64(pv.At * 1000)), Sample: pv.Sample, Model: pv.Model,
				Pick: pv.Pick, Verdict: pv.Verdict, Note: pv.Note})
		}
		if err := sc.Err(); err != nil {
			return rep, fmt.Errorf("verdicts.jsonl: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return rep, err
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return rep, err
		}
		var ps protoSample
		if err := json.Unmarshal(b, &ps); err != nil {
			return rep, fmt.Errorf("%s: %w", p, err)
		}
		if s.HasSample(ps.ID) {
			continue
		}
		role, group := roleOfGroup(ps.Group)
		thinking := ""
		if ps.Thinking != nil {
			thinking = *ps.Thinking
		}
		cost := 0.0
		if ps.Reference.Cost != nil {
			cost = *ps.Reference.Cost
		}
		x := Sample{ID: ps.ID, Role: role, Group: group, Project: ps.Project, Session: ps.Session, Entry: ps.Entry,
			ContextTokens: ps.ContextTokens, Thinking: thinking, Tools: ps.Tools, Task: ps.Task,
			Start: sessionStart(ps.Transcript), Tail: ps.Tail, Transcript: ps.Transcript,
			Reference: Answer{Model: ps.Reference.Model, Text: ps.Reference.Text, CostUSD: cost, Usage: ps.Reference.Usage,
				DurationMS: ms(ps.Reference.DurationMS), TTFTMS: ms(ps.Reference.TTFTMS)}}
		if err := s.PutSample(x); err != nil {
			return rep, err
		}
		rep.Samples++
	}
	results, err := filepath.Glob(filepath.Join(dir, "results", "*.json"))
	if err != nil {
		return rep, err
	}
	for _, p := range results {
		b, err := os.ReadFile(p)
		if err != nil {
			return rep, err
		}
		var pr protoResult
		if err := json.Unmarshal(b, &pr); err != nil {
			return rep, fmt.Errorf("%s: %w", p, err)
		}
		if pr.Error != "" || pr.Sample == "" || pr.Model == "" || s.HasAnswer(pr.Sample, pr.Model) {
			continue
		}
		a := Answer{Model: pr.Model, Text: pr.Text, DurationMS: ms(pr.DurationMS), TTFTMS: ms(pr.TTFTMS)}
		if pr.Usage != nil {
			a.CostUSD = pr.Usage.Cost.Total
			a.Usage = *pr.Usage
		}
		if err := s.PutAnswer(pr.Sample, a); err != nil {
			return rep, err
		}
		rep.Answers++
	}
	if rep.Verdicts, err = tel.ImportVerdicts(vs); err != nil {
		return rep, err
	}
	return rep, s.LearnPrices()
}
