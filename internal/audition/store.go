// Package audition is Vesta's quality floor for the models a Role may fall back on: it samples real steps a Role's model took in omp sessions, has a candidate
// answer the same step, and tallies a blind judge's Verdicts per candidate. The judge's Verdicts live in telemetry;
// the Samples and answers are files under one directory of the Host.
package audition

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Roles are the Roles an Audition covers, with where omp keeps the transcripts of the steps they take: the main
// session of the default Role, a subagent's transcript for task.
const (
	RoleDefault = "default"
	RoleTask    = "task"
)

// Sample is one step a Role's model took in an omp session, as the judge sees it.
type Sample struct {
	ID            string `json:"id"`    // first 10 hex of sha1("<session path>:<entry id>")
	Role          string `json:"role"`  // RoleDefault or RoleTask
	Group         string `json:"group"` // "tool-short", "tool-long", "reply-short", "reply-long", "after-switch"
	Project       string `json:"project"`
	Session       string `json:"session"` // path of the session JSONL
	Entry         string `json:"entry"`
	ContextTokens int    `json:"context_tokens"`
	Thinking      string `json:"thinking"`
	Tools         string `json:"tools"`
	Task          string `json:"task"`  // last user message ("" when none since the start)
	Start         string `json:"start"` // start of the session up to the first assistant turn (assignment or summary)
	Tail          string `json:"tail"`
	Transcript    string `json:"transcript"`
	Reference     Answer `json:"reference"`
}

// Answer is one model's next step for a Sample.
type Answer struct {
	Model      string  `json:"model"` // provider/model
	Text       string  `json:"text"`
	CostUSD    float64 `json:"cost_usd"` // omp's usage.cost.total: the API-equivalent $
	Usage      Usage   `json:"usage"`    // omp's token split and per-category cost; zero for an answer kept before it
	DurationMS int64   `json:"duration_ms"`
	TTFTMS     int64   `json:"ttft_ms"`
}

// SampleID is the id of the step entry of session: the first 10 hex of sha1("<session>:<entry>").
func SampleID(session, entry string) string {
	sum := sha1.Sum([]byte(session + ":" + entry))
	return hex.EncodeToString(sum[:])[:10]
}

// ErrBadID marks a Sample id that is not a SampleID: ids name files, so only 10 lower-case hex digits are let in.
var ErrBadID = errors.New("sample id is not 10 hex digits")

// ValidID reports whether id has the shape SampleID returns.
func ValidID(id string) bool {
	if len(id) != 10 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Slug names a model in file names and in the Cookbook: its "/" become "_".
func Slug(model string) string { return strings.ReplaceAll(model, "/", "_") }

// Store keeps Samples and answers as files: <Dir>/samples/<id>.json and <Dir>/answers/<id>__<slug(model)>.json.
type Store struct {
	Dir string
}

func (s *Store) samplePath(id string) string { return filepath.Join(s.Dir, "samples", id+".json") }

func (s *Store) answerPath(id, model string) string {
	return filepath.Join(s.Dir, "answers", id+"__"+Slug(model)+".json")
}

// ErrCandidateBusy is wrapped when another process is already answering the candidate.
var ErrCandidateBusy = errors.New("another audition run is answering this candidate")

// LockCandidate takes an exclusive, non-blocking flock on model's lock file under <Dir>/locks, so two terminals cannot
// answer the same candidate at once (they would ask it for the same Samples twice). A second holder gets
// ErrCandidateBusy at once. The returned function releases the lock; a process that dies releases it too.
func (s *Store) LockCandidate(model string) (unlock func() error, err error) {
	path := filepath.Join(s.Dir, "locks", Slug(model)+".lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", ErrCandidateBusy, model)
		}
		return nil, err
	}
	return func() error {
		return errors.Join(syscall.Flock(int(f.Fd()), syscall.LOCK_UN), f.Close())
	}, nil
}

// HasSample reports whether the Sample id is on disk.
func (s *Store) HasSample(id string) bool {
	if !ValidID(id) {
		return false
	}
	_, err := os.Stat(s.samplePath(id))
	return err == nil
}

// HasAnswer reports whether model answered the Sample id.
func (s *Store) HasAnswer(id, model string) bool {
	if !ValidID(id) {
		return false
	}
	_, err := os.Stat(s.answerPath(id, model))
	return err == nil
}

// PutSample writes a Sample, replacing the file of the same id.
func (s *Store) PutSample(x Sample) error {
	if !ValidID(x.ID) {
		return fmt.Errorf("sample %q: %w", x.ID, ErrBadID)
	}
	return s.put(s.samplePath(x.ID), x)
}

// PutAnswer writes model's answer to the Sample id, replacing an earlier one.
func (s *Store) PutAnswer(id string, a Answer) error {
	if !ValidID(id) {
		return fmt.Errorf("answer for sample %q: %w", id, ErrBadID)
	}
	return s.put(s.answerPath(id, a.Model), a)
}

func (s *Store) put(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(path, b, 0o644)
}

// Sample reads the Sample id; ok is false when there is none.
func (s *Store) Sample(id string) (x Sample, ok bool, err error) {
	if !ValidID(id) {
		return Sample{}, false, nil
	}
	b, err := os.ReadFile(s.samplePath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return Sample{}, false, nil
	}
	if err != nil {
		return Sample{}, false, err
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return Sample{}, false, fmt.Errorf("%s: %w", s.samplePath(id), err)
	}
	return x, true, nil
}

// Index reads every Sample by id order without its texts (Task, Start, Tail, Transcript and the reference's Text):
// what the tallies need, without decoding the transcripts.
func (s *Store) Index() ([]Sample, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "samples", "*.json"))
	if err != nil {
		return nil, err
	}
	out := make([]Sample, 0, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var h struct {
			ID            string `json:"id"`
			Role          string `json:"role"`
			Group         string `json:"group"`
			Project       string `json:"project"`
			Session       string `json:"session"`
			Entry         string `json:"entry"`
			ContextTokens int    `json:"context_tokens"`
			Reference     struct {
				Model      string  `json:"model"`
				CostUSD    float64 `json:"cost_usd"`
				Usage      Usage   `json:"usage"`
				DurationMS int64   `json:"duration_ms"`
			} `json:"reference"`
		}
		if err := json.Unmarshal(b, &h); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out = append(out, Sample{ID: h.ID, Role: h.Role, Group: h.Group, Project: h.Project, Session: h.Session, Entry: h.Entry, ContextTokens: h.ContextTokens,
			Reference: Answer{Model: h.Reference.Model, CostUSD: h.Reference.CostUSD, Usage: h.Reference.Usage,
				DurationMS: h.Reference.DurationMS}})
	}
	slices.SortFunc(out, func(a, b Sample) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// Answers reads every candidate's answer, by Sample id and model.
func (s *Store) Answers() (map[telemetry.VerdictKey]Answer, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "answers", "*.json"))
	if err != nil {
		return nil, err
	}
	out := make(map[telemetry.VerdictKey]Answer, len(paths))
	for _, p := range paths {
		id, _, ok := strings.Cut(filepath.Base(p), "__")
		if !ok {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var a Answer
		if err := json.Unmarshal(b, &a); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		out[telemetry.VerdictKey{Sample: id, Model: a.Model}] = a
	}
	return out, nil
}
