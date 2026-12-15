package exam

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/strictjson"
)

// Judge answers one prompt with a model's text. It is a model of another family than any candidate it grades.
type Judge interface {
	// Model is the judge as omp names it (provider/model, or vesta/ALIAS).
	Model() string
	// Ask returns the model's reply to prompt and what it cost in API-equivalent $. An error is a failed call (omp
	// missing, a timeout, an empty answer), not an invalid verdict.
	Ask(ctx context.Context, prompt string) (reply string, costUSD float64, err error)
}

// maxJudgedDiff is how much of a diff the judge is shown, in bytes.
const maxJudgedDiff = 48 << 10

const judgePrompt = `You grade one attempt at a software task. You are given the task, the reference solution (the change the
repository's owner actually made, which is one correct answer and not the only one) and the candidate's change.

Decide whether the candidate's change does what the task asks, in the repository's own style, without breaking
anything else. It need not match the reference line by line.

- accept: it does the task, and a maintainer would take it.
- partial: it does a real part of the task, or does it with a flaw a maintainer would have to fix.
- fail: it does not do the task, breaks something, or changes nothing relevant.

Answer with one JSON object and nothing else: {"verdict": "accept" | "partial" | "fail", "reason": "ONE sentence"}.

## Task

%s

## Reference solution

%s

## Candidate's change

%s
%s`

// judgeAsk is the prompt for attempt a of x; tests, when there is a check's result, is added so the judge knows what
// the check said.
func judgeAsk(x Exercise, a Attempt, tests *CheckResult) string {
	extra := ""
	if tests != nil {
		extra = "\n## The Exercise's check\n\nIt failed"
		if tests.Error != "" {
			extra += ": " + tests.Error
		}
		extra += ". A check can be wrong; judge the change on its merits.\n"
		if tests.Output != "" {
			extra += "\n" + tests.Output + "\n"
		}
	}
	return fmt.Sprintf(judgePrompt, x.Instructions, clipDiff(x.Reference), clipDiff(a.Diff), extra)
}

func clipDiff(diff string) string {
	if len(diff) <= maxJudgedDiff {
		return diff
	}
	return diff[:maxJudgedDiff] + "\n[diff cut here: it is longer than " + fmt.Sprint(maxJudgedDiff>>10) + " KiB]\n"
}

// parseVerdict reads the judge's reply: a JSON object with a verdict that is one of the three words and a reason. A
// code fence or words around the object are tolerated.
func parseVerdict(reply string) (verdict, reason string, err error) {
	i, j := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	if i < 0 || j < i {
		return "", "", errors.New("no JSON object")
	}
	var v struct {
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
	}
	if err := strictjson.Decode([]byte(reply[i:j+1]), &v); err != nil {
		return "", "", err
	}
	v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
	switch v.Verdict {
	case VerdictAccept, VerdictPartial, VerdictFail:
	default:
		return "", "", fmt.Errorf("verdict %q is not accept, partial or fail", v.Verdict)
	}
	v.Reason = strings.TrimSpace(v.Reason)
	if v.Reason == "" {
		return "", "", errors.New("no reason")
	}
	return v.Verdict, v.Reason, nil
}

// judge asks g.Judge for the verdict on a, once more when the answer is invalid, then gives VerdictUngraded.
func (g Grader) judge(ctx context.Context, x Exercise, a Attempt, tests *CheckResult) (Verdict, error) {
	v := Verdict{Model: g.Judge.Model()}
	prompt := judgeAsk(x, a, tests)
	var last string
	for try := 0; try < 2; try++ {
		reply, cost, err := g.Judge.Ask(ctx, prompt)
		v.CostUSD += cost
		if err != nil {
			return v, fmt.Errorf("judge %s: %w", v.Model, err)
		}
		verdict, reason, perr := parseVerdict(reply)
		if perr == nil {
			v.Verdict, v.Reason, v.Retried = verdict, reason, try > 0
			return v, nil
		}
		last = strings.TrimSpace(reply)
		if len(last) > 300 {
			last = last[:300] + "..."
		}
	}
	v.Verdict, v.Retried, v.Invalid = VerdictUngraded, true, last
	return v, nil
}

// OmpJudge asks a model through `omp -p`, with omp's own logins and no tools, session, extensions or context files.
type OmpJudge struct {
	Omp     string        // omp's executable; "" means omp on PATH
	Name    string        // the model, as omp names it
	Timeout time.Duration // per call; 0 means none
}

// Model implements Judge.
func (j OmpJudge) Model() string { return j.Name }

const judgeSystem = "You are a strict, fair reviewer of code changes. You read what you are given and answer in the format asked, with nothing else."

// ompMessage is the part of an omp message that the judge reads.
type ompMessage struct {
	Role       string `json:"role"`
	StopReason string `json:"stopReason"`
	Error      string `json:"errorMessage"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage struct {
		Cost struct {
			Total float64 `json:"total"`
		} `json:"cost"`
	} `json:"usage"`
}

// Ask implements Judge. The prompt is attached as a file, so a long diff does not hit the argument limit.
func (j OmpJudge) Ask(ctx context.Context, prompt string) (string, float64, error) {
	f, err := os.CreateTemp("", "exam-judge-*.md")
	if err != nil {
		return "", 0, err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(prompt)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	if j.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, j.Timeout)
		defer cancel()
	}
	bin := j.Omp
	if bin == "" {
		bin = "omp"
	}
	cmd := exec.CommandContext(ctx, bin, "-p", "--model", j.Name, "--no-tools", "--no-session", "--no-extensions",
		"--no-skills", "--no-rules", "--no-context-files", "--no-title", "--no-lsp", "--mode", "json",
		"--system-prompt", judgeSystem, "@"+f.Name(), "Give your verdict now.")
	cmd.Dir = os.TempDir()
	var stderr tail
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", 0, err
	}
	if err := cmd.Start(); err != nil {
		return "", 0, fmt.Errorf("omp: %w", err)
	}
	var last *ompMessage
	rd := bufio.NewReaderSize(stdout, 1<<20)
	for {
		line, rerr := rd.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"message_end"`)) {
			var ev struct {
				Type    string      `json:"type"`
				Message *ompMessage `json:"message"`
			}
			if json.Unmarshal(line, &ev) == nil && ev.Type == "message_end" && ev.Message != nil && ev.Message.Role == "assistant" {
				last = ev.Message
			}
		}
		if rerr != nil {
			break
		}
	}
	waitErr := cmd.Wait()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", 0, fmt.Errorf("timeout after %s", j.Timeout)
	case ctx.Err() != nil:
		return "", 0, ctx.Err()
	}
	if last == nil || last.StopReason == "error" || last.StopReason == "aborted" {
		reason := stderr.String()
		if last != nil && last.Error != "" {
			reason = last.Error
		}
		if reason == "" {
			reason = fmt.Sprintf("%v, no answer", waitErr)
		}
		return "", 0, errors.New(reason)
	}
	var text strings.Builder
	for _, c := range last.Content {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	return text.String(), last.Usage.Cost.Total, nil
}
