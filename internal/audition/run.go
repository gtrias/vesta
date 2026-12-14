package audition

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
)

// systemPrompt is the candidate's system prompt: it writes the next assistant turn of the session its user message
// holds. %s is the tool names of the session.
const systemPrompt = "You are the assistant of an agentic coding session that the omp harness ran. The user message holds the " +
	"session so far. In the real session you had tools (among them: %s) and the harness ran them; here nothing runs. " +
	"Write ONLY your next assistant turn: what you would tell the user, and/or the tool calls you would make next, each " +
	"written as <tool_call name=\"TOOL\">{JSON arguments}</tool_call>. Stop after that turn and never invent tool results."

// Runner asks candidates for the next step of a Sample through `omp -p`, with omp's own logins.
type Runner struct {
	Omp     string        // omp's executable; "" means omp on PATH
	Timeout time.Duration // per call; 0 means none
}

// Ask has model write the next step of x. It runs omp from the temp directory with no tools, session, extensions or
// context files, the transcript as an attached file, and returns the last assistant message omp reports: its text,
// omp's own usage (tokens and cost) and its timings. An omp error, an aborted or empty answer, or a timeout is an error and no Answer.
func (r Runner) Ask(ctx context.Context, model string, x Sample) (Answer, error) {
	tools := x.Tools
	if tools == "" {
		tools = "read, bash, edit, find, grep"
	}
	f, err := os.CreateTemp("", "audition-"+x.ID+"-*.md")
	if err != nil {
		return Answer{}, err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(x.Transcript)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Answer{}, err
	}
	args := []string{"-p", "--model", model, "--no-tools", "--no-session", "--no-extensions", "--no-skills", "--no-rules",
		"--no-context-files", "--no-title", "--no-lsp", "--mode", "json", "--system-prompt", fmt.Sprintf(systemPrompt, tools)}
	if x.Thinking != "" {
		args = append(args, "--thinking", x.Thinking)
	}
	args = append(args, "@"+f.Name(), "Write your next assistant turn now.")
	if r.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.Timeout)
		defer cancel()
	}
	bin := r.Omp
	if bin == "" {
		bin = "omp"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = os.TempDir()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Answer{}, err
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return Answer{}, fmt.Errorf("omp: %w", err)
	}
	var last *message
	var tail []byte
	rd := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, rerr := rd.ReadBytes('\n')
		var ev struct {
			Type    string   `json:"type"`
			Message *message `json:"message"`
		}
		isEnd := bytes.Contains(line, []byte(`"message_end"`)) && json.Unmarshal(line, &ev) == nil
		if isEnd && ev.Type == "message_end" && ev.Message != nil && ev.Message.Role == "assistant" {
			last = ev.Message
		} else if len(line) > 0 {
			tail = append(tail, line...)
			tail = tail[max(len(tail)-2000, 0):]
		}
		if rerr != nil {
			break
		}
	}
	waitErr := cmd.Wait()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Answer{}, fmt.Errorf("timeout after %s", r.Timeout)
	}
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	if last == nil || last.StopReason == "error" || last.StopReason == "aborted" || renderStep(last) == "" {
		reason := ""
		if last != nil {
			reason = last.ErrorMessage
		}
		if reason == "" {
			reason = strings.TrimSpace(stderr.String())
			if reason == "" {
				reason = strings.TrimSpace(string(tail))
			}
			reason = lastRunes(reason, 2000)
		}
		if reason == "" {
			reason = fmt.Sprintf("%v, no answer", waitErr)
		}
		return Answer{}, errors.New(reason)
	}
	dur := int64(last.Duration)
	if dur == 0 {
		dur = time.Since(started).Milliseconds()
	}
	return Answer{Model: model, Text: renderStep(last), CostUSD: last.Usage.Cost.Total, Usage: last.Usage, DurationMS: dur, TTFTMS: int64(last.TTFT)}, nil
}

