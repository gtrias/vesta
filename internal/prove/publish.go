package prove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
)

// GitHub is what publish needs of GitHub; GH runs the gh CLI.
type GitHub interface {
	// Repo returns the clone's upstream ("owner/repo") and its default branch.
	Repo(ctx context.Context, clone string) (upstream, base string, err error)
	// Fork forks upstream into the signed-in account (an existing fork is reused) and returns it as "owner/repo".
	Fork(ctx context.Context, upstream string) (string, error)
	// Push pushes the checkout's HEAD to branch in fork.
	Push(ctx context.Context, dir, fork, branch string) error
	// PR opens a pull request on upstream from head ("owner:branch") into base and returns its URL.
	PR(ctx context.Context, upstream, head, base, title, body string) (string, error)
}

// Publisher copies a proven Cookbook recipe into a fork of the Registry and opens the pull request (ADR 0001), or, for
// the owner's own Registry (Direct), into a branch of it. What
// it sends is what the Registry's CI reads: the recipe's launch as a frozen launch of the Registry's format, the
// recipe naming it with no settings, its proofs, and the card when the Registry has none; lab.py check must accept them
// before anything is pushed.
type Publisher struct {
	Registry string // the clone's registry/ directory (a Registry of host.json)
	// Direct sends the branch to the clone's own repository instead of a fork of it: the Registry is the owner's own
	// (host.json's role "own"), one they may push to.
	Direct   bool
	Cookbook string
	GitHub   GitHub
	Python   string // "python3" when empty
	Now      func() time.Time
}

// Published is what publish sent, or with DryRun would send.
type Published struct {
	Recipe string            `json:"recipe"` // the recipe's path in the Registry
	Launch string            `json:"launch"` // the frozen launch's path in the Registry
	Files  map[string]string `json:"files"`  // each file sent, by path
	Branch string            `json:"branch"`
	URL    string            `json:"url"` // the pull request; "" on a dry run
}

// ErrNotPublishable wraps the reason a recipe cannot go to the Registry.
var ErrNotPublishable = errors.New("cannot publish")

// Run publishes r. dryRun stops after lab.py check: nothing is forked, pushed or opened.
func (p Publisher) Run(ctx context.Context, r cookbook.Recipe, l cookbook.Launch, card cookbook.Card, dryRun bool) (Published, error) {
	if err := publishable(r, l); err != nil {
		return Published{}, fmt.Errorf("%w %s: %w", ErrNotPublishable, r.ID, err)
	}
	proofs, err := p.proofs(r)
	if err != nil {
		return Published{}, err
	}
	dir, err := filepath.EvalSymlinks(p.Registry)
	if err != nil {
		return Published{}, err
	}
	root := filepath.Dir(dir)
	if _, err := os.Stat(filepath.Join(root, "lab", "lab.py")); err != nil {
		return Published{}, fmt.Errorf("the Registry clone %s has no lab/lab.py: publish checks with the Registry's lab", root)
	}
	upstream, base := "", "HEAD"
	if !dryRun {
		if upstream, base, err = p.GitHub.Repo(ctx, root); err != nil {
			return Published{}, err
		}
		if err := git(ctx, root, "fetch", "--quiet", "origin", base); err != nil {
			return Published{}, err
		}
		base = "origin/" + strings.TrimPrefix(base, "origin/")
	}
	tmp, err := os.MkdirTemp("", "vesta-publish-")
	if err != nil {
		return Published{}, err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "clone")
	if err := git(ctx, root, "worktree", "add", "--detach", "--quiet", work, base); err != nil {
		return Published{}, err
	}
	defer func() { _ = git(context.Background(), root, "worktree", "remove", "--force", work) }()

	pub, err := p.write(ctx, work, r, l, card, proofs)
	if err != nil || dryRun {
		return pub, err
	}
	fork := upstream
	if !p.Direct {
		if fork, err = p.GitHub.Fork(ctx, upstream); err != nil {
			return pub, err
		}
	}
	title := fmt.Sprintf("%s on %s: %s %dk, proved with Vesta", r.Model, r.Card, l.Engine, l.Ctx/1024)
	if err := git(ctx, work, "add", "--", "registry"); err != nil {
		return pub, err
	}
	if err := git(ctx, work, "commit", "--quiet", "-m", title); err != nil {
		return pub, err
	}
	pub.Branch = "vesta-" + strings.ReplaceAll(r.Short(), ".", "-") + "-" + p.Now().Format("20060102")
	if err := p.GitHub.Push(ctx, work, fork, pub.Branch); err != nil {
		return pub, err
	}
	owner, _, _ := strings.Cut(fork, "/")
	body := fmt.Sprintf("Proved on the owner's %s with Vesta (`vesta prove`: the Deployment started on the card, then "+
		"`lab.py try --on endpoint` against it).\n\n- recipe: `%s`\n- frozen launch: `%s`\n", r.Card, pub.Recipe, pub.Launch)
	pub.URL, err = p.GitHub.PR(ctx, upstream, owner+":"+pub.Branch, strings.TrimPrefix(base, "origin/"), title, body)
	return pub, err
}

