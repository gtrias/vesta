package weights

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/cookbook"
)

// manifestFile is the manifest a fetch writes last into a store directory (spec 2026-12-03-weights-in-llos-store).
const manifestFile = ".vesta-weights.json"

// File is one verified file of a store directory, at its path in the repo. SHA256 is set for files Hugging Face keeps in
// LFS, GitSHA1 (the git blob hash) for the others.
type File struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256,omitempty"`
	GitSHA1 string `json:"gitsha1,omitempty"`
}

// Manifest says what a store directory holds: the files verified against the pinned commit, and the pattern sets
// (PatternKey) every matching file of which is verified. A nil set is the whole revision.
type Manifest struct {
	Repo     string     `json:"repo"`
	Revision string     `json:"revision"`
	Files    []File     `json:"files"`
	Complete [][]string `json:"complete"`
}

// PatternKey is the pattern set of a weights entry's files: sorted, nil for the whole revision.
func PatternKey(files cookbook.OneOrMany) []string {
	if len(files) == 0 {
		return nil
	}
	key := slices.Clone([]string(files))
	slices.Sort(key)
	return slices.Compact(key)
}

// Covers reports whether every file of the pattern set key is verified: the whole revision is complete, or each of
// key's patterns is in a complete set (a complete set verified every file of each pattern in it, so a subset is covered
// too). Only the whole revision covers a nil key.
func (m Manifest) Covers(key []string) bool {
	if slices.ContainsFunc(m.Complete, func(c []string) bool { return c == nil }) {
		return true
	}
	if key == nil {
		return false
	}
	return !slices.ContainsFunc(key, func(pat string) bool {
		return !slices.ContainsFunc(m.Complete, func(c []string) bool { return slices.Contains(c, pat) })
	})
}

// matches reports whether p, a path in the repo, is one of the pattern set key's files: it matches a pattern, or lies
// under a directory a pattern matches (an adapter's files name its directory, "vllm"). Patterns are Python's fnmatch,
// as the Registry's lab.py and huggingface_hub's allow_patterns read them: "*" crosses "/". A nil key matches every
// file.
func matches(key []string, p string) bool {
	if key == nil {
		return true
	}
	for _, pat := range key {
		re := fnmatch(pat)
		for dir := p; dir != "."; dir = path.Dir(dir) {
			if re.MatchString(dir) {
				return true
			}
		}
	}
	return false
}

// fnmatch compiles a Python fnmatch pattern: "*" is any run of characters, "?" one, "[...]" a set ("[!...]" its
// complement); anything else is itself. A set that is no valid class leaves the pattern to match only itself.
func fnmatch(pat string) *regexp.Regexp {
	rs := []rune(pat)
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(rs); i++ {
		switch c := rs[i]; c {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		case '[':
			end := slices.Index(rs[i+1:], ']')
			if end <= 0 {
				b.WriteString(`\[`)
				continue
			}
			set := string(rs[i+1 : i+1+end])
			if strings.HasPrefix(set, "!") {
				set = "^" + set[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(set, `\`, `\\`) + "]")
			i += end + 1
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile("^" + regexp.QuoteMeta(pat) + "$")
	}
	return re
}

// ReadManifest reads dir's manifest; ok is false when there is none.
func ReadManifest(dir string) (m Manifest, ok bool, err error) {
	b, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, false, nil
	}
	if err != nil {
		return Manifest{}, false, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, false, fmt.Errorf("%s: %w", filepath.Join(dir, manifestFile), err)
	}
	return m, true, nil
}

// WriteManifest writes dir's manifest through a temporary file, so a reader never sees half of one. Fetch writes it
// last; the devserver and tests write one for weights they lay out themselves.
func WriteManifest(dir string, m Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(dir, manifestFile)
	return atomicfile.Write(p, append(b, '\n'), 0o644)
}
