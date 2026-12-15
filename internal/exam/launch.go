package exam

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"

	"github.com/vestahq/vesta/internal/cookbook"
)

// LaunchDigest names the launch a candidate runs on: its recipe, engine and the launch's full pin, so a new quant or
// an engine bump changes it, and a saved report goes stale (Report.Stale). A candidate that is no Cookbook alias (a
// Provider model) has no launch and the digest names the model, with local false.
func LaunchDigest(cat *cookbook.Catalog, candidate string) (digest string, local bool, err error) {
	r, err := cat.Resolve(candidate, slices.Collect(maps.Keys(cat.Cards)))
	if err != nil {
		if errors.Is(err, cookbook.ErrNoRecipe) {
			return "model:" + candidate, false, nil
		}
		return "", false, err
	}
	pin, err := cat.PinOf(r.LaunchID())
	if err != nil {
		return "", false, err
	}
	sum := sha256.Sum256([]byte(r.ID + "\n" + r.Engine + "\n" + pin))
	return hex.EncodeToString(sum[:]), true, nil
}

// Subjects reads the saved reports of Exam e from the Cookbook at cookbookDir with their staleness and, for a Role with a Bar and a saved report of its reference, the Bar. digest gives a
// candidate's current launch digest, or "" when its launch is gone from this Host: only the Exam's hash can say then.
func Subjects(cookbookDir string, e Exam, digest func(candidate string) string) ([]Subject, error) {
	reps, err := LoadReports(cookbookDir, e.Name)
	if err != nil {
		return nil, err
	}
	bars, err := LoadBars(Path(cookbookDir, e.Name))
	if err != nil {
		return nil, err
	}
	out := make([]Subject, 0, len(reps))
	for _, r := range reps {
		s := Subject{Report: r, Stale: r.Stale(e.Hash, digest(r.Candidate))}
		if bar, ok := bars.Roles[r.Role]; ok && r.Reference != "" {
			s.Bar = &bar
			if i := slices.IndexFunc(reps, func(o Report) bool { return o.Role == r.Role && o.Candidate == r.Reference }); i >= 0 {
				s.Reference = &reps[i]
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// Repos lists the repos the Exercises of Exam name hold, once each, in the order they first appear.
func Repos(dir string, e Exam) ([]Repo, error) {
	var out []Repo
	for _, en := range e.Exercises {
		x, err := LoadExercise(dir, en.ID)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(out, func(r Repo) bool { return r.Path == x.Repo.Path }) {
			out = append(out, x.Repo)
		}
	}
	return out, nil
}
