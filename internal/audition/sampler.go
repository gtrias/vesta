package audition

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// SampleOptions say which steps of omp's sessions to sample for one Role.
type SampleOptions struct {
	Role       string    // RoleDefault samples main sessions, RoleTask subagents' transcripts
	Reference  string    // provider/model whose steps are sampled
	Sessions   string    // omp's sessions directory
	N          int       // samples to pick, spread over the groups
	Days       int       // sessions older than this are left out
	Seed       uint64    // shuffles the candidates of each group
	Short      int       // a context below this many tokens is "short"
	MaxContext int       // steps with a longer context are skipped: candidates do not take them
	Now        time.Time // zero means now
}

// GroupReport is what Sample did with one group: the steps it found and the ones it picked.
type GroupReport struct {
	Group  string
	Steps  int
	Picked int
}

// SampleReport is the result of Sample.
type SampleReport struct {
	Groups []GroupReport // sorted by group
	Picked int
}

// sessionPath is a session JSONL of omp: a main session, or a subagent's transcript when task.
type sessionPath struct {
	path string
	task bool
}

// sessionPaths lists the main sessions (<sessions>/<project>/*.jsonl) and the subagents' transcripts
// (<sessions>/<project>/<session>/*.jsonl) written since cut.
func sessionPaths(sessions string, cut time.Time) ([]sessionPath, error) {
	var out []sessionPath
	for _, task := range []bool{false, true} {
		pattern := filepath.Join(sessions, "*", "*.jsonl")
		if task {
			pattern = filepath.Join(sessions, "*", "*", "*.jsonl")
		}
		paths, err := filepath.Glob(pattern)
		if err != nil {
			return nil, err
		}
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil && !fi.ModTime().Before(cut) {
				out = append(out, sessionPath{p, task})
			}
		}
	}
	return out, nil
}

// candidate is a step that may be sampled.
type candidate struct {
	path, entry string
	ctx         int
}

// SampleSessions picks steps the reference model took in omp's sessions, spread over their groups (tool or reply, short or
// long context, and the first steps after a manual switch to the reference), at most two per session, skipping steps
// already sampled, and writes them to store.
func (s *Store) SampleSessions(o SampleOptions) (SampleReport, error) {
	if o.Role != RoleDefault && o.Role != RoleTask {
		return SampleReport{}, fmt.Errorf("role %q: want %s or %s", o.Role, RoleDefault, RoleTask)
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	files, err := sessionPaths(o.Sessions, now.Add(-time.Duration(o.Days)*24*time.Hour))
	if err != nil {
		return SampleReport{}, err
	}
	learner := NewLearner()
	groups := map[string][]candidate{}
	tools := newCounter()
	for _, f := range files {
		path := f.path
		sess, err := loadSession(path)
		if err != nil {
			return SampleReport{}, err
		}
		sess.learn(learner, path)
		if f.task != (o.Role == RoleTask) {
			continue
		}
		for _, e := range sess.entries {
			m := e.Message
			if e.Type != "message" || m == nil || m.Role != "assistant" {
				continue
			}
			hasCall := false
			for _, b := range blocks(m.Content) {
				if b.Type == "toolCall" {
					tools.add(b.Name)
					hasCall = true
				}
			}
			if modelOf(m) != o.Reference || (m.StopReason != "stop" && m.StopReason != "toolUse") || renderStep(m) == "" {
				continue
			}
			ctx := contextTokens(m)
			if ctx < 2_000 || ctx > o.MaxContext {
				continue
			}
			var group string
			switch {
			case sess.afterSwitch(e, o.Reference):
				group = "after-switch"
			default:
				kind, length := "reply", "long"
				if hasCall {
					kind = "tool"
				}
				if ctx < o.Short {
					length = "short"
				}
				group = kind + "-" + length
			}
			groups[group] = append(groups[group], candidate{path, e.ID, ctx})
		}
	}
	if err := s.learnStore(learner); err != nil {
		return SampleReport{}, err
	}
	if err := s.SavePrices(learner); err != nil {
		return SampleReport{}, err
	}
	toolNames := strings.Join(tools.top(25), ", ")
	rng := rand.New(rand.NewPCG(o.Seed, o.Seed))
	per := (o.N + max(len(groups), 1) - 1) / max(len(groups), 1)
	var rep SampleReport
	names := make([]string, 0, len(groups))
	for g := range groups {
		names = append(names, g)
	}
	slices.Sort(names)
	for _, group := range names {
		cands := groups[group]
		rng.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
		perSession := map[string]int{}
		taken := 0
		for _, c := range cands {
			if taken >= per {
				break
			}
			// A step sampled before keeps its group and its verdicts.
			if perSession[c.path] >= 2 || s.HasSample(SampleID(c.path, c.entry)) {
				continue
			}
			perSession[c.path]++
			x, err := buildSample(o, c, group, toolNames)
			if err != nil {
				return rep, err
			}
			if err := s.PutSample(x); err != nil {
				return rep, err
			}
			taken++
		}
		rep.Groups = append(rep.Groups, GroupReport{Group: group, Steps: len(cands), Picked: taken})
		rep.Picked += taken
	}
	return rep, nil
}

// buildSample reads the session of c again and writes down the step as the judge will see it.
func buildSample(o SampleOptions, c candidate, group, toolNames string) (Sample, error) {
	sess, err := loadSession(c.path)
	if err != nil {
		return Sample{}, err
	}
	e := sess.byID[c.entry]
	before := sess.chain(e.ParentID)
	kept, summary := compacted(before)
	thinking := ""
	for i := len(before) - 1; i >= 0; i-- {
		if before[i].Type == "thinking_level_change" {
			thinking = before[i].ThinkingLevel
			break
		}
	}
	task := ""
	for i := len(kept) - 1; i >= 0; i-- {
		if m := kept[i].Message; kept[i].Type == "message" && m != nil && m.Role == "user" {
			task = lastRunes(textOf(m.Content), taskCap)
			break
		}
	}
	rel, err := filepath.Rel(o.Sessions, c.path)
	if err != nil {
		return Sample{}, err
	}
	m := e.Message
	transcript := render(kept, summary)
	return Sample{
		ID:            SampleID(c.path, c.entry),
		Role:          o.Role,
		Group:         group,
		Project:       strings.SplitN(filepath.ToSlash(rel), "/", 2)[0],
		Session:       c.path,
		Entry:         c.entry,
		ContextTokens: c.ctx,
		Thinking:      thinking,
		Tools:         toolNames,
		Task:          task,
		Start:         sessionStart(transcript),
		Tail:          render(kept[max(len(kept)-12, 0):], ""),
		Transcript:    transcript,
		Reference: Answer{
			Model:      modelOf(m),
			Text:       renderStep(m),
			CostUSD:    m.Usage.Cost.Total,
			Usage:      m.Usage,
			DurationMS: int64(m.Duration),
			TTFTMS:     int64(m.TTFT),
		},
	}, nil
}

// counter counts names and lists the most frequent first, the first seen first among equals.
type counter struct {
	n     map[string]int
	order []string
}

func newCounter() *counter { return &counter{n: map[string]int{}} }

func (c *counter) add(name string) {
	if c.n[name] == 0 {
		c.order = append(c.order, name)
	}
	c.n[name]++
}

func (c *counter) top(k int) []string {
	out := slices.Clone(c.order)
	slices.SortStableFunc(out, func(a, b string) int { return c.n[b] - c.n[a] })
	return out[:min(k, len(out))]
}
