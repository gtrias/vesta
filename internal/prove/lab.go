package prove

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
)

// Lab opens a session of the Registry lab for one recipe; Open returns once the lab has checked the recipe, so a
// recipe it refuses is refused before anything loads.
type Lab interface {
	Open(ctx context.Context, r cookbook.Recipe, l cookbook.Launch) (Session, error)
}

// Session runs the lab's gates against the engine at url, which requires key ("" for none). Close removes what Open
// set up.
type Session interface {
	Run(ctx context.Context, url, key string) (Outcome, error)
	Close() error
}

// Outcome is one lab run: the gates, its numbers, the proof the lab puts into a recipe and its run record.
type Outcome struct {
	Passed     bool
	Gates      string // the gates that passed, space-separated, as the proof says
	Failed     string // the gates the run record marks failed, space-separated
	TPS        float64
	Prefill    float64
	Served     string
	Proof      json.RawMessage // the proof object as lab.py writes it into a recipe, its log included
	Record     []byte          // the run record as lab.py wrote it
	RecordName string          // the run record's file name
}

// Registry runs lab/lab.py of the Registry clone whose registry/ directory is Dir (host.json's registry). The lab runs
// in a scratch worktree of that clone, so the recipe, frozen launch and run record it writes never land in the
// Registry vesta reads. The recipe's launch goes in as a frozen launch (lab.py renders frozen launches of every kind,
// but not Vesta's native engine profiles), under an id of its own so no Registry profile of the same name shadows it.
type Registry struct {
	Dir      string // the clone's registry/ directory
	Cookbook string // the Cookbook, for a card the Registry has no file for
	Python   string // the interpreter; "python3" when empty
}

const (
	registryURL = "https://github.com/sybil-solutions/local-ai-registry"
	// proveNeeds is what vesta prove asks of a Host beyond serving: nothing else in Vesta needs either (ADR 0016).
	proveNeeds = "vesta prove needs python3 and the Registry's lab/ (the whole local-ai-registry clone, not just registry/); " +
		"running recipes needs neither"
)

// labID is the id the recipe's launch has in the scratch Registry.
func labID(l cookbook.Launch) string { return "vesta-prove-" + l.ID }

// Open makes the scratch worktree, writes the frozen launch (and the card when the Registry lacks it) into it, and has
// the lab check the recipe with --dry-run.
func (g Registry) Open(ctx context.Context, r cookbook.Recipe, l cookbook.Launch) (Session, error) {
	dir, err := filepath.EvalSymlinks(g.Dir)
	if err != nil {
		return nil, fmt.Errorf("the Registry %s: %w", g.Dir, err)
	}
	root := filepath.Dir(dir)
	if _, err := os.Stat(filepath.Join(root, "lab", "lab.py")); err != nil {
		return nil, fmt.Errorf("the Registry clone %s has no lab/lab.py: %s (git clone %s)", root, proveNeeds, registryURL)
	}
	python := g.Python
	if python == "" {
		python = "python3"
	}
	if _, err := exec.LookPath(python); err != nil {
		return nil, fmt.Errorf("%s is not on the PATH: %s (install Python 3, or put its directory on the PATH vesta serve runs with)",
			python, proveNeeds)
	}
	tmp, err := os.MkdirTemp("", "vesta-prove-")
	if err != nil {
		return nil, err
	}
	s := &session{root: root, tmp: tmp, clone: filepath.Join(tmp, "clone"), python: python, recipe: r, engine: labID(l)}
	if err := git(ctx, root, "worktree", "add", "--detach", "--quiet", s.clone, "HEAD"); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	if err := s.prepare(ctx, l, g.Cookbook); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

type session struct {
	root, tmp, clone string // the clone, the scratch directory, and the worktree in it
	python           string
	recipe           cookbook.Recipe
	engine           string // the frozen launch's id
}

// prepare writes the frozen launch and the card into the worktree and runs the lab's --dry-run.
func (s *session) prepare(ctx context.Context, l cookbook.Launch, cookbookDir string) error {
	l.ID = s.engine
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(s.clone, "registry", "launches", s.engine+".json"), data); err != nil {
		return err
	}
	if err := s.card(cookbookDir); err != nil {
		return err
	}
	if out, err := s.lab(ctx, "", "http://127.0.0.1", "--dry-run"); err != nil {
		return fmt.Errorf("the lab refuses %s: %s", s.recipe.ID, lastLine(out, err))
	}
	return nil
}

