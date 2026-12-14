package exam

import (
	"context"
	"slices"
	"time"
)

// Options of Build.
type Options struct {
	Repos    []Repo
	Since    time.Time
	N        int
	Commands map[string]Commands // by Repo.Name; a repo with no entry detects them
	Timeout  time.Duration       // of each build or check command
	// Progress, when set, is told of each Candidate verified.
	Progress func(x Exercise, o Outcome)
}

// Result of Build.
type Result struct {
	Exercises  []Exercise
	Considered int
	Rejected   Reject
	Unverified Reject // Candidates dropped or sent to the judge while verifying
}

type bucket struct {
	repo  int
	kind  string
	queue []Candidate
}

// Build mines every repo and verifies Candidates, spread over repos and kinds, until N Exercises are made or none are
// left. In a bucket (repo and kind) Candidates with tests come first, then newest first.
func Build(ctx context.Context, o Options) (Result, error) {
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Minute
	}
	res := Result{Rejected: Reject{}, Unverified: Reject{}}
	var buckets []*bucket
	for i, r := range o.Repos {
		cands, rej, err := Mine(ctx, r, o.Since)
		if err != nil {
			return res, err
		}
		for k, v := range rej {
			res.Rejected[k] += v
			res.Considered += v
		}
		res.Considered += len(cands)
		byKind := map[string]*bucket{}
		for _, c := range cands {
			b := byKind[c.Kind]
			if b == nil {
				b = &bucket{repo: i, kind: c.Kind}
				byKind[c.Kind] = b
				buckets = append(buckets, b)
			}
			b.queue = append(b.queue, c)
		}
		for _, b := range byKind {
			slices.SortStableFunc(b.queue, func(a, c Candidate) int {
				return b2i(c.TestPatch != "") - b2i(a.TestPatch != "")
			})
		}
	}
	trees := map[int]*Tree{}
	defer func() {
		for _, t := range trees {
			t.Remove()
		}
	}()
	// Test-graded Exercises are what the Exam wants most, so first verify only Candidates that have tests, spread over
	// the repos and kinds; those whose check does not hold are kept as judge-graded fallbacks. Then fill up with the
	// judge-graded rest, in the same spread.
	var fallback []Exercise
	for _, phase := range []bool{true, false} {
		for len(res.Exercises) < o.N {
			progressed := false
			for _, b := range buckets {
				if len(res.Exercises) >= o.N {
					break
				}
				if len(b.queue) == 0 || (b.queue[0].TestPatch != "") != phase {
					continue
				}
				progressed = true
				c := b.queue[0]
				b.queue = b.queue[1:]
				t := trees[b.repo]
				if t == nil {
					var err error
					if t, err = Clone(ctx, c.Repo.Path, o.Timeout); err != nil {
						return res, err
					}
					trees[b.repo] = t
				}
				out, err := t.Verify(ctx, c, o.Commands[c.Repo.Name])
				if err != nil {
					return res, err
				}
				if out.Drop != "" {
					res.Unverified[out.Drop]++
					continue
				}
				if out.Note != "" {
					res.Unverified[out.Note]++
				}
				if phase && out.Exercise.Graded != GradedTests {
					fallback = append(fallback, out.Exercise)
					continue
				}
				res.Exercises = append(res.Exercises, out.Exercise)
				if o.Progress != nil {
					o.Progress(out.Exercise, out)
				}
			}
			if !progressed {
				break
			}
		}
		if !phase {
			break
		}
		if len(res.Exercises) < o.N {
			for _, x := range fallback {
				if len(res.Exercises) >= o.N {
					break
				}
				res.Exercises = append(res.Exercises, x)
				if o.Progress != nil {
					o.Progress(x, Outcome{Exercise: x})
				}
			}
		}
	}
	slices.SortFunc(res.Exercises, func(a, b Exercise) int { return cmpStr(a.ID, b.ID) })
	for i := range res.Exercises {
		res.Exercises[i].Heldout = i%2 == 1 // an exact half, fixed by the sorted ids
	}
	return res, nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
