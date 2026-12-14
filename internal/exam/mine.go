package exam

import (
	"context"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Limits of an Exercise worth building.
const (
	MinFiles    = 1
	MaxFiles    = 8
	MaxLines    = 300
	MinGoalText = 40
)

// Candidate is a merged commit that passed the filters, before it is verified.
type Candidate struct {
	Repo         Repo
	Merge        string
	Parent       string
	Kind         string
	Instructions string
	Reference    string
	TestFiles    []string
	TestPatch    string
	Files, Lines int
}

// runGit runs git in dir.
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errorsAs(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(out), nil
}

// GHBinary is gh, which names a squash commit's PR. Empty turns it off.
var GHBinary = "gh"

var (
	skipSubject = regexp.MustCompile(`(?i)^(revert\b|bump\b|chore\(deps|build\(deps|update dependenc|release\b|v?\d+\.\d+\.\d+|merge (branch|remote))`)
	prNumber    = regexp.MustCompile(`\(#(\d+)\)\s*$`)
	urlRe       = regexp.MustCompile(`https?://\S+`)
	mentionRe   = regexp.MustCompile(`(^|\s)@[A-Za-z0-9][A-Za-z0-9-]*`)
	trailerRe   = regexp.MustCompile(`(?im)^(co-authored-by|signed-off-by):.*$\n?`)
	ownDiffURL  = regexp.MustCompile(`/(commit|commits|pull|pulls|compare)/`)
)

var lockfiles = map[string]bool{"package-lock.json": true, "yarn.lock": true, "pnpm-lock.yaml": true, "go.sum": true,
	"Cargo.lock": true, "bun.lock": true, "bun.lockb": true, "poetry.lock": true, "uv.lock": true, "Gemfile.lock": true,
	"composer.lock": true, "flake.lock": true}

// excluded names the kind of file a change may not touch (vendored, lock, generated), or "".
func excluded(p string) string {
	base := path.Base(p)
	switch {
	case lockfiles[base]:
		return "lockfile"
	case strings.HasPrefix(p, "vendor/") || strings.Contains(p, "/vendor/") || strings.Contains(p, "node_modules/"):
		return "vendor"
	case strings.HasSuffix(p, ".pb.go"), strings.HasSuffix(p, "_gen.go"), strings.Contains(base, ".generated."),
		strings.HasPrefix(base, "zz_generated"), strings.HasSuffix(p, ".min.js"), strings.HasSuffix(p, ".snap"),
		strings.HasPrefix(p, "dist/"), strings.Contains(p, "/dist/"), strings.HasSuffix(p, ".map"):
		return "generated"
	}
	return ""
}

// IsTestFile reports whether p is a test file by name or directory.
func IsTestFile(p string) bool {
	base := path.Base(p)
	for _, suf := range []string{"_test.go", ".test.ts", ".test.tsx", ".test.js", ".test.jsx", ".test.mjs", ".spec.ts",
		".spec.tsx", ".spec.js", "_test.py", "_spec.rb", "_test.rb", "Test.java", "Tests.swift", "_test.rs"} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	if strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") {
		return true
	}
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if seg == "tests" || seg == "__tests__" {
			return true
		}
	}
	return false
}

// kindOf files a change: fix, feature, refactor or docs/config.
func kindOf(title string, files []string) string {
	docs := true
	for _, f := range files {
		switch strings.ToLower(path.Ext(f)) {
		case ".md", ".mdx", ".txt", ".json", ".yaml", ".yml", ".toml", ".ini", ".rst":
		default:
			docs = false
		}
	}
	t := strings.ToLower(title)
	switch {
	case docs:
		return KindDocs
	case regexp.MustCompile(`\b(fix|fixes|fixed|bug|crash|regression|repair|correct)`).MatchString(t):
		return KindFix
	case regexp.MustCompile(`\b(refactor|rename|move|extract|simplify|clean|split|merge|drop|remove|inline|deduplicate)`).MatchString(t):
		return KindRefactor
	}
	return KindFeature
}

// Reject counts why commits were left out.
type Reject map[string]int

// Mine lists the merged commits of the repo at path that pass the filters, newest first. Each commit on the first-parent
// line of HEAD is one merge: a merge commit or a squash commit. since zero means no age limit.
func Mine(ctx context.Context, repo Repo, since time.Time) ([]Candidate, Reject, error) {
	args := []string{"log", "--first-parent", "--format=%H%x1f%P%x1f%an%x1f%ae%x1f%s%x1f%b%x1e"}
	if !since.IsZero() {
		args = append(args, "--since="+since.Format(time.RFC3339))
	}
	out, err := runGit(ctx, repo.Path, args...)
	if err != nil {
		return nil, nil, err
	}
	rej := Reject{}
	var cands []Candidate
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimLeft(rec, "\n")
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\x1f", 6)
		if len(f) < 6 {
			continue
		}
		sha, parents, author, email, subject, body := f[0], strings.Fields(f[1]), f[2], f[3], f[4], strings.TrimSpace(f[5])
		c, why, err := consider(ctx, repo, sha, parents, author+" "+email, subject, body)
		if err != nil {
			return nil, nil, err
		}
		if why != "" {
			rej[why]++
			continue
		}
		cands = append(cands, c)
	}
	return cands, rej, nil
}