// publishable says why r and its launch cannot go to the Registry: a recipe there is the six fields lab.py reads (no
// LoRA adapter) with a proof first in its list (a Draft vesta prove passed qualifies; lab.py check then wants all six
// gates in it), and its launch must run on someone else's machine, so it names no file on this Host.
func publishable(r cookbook.Recipe, l cookbook.Launch) error {
	switch {
	case r.Source != "cookbook":
		return errors.New("it is not a Cookbook recipe")
	case len(r.Proof) == 0 || r.Proof[0].Withdrawn:
		return errors.New("it has no proof: vesta prove it first")
	case r.Adapter != nil:
		return errors.New("its LoRA adapter is Vesta's own and not in the Registry's recipe format")
	case l.Kind == "host" && !strings.HasPrefix(l.Install, "https://"):
		return fmt.Errorf("its engine is installed from %q, which no other machine has", l.Install)
	case l.Kind != "host" && (strings.HasPrefix(l.Image, "localhost") || strings.HasPrefix(l.Image, "127.0.0.1")):
		return fmt.Errorf("its image %s is in this Host's own registry", l.Image)
	case l.Config != nil && l.Config.File != "" && l.Config.Text == "":
		return errors.New("its config file is not inline")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, a := range append(append(append([]string{}, l.Command...), l.Args...), l.Entrypoint...) {
			if strings.Contains(a, home) {
				return fmt.Errorf("its launch names %s, a path on this Host", a)
			}
		}
	}
	return nil
}

// proofs reads the newest proof of r's Cookbook file, as written, as the one-proof list the Registry gets: its CI reads
// only the first, and a recipe there must stay under 1024 bytes.
func (p Publisher) proofs(r cookbook.Recipe) (json.RawMessage, error) {
	file, err := os.ReadFile(filepath.Join(p.Cookbook, filepath.FromSlash(r.Path)))
	if err != nil {
		return nil, err
	}
	_, vals, err := members(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", r.Path, err)
	}
	var list []json.RawMessage
	if err := json.Unmarshal(vals["proof"], &list); err != nil || len(list) == 0 {
		return nil, fmt.Errorf("%s: no proof list", r.Path)
	}
	var buf bytes.Buffer
	buf.WriteByte('[')
	if err := json.Compact(&buf, list[0]); err != nil {
		return nil, err
	}
	buf.WriteByte(']')
	return buf.Bytes(), nil
}

// write puts the frozen launch, the card the Registry lacks and the recipe into the worktree, the recipe's engine
// pinned by lab.py itself, then runs lab.py check and refuses on any finding about them.
func (p Publisher) write(ctx context.Context, work string, r cookbook.Recipe, l cookbook.Launch, card cookbook.Card,
	proofs json.RawMessage) (Published, error) {
	pub := Published{Files: map[string]string{}}
	put := func(rel string, data []byte) error {
		pub.Files[rel] = string(data)
		return writeFile(filepath.Join(work, filepath.FromSlash(rel)), data)
	}
	id := strings.ReplaceAll(r.Short(), ".", "-") + "-" + r.Card
	launch, err := registryLaunch(id, l)
	if err != nil {
		return pub, err
	}
	pub.Launch = "registry/launches/" + id + ".json"
	if err := put(pub.Launch, launch); err != nil {
		return pub, err
	}
	if found, _ := filepath.Glob(filepath.Join(work, "registry", "cards", "*", r.Card+".json")); len(found) == 0 {
		data, err := os.ReadFile(filepath.Join(p.Cookbook, "cards", card.Vendor, r.Card+".json"))
		if err != nil {
			return pub, fmt.Errorf("card %s: %w", r.Card, err)
		}
		if err := put("registry/cards/"+card.Vendor+"/"+r.Card+".json", data); err != nil {
			return pub, err
		}
	}
	python := p.Python
	if python == "" {
		python = "python3"
	}
	lab := filepath.Join(work, "lab", "lab.py")
	dry := exec.CommandContext(ctx, python, lab, "try", r.Weights, "--model", r.Model, "--engine", id, "--card", r.Card,
		"--on", "endpoint", "--endpoint", "http://127.0.0.1", "--dry-run")
	dry.Dir = work
	var stderr bytes.Buffer
	dry.Stderr = &stderr
	out, err := dry.Output()
	if err != nil {
		return pub, fmt.Errorf("the lab refuses %s: %s", r.ID, lastLine(stderr.Bytes(), err))
	}
	var plan struct {
		Recipe struct {
			Model   string          `json:"model"`
			Weights string          `json:"weights"`
			Engine  string          `json:"engine"`
			Set     json.RawMessage `json:"set"`
			Card    string          `json:"card"`
		} `json:"recipe"`
	}
	if err := json.Unmarshal(out, &plan); err != nil {
		return pub, fmt.Errorf("the lab's dry run: %w", err)
	}
	recipe, err := encodeMembers([]string{"model", "weights", "engine", "set", "card", "proof"}, map[string]json.RawMessage{
		"model": jsonString(plan.Recipe.Model), "weights": jsonString(plan.Recipe.Weights),
		"engine": jsonString(plan.Recipe.Engine), "set": plan.Recipe.Set, "card": jsonString(plan.Recipe.Card),
		"proof": proofs})
	if err != nil {
		return pub, err
	}
	pub.Recipe = fmt.Sprintf("registry/recipes/%s/%s/%s.%s.%dk.json", card.Vendor, r.Card, r.Model, l.Engine, l.Ctx/1024)
	if err := put(pub.Recipe, append(recipe, '\n')); err != nil {
		return pub, err
	}
	check := exec.CommandContext(ctx, python, lab, "check")
	check.Dir = work
	report, _ := check.CombinedOutput() // the Registry's own recipes may fail it too: only findings about ours count
	var findings []string
	for _, line := range strings.Split(string(report), "\n") {
		if strings.Contains(line, pub.Recipe) || strings.Contains(line, pub.Launch) {
			findings = append(findings, strings.TrimSpace(line))
		}
	}
	if len(findings) > 0 {
		return pub, fmt.Errorf("lab.py check refuses it: %s", strings.Join(findings, "; "))
	}
	return pub, nil
}