// card copies the recipe's card from the Cookbook into the worktree when the Registry has no file for it.
func (s *session) card(cookbookDir string) error {
	name := s.recipe.Card + ".json"
	if found, _ := filepath.Glob(filepath.Join(s.clone, "registry", "cards", "*", name)); len(found) > 0 {
		return nil
	}
	found, _ := filepath.Glob(filepath.Join(cookbookDir, "cards", "*", name))
	if len(found) == 0 {
		return fmt.Errorf("card %s is in neither the Registry nor the Cookbook", s.recipe.Card)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		return err
	}
	vendor := filepath.Base(filepath.Dir(found[0]))
	return writeFile(filepath.Join(s.clone, "registry", "cards", vendor, name), data)
}

// Run runs the gates and reads the run record the lab wrote. A run whose gates fail is an Outcome, not an error; a lab
// that wrote no run record is an error with its last line.
func (s *session) Run(ctx context.Context, url, key string) (Outcome, error) {
	runs := filepath.Join(s.clone, "lab", "runs")
	before := records(runs)
	out, err := s.lab(ctx, key, url, "--gpu", s.recipe.Card)
	var name string
	for _, n := range records(runs) {
		if !slices.Contains(before, n) {
			name = n
		}
	}
	if name == "" {
		if err == nil {
			err = errors.New("no run record")
		}
		return Outcome{}, fmt.Errorf("the lab wrote no run record: %s", lastLine(out, err))
	}
	record, rerr := os.ReadFile(filepath.Join(runs, name))
	if rerr != nil {
		return Outcome{}, rerr
	}
	return outcome(name, record)
}

// lab runs lab.py try for the recipe against url, with the engine's key in LAB_API_KEY (never on argv), and returns
// its output.
func (s *session) lab(ctx context.Context, key, url string, extra ...string) ([]byte, error) {
	args := append([]string{filepath.Join(s.clone, "lab", "lab.py"), "try", s.recipe.Weights, "--model", s.recipe.Model,
		"--engine", s.engine, "--card", s.recipe.Card, "--on", "endpoint", "--endpoint", url}, extra...)
	cmd := exec.CommandContext(ctx, s.python, args...)
	cmd.Dir = s.clone
	cmd.Env = os.Environ()
	if key != "" {
		cmd.Env = append(cmd.Env, "LAB_API_KEY="+key)
	}
	return cmd.CombinedOutput()
}

// Close removes the worktree and the scratch directory.
func (s *session) Close() error {
	err := git(context.Background(), s.root, "worktree", "remove", "--force", s.clone)
	return errors.Join(err, os.RemoveAll(s.tmp))
}

// outcome reads a run record: whether it passed, its proof, and the gates its evidence marks failed. The proof gets
// the log lab.py adds when it writes the recipe: the run record's sha256, first 16 hex.
func outcome(name string, record []byte) (Outcome, error) {
	var run struct {
		Passed   bool            `json:"passed"`
		Proof    json.RawMessage `json:"proof"`
		Evidence struct {
			OK map[string]bool `json:"ok"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(record, &run); err != nil {
		return Outcome{}, fmt.Errorf("run record %s: %w", name, err)
	}
	var p struct {
		Gates   string   `json:"gates"`
		TPS     float64  `json:"tps"`
		Prefill *float64 `json:"prefill"`
		Served  *string  `json:"served"`
	}
	if err := json.Unmarshal(run.Proof, &p); err != nil {
		return Outcome{}, fmt.Errorf("run record %s: proof: %w", name, err)
	}
	sum := sha256.Sum256(bytes.TrimSuffix(record, []byte("\n")))
	proof, err := withMember(run.Proof, "log", "sha256:"+hex.EncodeToString(sum[:])[:16])
	if err != nil {
		return Outcome{}, fmt.Errorf("run record %s: proof: %w", name, err)
	}
	o := Outcome{Passed: run.Passed, Gates: p.Gates, TPS: p.TPS, Proof: proof, Record: record, RecordName: name}
	if p.Prefill != nil {
		o.Prefill = *p.Prefill
	}
	if p.Served != nil {
		o.Served = *p.Served
	}
	var failed []string
	for gate, ok := range run.Evidence.OK {
		if !ok {
			failed = append(failed, gate)
		}
	}
	slices.Sort(failed)
	o.Failed = strings.Join(failed, " ")
	return o, nil
}

// records lists the run record names in dir.
func records(dir string) []string {
	found, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for i, f := range found {
		found[i] = filepath.Base(f)
	}
	return found
}

// lastLine is the last non-empty line of a command's output, or its error when it printed nothing.
func lastLine(out []byte, err error) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last
	}
	if err != nil {
		return err.Error()
	}
	return "no output"
}

func git(ctx context.Context, dir string, args ...string) error {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