func consider(ctx context.Context, repo Repo, sha string, parents []string, who, subject, body string) (Candidate, string, error) {
	switch lw := strings.ToLower(who); {
	case len(parents) == 0:
		return Candidate{}, "root commit", nil
	case strings.Contains(lw, "[bot]") || strings.Contains(lw, "dependabot") || strings.Contains(lw, "renovate"):
		return Candidate{}, "bot", nil
	case skipSubject.MatchString(strings.TrimSpace(subject)):
		return Candidate{}, "revert, bump or release", nil
	}
	title, text := subject, strings.TrimSpace(subject+"\n\n"+body)
	if m := prNumber.FindStringSubmatch(subject); m != nil {
		if t, b, ok := pullRequest(ctx, repo.Path, m[1]); ok {
			title, text = t, strings.TrimSpace(t+"\n\n"+b)
		}
	}
	if len(strings.TrimSpace(trailerRe.ReplaceAllString(text, ""))) < MinGoalText {
		return Candidate{}, "no stated goal", nil
	}
	parent := parents[0]
	stat, err := runGit(ctx, repo.Path, "diff", "--numstat", "-z", parent, sha)
	if err != nil {
		return Candidate{}, "", err
	}
	files, lines, err := parseNumstat(stat)
	if err != nil {
		return Candidate{}, "", err
	}
	if len(files) < MinFiles || len(files) > MaxFiles {
		return Candidate{}, "files outside 1 to 8", nil
	}
	if lines > MaxLines {
		return Candidate{}, "over 300 lines", nil
	}
	var tests, src []string
	for _, p := range files {
		if why := excluded(p); why != "" {
			return Candidate{}, why, nil
		}
		if IsTestFile(p) {
			tests = append(tests, p)
		} else {
			src = append(src, p)
		}
	}
	if len(src) == 0 {
		return Candidate{}, "tests only", nil
	}
	if w, err := runGit(ctx, repo.Path, "diff", "-w", "--ignore-blank-lines", "--numstat", parent, sha); err != nil {
		return Candidate{}, "", err
	} else if strings.TrimSpace(w) == "" || onlyBinary(w) {
		return Candidate{}, "format only", nil
	}
	ref, err := runGit(ctx, repo.Path, append([]string{"diff", "--binary", parent, sha, "--"}, src...)...)
	if err != nil {
		return Candidate{}, "", err
	}
	c := Candidate{Repo: repo, Merge: sha, Parent: parent, Files: len(files), Lines: lines, Reference: ref,
		Kind: kindOf(title, files), Instructions: Strip(title, text, sha), TestFiles: tests}
	if len(tests) > 0 {
		if c.TestPatch, err = runGit(ctx, repo.Path, append([]string{"diff", "--binary", parent, sha, "--"}, tests...)...); err != nil {
			return Candidate{}, "", err
		}
	}
	return c, "", nil
}

func onlyBinary(numstat string) bool {
	for _, l := range strings.Split(strings.TrimSpace(numstat), "\n") {
		if !strings.HasPrefix(l, "-\t-\t") {
			return false
		}
	}
	return true
}

// parseNumstat reads `git diff --numstat -z`: the touched paths (a rename counts as its new path) and the lines
// added plus deleted.
func parseNumstat(z string) (files []string, lines int, err error) {
	parts := strings.Split(z, "\x00")
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if p == "" {
			continue
		}
		f := strings.SplitN(p, "\t", 3)
		if len(f) != 3 {
			return nil, 0, fmt.Errorf("unreadable numstat entry %q", p)
		}
		name := f[2]
		if name == "" { // rename: the next two entries are the old and new path
			if i+2 >= len(parts) {
				return nil, 0, fmt.Errorf("unreadable numstat rename %q", p)
			}
			name = parts[i+2]
			i += 2
		}
		for _, n := range f[:2] {
			if v, err := strconv.Atoi(n); err == nil {
				lines += v
			}
		}
		files = append(files, name)
	}
	return files, lines, nil
}

// pullRequest is the title and body of PR number n of the repo at dir, by gh, when it answers.
func pullRequest(ctx context.Context, dir, n string) (title, body string, ok bool) {
	if GHBinary == "" {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, GHBinary, "pr", "view", n, "--json", "title,body", "--template", "{{.title}}\x1f{{.body}}")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", "", false
	}
	t, b, found := strings.Cut(string(out), "\x1f")
	return strings.TrimSpace(t), strings.TrimSpace(b), found && strings.TrimSpace(t) != ""
}

// Strip is the instructions of an Exercise: the goal text without what points at the fix's own diff (its commit or PR
// links, the "(#N)" of the title), mentions and trailers.
func Strip(title, text, sha string) string {
	title = strings.TrimSpace(prNumber.ReplaceAllString(title, ""))
	text = trailerRe.ReplaceAllString(text, "")
	if i := strings.Index(text, "\n"); i >= 0 {
		text = title + text[i:]
	} else {
		text = title
	}
	text = urlRe.ReplaceAllStringFunc(text, func(u string) string {
		if ownDiffURL.MatchString(u) || (len(sha) >= 7 && strings.Contains(u, sha[:7])) {
			return ""
		}
		return u
	})
	text = mentionRe.ReplaceAllString(text, "$1")
	if len(sha) >= 7 {
		text = regexp.MustCompile(`\b`+sha[:7]+`[0-9a-f]*\b`).ReplaceAllString(text, "")
	}
	text = regexp.MustCompile(`[ \t]+\n`).ReplaceAllString(text, "\n")
	text = regexp.MustCompile(`\n{3,}`).ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}