// registryLaunch writes l as a frozen launch of the Registry's format under id: only the members lab.py reads, none
// of Vesta's own (api_key, nix, cache).
func registryLaunch(id string, l cookbook.Launch) ([]byte, error) {
	type host struct {
		ID      string             `json:"id"`
		Kind    string             `json:"kind"`
		Engine  string             `json:"engine"`
		Backend string             `json:"backend"`
		Install string             `json:"install"`
		Command []string           `json:"command"`
		Env     map[string]string  `json:"env,omitempty"`
		Port    int                `json:"port"`
		Weights []cookbook.Weights `json:"weights"`
		Ctx     int                `json:"ctx"`
		Seqs    int                `json:"seqs"`
		Vision  bool               `json:"vision"`
	}
	type config struct {
		At   string `json:"at"`
		Text string `json:"text"`
	}
	type container struct {
		ID         string             `json:"id"`
		Engine     string             `json:"engine"`
		Backend    string             `json:"backend"`
		Image      string             `json:"image"`
		Entrypoint []string           `json:"entrypoint,omitempty"`
		Args       []string           `json:"args"`
		Env        map[string]string  `json:"env,omitempty"`
		Port       int                `json:"port"`
		Shm        string             `json:"shm,omitempty"`
		Weights    []cookbook.Weights `json:"weights"`
		Config     *config            `json:"config,omitempty"`
		Ctx        int                `json:"ctx"`
		Seqs       int                `json:"seqs"`
		Vision     bool               `json:"vision"`
	}
	var v any
	if l.Kind == "host" {
		v = host{id, "host", l.Engine, l.Backend, l.Install, l.Command, l.Env, l.Port, l.Weights, l.Ctx, l.Seqs, l.Vision}
	} else {
		c := container{ID: id, Engine: l.Engine, Backend: l.Backend, Image: l.Image, Entrypoint: l.Entrypoint, Args: l.Args,
			Env: l.Env, Port: l.Port, Shm: l.Shm, Weights: l.Weights, Ctx: l.Ctx, Seqs: l.Seqs, Vision: l.Vision}
		if l.Config != nil {
			c.Config = &config{At: l.Config.At, Text: l.Config.Text}
		}
		v = c
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return buf.Bytes(), err
}

func jsonString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// GH is GitHub through the gh CLI, signed in as the user.
type GH struct{}

func (GH) Repo(ctx context.Context, clone string) (string, string, error) {
	out, err := gh(ctx, clone, "repo", "view", "--json", "nameWithOwner,defaultBranchRef",
		"--jq", `.nameWithOwner + " " + .defaultBranchRef.name`)
	if err != nil {
		return "", "", err
	}
	upstream, base, ok := strings.Cut(out, " ")
	if !ok || upstream == "" || base == "" {
		return "", "", fmt.Errorf("gh repo view: %q", out)
	}
	return upstream, base, nil
}

func (GH) Fork(ctx context.Context, upstream string) (string, error) {
	if _, err := gh(ctx, "", "repo", "fork", upstream, "--clone=false", "--remote=false"); err != nil {
		return "", err
	}
	login, err := gh(ctx, "", "api", "user", "--jq", ".login")
	if err != nil {
		return "", err
	}
	_, name, _ := strings.Cut(upstream, "/")
	return login + "/" + name, nil
}

// Push pushes with gh's token as git's credential, whatever credential helper git has.
func (GH) Push(ctx context.Context, dir, fork, branch string) error {
	return git(ctx, dir, "-c", "credential.helper=", "-c", "credential.helper=!gh auth git-credential",
		"push", "--quiet", "https://github.com/"+fork+".git", "HEAD:refs/heads/"+branch)
}

func (GH) PR(ctx context.Context, upstream, head, base, title, body string) (string, error) {
	return gh(ctx, "", "pr", "create", "--repo", upstream, "--head", head, "--base", base, "--title", title, "--body", body)
}

func gh(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("gh %s: %w: %s", strings.Join(args[:2], " "), err, strings.TrimSpace(string(out)))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(lines[len(lines)-1]), nil
}