// Todo returns the Samples of role that model has not answered yet, by id, and how many Samples the Role has in all.
// role "" keeps every Role's.
func (s *Store) Todo(role, model string) (todo []Sample, total int, err error) {
	idx, err := s.Index()
	if err != nil {
		return nil, 0, err
	}
	for _, x := range idx {
		if role != "" && x.Role != role {
			continue
		}
		total++
		if !s.HasAnswer(x.ID, model) {
			todo = append(todo, x)
		}
	}
	return todo, total, nil
}

// Candidates are the models an Audition may have answer, as omp names them: each model of the Cookbook's Plans as
// provider/model, then vesta/<name> for each Alias and each Pool the Catalog knows. Sorted within each kind, no
// repeats.
func Candidates(cat *cookbook.Catalog) []string {
	var plans, local []string
	for _, p := range cat.Plans {
		for _, m := range p.Models {
			plans = append(plans, p.Provider+"/"+m)
		}
	}
	for a := range cat.Aliases {
		local = append(local, "vesta/"+a)
	}
	for n := range cat.Pools {
		local = append(local, "vesta/"+n)
	}
	slices.Sort(plans)
	slices.Sort(local)
	return append(slices.Compact(plans), slices.Compact(local)...)
}

// maxCandidatesShown is how many valid candidates CheckCandidate names in its refusal.
const maxCandidatesShown = 8

// CheckCandidate is nil when candidate is one of Candidates, else an error that lists some that are. When the
// candidate names a provider that has some, those come first, so a mistyped model id gets its siblings.
func CheckCandidate(cat *cookbook.Catalog, candidate string) error {
	valid := Candidates(cat)
	if slices.Contains(valid, candidate) {
		return nil
	}
	if len(valid) == 0 {
		return fmt.Errorf("candidate %s: the Cookbook has no Plans, Aliases or Pools to run it as", candidate)
	}
	if provider, _, ok := strings.Cut(candidate, "/"); ok {
		near := slices.DeleteFunc(slices.Clone(valid), func(v string) bool { return !strings.HasPrefix(v, provider+"/") })
		if len(near) > 0 {
			valid = near
		}
	}
	shown := valid[:min(len(valid), maxCandidatesShown)]
	list := strings.Join(shown, ", ")
	if more := len(valid) - len(shown); more > 0 {
		list += fmt.Sprintf(", and %d more", more)
	}
	return fmt.Errorf("candidate %s is neither a model of a Plan in plans.json nor vesta/<alias or Pool>; valid ones: %s", candidate, list)
}

// Estimate is what the steps of xs cost the reference, in API-equivalent $: what omp recorded for each. A candidate
// at the same prices would cost about as much.
func Estimate(xs []Sample) float64 {
	sum := 0.0
	for _, x := range xs {
		sum += x.Reference.CostUSD
	}
	return sum
}

// PlanOf is the name of the Plan that pays for candidate, a provider/model: the Plan whose Provider is the model's
// and whose Models contain it. ok is false for a model no Plan pays for, such as vesta/inkling.
func PlanOf(plans map[string]cookbook.Plan, candidate string) (name string, ok bool) {
	provider, model, found := strings.Cut(candidate, "/")
	if !found {
		return "", false
	}
	for _, n := range slices.Sorted(maps.Keys(plans)) {
		if p := plans[n]; p.Provider == provider && slices.Contains(p.Models, model) {
			return n, true
		}
	}
	return "", false
}

// Refusal says why candidate's Plan keeps an Audition from running now: the Plan is ahead of Pace (its models give
// way) or its ceiling is full (out). It is "" when the Audition may run, including for a candidate no Plan pays for.
func Refusal(plans map[string]cookbook.Plan, states []quota.PlanState, candidate string) string {
	name, ok := PlanOf(plans, candidate)
	if !ok {
		return ""
	}
	for _, s := range states {
		if s.Name == name && (s.Effect == quota.EffectGiveWay || s.Effect == quota.EffectOut) {
			return fmt.Sprintf("plan %s: %s (%s)", name, s.Effect, s.Why)
		}
	}
	return ""
}
