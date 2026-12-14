// Package migrate moves a Host's files from the names llamOS used to Vesta's (kata pm3z, spec
// 2026-12-09-rename-to-vesta-design): the config, data and state directories, the markers in run and store
// directories, the absolute paths that files and symlinks hold, and the audition records that name the provider. Each
// old directory is left as a symlink to the new one, so paths written by programs this package does not know (Python
// virtualenvs, Nix's indirect roots, wrapper scripts) still resolve. Every step is written to a journal as it is done,
// and Reverse undoes them from it. The package goes once every Host has moved.
package migrate

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"

	_ "modernc.org/sqlite"
)

// OldName and NewName are the directory names under each XDG base.
const (
	OldName = "llamos"
	NewName = "vesta"
)

// JournalFile is the journal's name in the new state directory.
const JournalFile = "migrated.json"

// backupSuffix names the copy of a rewritten file, kept next to it for Reverse.
const backupSuffix = ".pre-vesta"

// Dirs are the new config, data and state directories; the old ones are their siblings named OldName. Store is the
// store host.json names, walked for markers when it lies outside the data directory ("" when it does not).
type Dirs struct{ Config, Data, State, Store string }

// Step is one change, in the order it is applied. Paths after a move are the new ones.
type Step struct {
	// Kind is move (a directory From to To), link (a symlink at Path pointing to To), rename (a file From to To),
	// relink (the symlink at Path from target From to To), rewrite (the old directory paths in the file at Path,
	// its previous content kept at Backup), answer (an audition answer renamed From to To and its model's provider
	// renamed) or verdicts (the provider renamed in the verdicts of the telemetry database at Path).
	Kind   string `json:"kind"`
	Path   string `json:"path,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Backup string `json:"backup,omitempty"`
}

func (s Step) String() string {
	switch s.Kind {
	case "move", "rename", "answer":
		return fmt.Sprintf("%-8s %s -> %s", s.Kind, s.From, s.To)
	case "link":
		return fmt.Sprintf("%-8s %s -> %s", s.Kind, s.Path, s.To)
	case "relink":
		return fmt.Sprintf("%-8s %s: %s -> %s", s.Kind, s.Path, s.From, s.To)
	default:
		return fmt.Sprintf("%-8s %s", s.Kind, s.Path)
	}
}

// pair is an old directory and the new one it becomes.
type pair struct{ old, new string }

func pairs(d Dirs) []pair {
	// The state directory moves first: the journal lives there, so it exists from the first step on.
	var out []pair
	for _, n := range []string{d.State, d.Config, d.Data} {
		out = append(out, pair{filepath.Join(filepath.Dir(n), OldName), n})
	}
	return out
}

// Plan returns the steps that move the Host at d, without changing anything. It refuses when a daemon answers on
// either control socket, when the Host already moved (a journal exists) or when a new directory already exists.
func Plan(d Dirs) ([]Step, error) {
	if _, err := os.Lstat(filepath.Join(d.State, JournalFile)); err == nil {
		return nil, fmt.Errorf("this Host already moved (%s exists); vesta migrate --reverse undoes it", filepath.Join(d.State, JournalFile))
	}
	ps := pairs(d)
	if err := refuseRunning(ps); err != nil {
		return nil, err
	}
	var moves, rest []Step
	for _, p := range ps {
		fi, err := os.Lstat(p.old)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", p.old)
		}
		if _, err := os.Lstat(p.new); err == nil {
			return nil, fmt.Errorf("%s and %s both exist; move or remove one by hand", p.old, p.new)
		}
		moves = append(moves, Step{Kind: "move", From: p.old, To: p.new}, Step{Kind: "link", Path: p.old, To: p.new})
		steps, err := scan(p, ps)
		if err != nil {
			return nil, err
		}
		rest = append(rest, steps...)
	}
	if d.Store != "" && !inside(d.Store, ps) {
		steps, err := scan(pair{d.Store, d.Store}, ps)
		if err != nil {
			return nil, err
		}
		rest = append(rest, steps...)
	}
	for _, p := range ps {
		if p.new == d.State {
			if _, err := os.Stat(filepath.Join(p.old, "telemetry.db")); err == nil {
				rest = append(rest, Step{Kind: "verdicts", Path: filepath.Join(p.new, "telemetry.db")})
			}
		}
	}
	return append(moves, rest...), nil
}

// refuseRunning returns an error when a daemon answers on the control socket of either state directory.
func refuseRunning(ps []pair) error {
	for _, p := range ps {
		for _, dir := range []string{p.old, p.new} {
			sock := filepath.Join(dir, "control.sock")
			c, err := net.DialTimeout("unix", sock, time.Second)
			if err == nil {
				c.Close()
				return fmt.Errorf("a daemon answers on %s: stop llos.service (or vesta.service) first", sock)
			}
		}
	}
	return nil
}

func inside(path string, ps []pair) bool {
	for _, p := range ps {
		if path == p.old || strings.HasPrefix(path, p.old+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// moved maps a path under an old directory to the same path under the new one.
func moved(path string, ps []pair) string {
	for _, p := range ps {
		if path == p.old {
			return p.new
		}
		if rel, ok := strings.CutPrefix(path, p.old+string(filepath.Separator)); ok {
			return filepath.Join(p.new, rel)
		}
	}
	return path
}

var markers = map[string]string{
	".llamos-install.json": ".vesta-install.json",
	".llamos-weights.json": ".vesta-weights.json",
}

// scan walks p.old without following symlinks and returns the steps its content needs, in new paths. A directory it
// may not read (an engine's cache written by root inside a container) is skipped: the move takes it along whole, and
// nothing in it is ours to rename.
func scan(p pair, ps []pair) ([]Step, error) {
	var out []Step
	answers := filepath.Join(p.old, "auditions", "answers")
	err := filepath.WalkDir(p.old, func(path string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrPermission) && path != p.old {
			return filepath.SkipDir
		}
		if err != nil {
			return err
		}
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(target) && inside(target, ps) {
				out = append(out, Step{Kind: "relink", Path: moved(path, ps), From: target, To: moved(target, ps)})
			}
		case e.IsDir():
		case markers[e.Name()] != "":
			out = append(out, Step{Kind: "rename", From: moved(path, ps), To: filepath.Join(moved(filepath.Dir(path), ps), markers[e.Name()])})
		case filepath.Dir(path) == answers && strings.Contains(e.Name(), "__"+OldName):
			to := strings.Replace(e.Name(), "__"+OldName, "__"+NewName, 1)
			out = append(out, Step{Kind: "answer", From: moved(path, ps), To: filepath.Join(moved(answers, ps), to)})
		case filepath.Dir(path) == p.old && filepath.Ext(path) == ".json":
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if names(b, ps) {
				np := moved(path, ps)
				out = append(out, Step{Kind: "rewrite", Path: np, Backup: np + backupSuffix})
			}
		}
		return nil
	})
	return out, err
}

// names reports whether b names an old directory.
func names(b []byte, ps []pair) bool {
	for _, p := range ps {
		if bytes.Contains(b, []byte(p.old)) {
			return true
		}
	}
	return false
}

// Apply does steps in order, writing each one to the journal in d's state directory once it is done. On an error it
// stops and returns it; the journal then holds what was done, for Reverse.
func Apply(d Dirs, steps []Step) error {
	ps := pairs(d)
	journal := filepath.Join(d.State, JournalFile)
	var done []Step
	for _, s := range steps {
		if err := apply(s, ps); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
		done = append(done, s)
		if err := writeJournal(journal, done); err != nil {
			return err
		}
	}
	return nil
}

func writeJournal(path string, steps []Step) error {
	b, err := json.MarshalIndent(steps, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, append(b, '\n'), 0o600)
}

func apply(s Step, ps []pair) error {
	switch s.Kind {
	case "move", "rename":
		if err := os.MkdirAll(filepath.Dir(s.To), 0o700); err != nil {
			return err
		}
		return os.Rename(s.From, s.To)
	case "link":
		return os.Symlink(s.To, s.Path)
	case "relink":
		return relink(s.Path, s.To)
	case "rewrite":
		b, err := os.ReadFile(s.Path)
		if err != nil {
			return err
		}
		fi, err := os.Stat(s.Path)
		if err != nil {
			return err
		}
		if err := atomicfile.Write(s.Backup, b, fi.Mode().Perm()); err != nil {
			return err
		}
		for _, p := range ps {
			b = bytes.ReplaceAll(b, []byte(p.old), []byte(p.new))
		}
		return atomicfile.Write(s.Path, b, fi.Mode().Perm())
	case "answer":
		if err := os.Rename(s.From, s.To); err != nil {
			return err
		}
		return renameModel(s.To, OldName, NewName)
	case "verdicts":
		return renameVerdicts(s.Path, OldName, NewName)
	}
	return fmt.Errorf("unknown step %q", s.Kind)
}

func relink(path, target string) error {
	tmp := path + ".relink"
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// renameModel renames the provider of the "model" member of the JSON object in the file at path, from to to
// (llamos/x and llamos-host/x become vesta/x and vesta-host/x), changing no other byte of the file.
func renameModel(path, from, to string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	re := regexp.MustCompile(`("model"\s*:\s*")` + regexp.QuoteMeta(from) + `((?:-[^"/]*)?/)`)
	loc := re.FindSubmatchIndex(b)
	if loc == nil {
		return fmt.Errorf("%s: no model named %s/ or %s-HOST/", path, from, from)
	}
	out := slices.Concat(b[:loc[3]], []byte(to), b[loc[4]:])
	return atomicfile.Write(path, out, fi.Mode().Perm())
}

// renameVerdicts renames the provider of every verdict's model in the telemetry database at path.
func renameVerdicts(path, from, to string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE verdicts SET model = ? || substr(model, ?)
		WHERE substr(model, 1, ?) IN (? || '/', ? || '-')`, to, len(from)+1, len(from)+1, from, from)
	return err
}

// Reverse undoes the journal in d's state directory, last step first, and removes it.
func Reverse(d Dirs) error {
	journal := filepath.Join(d.State, JournalFile)
	b, err := os.ReadFile(journal)
	if err != nil {
		return fmt.Errorf("no journal to undo: %w", err)
	}
	var steps []Step
	if err := json.Unmarshal(b, &steps); err != nil {
		return fmt.Errorf("%s: %w", journal, err)
	}
	ps := pairs(d)
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Kind == "move" && s.To == d.State {
			// The journal leaves with the state directory: drop it before that move is undone.
			if err := os.Remove(journal); err != nil {
				return err
			}
		}
		if err := undo(s, ps); err != nil {
			return fmt.Errorf("undo %s: %w", s, err)
		}
	}
	if err := os.Remove(journal); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func undo(s Step, ps []pair) error {
	switch s.Kind {
	case "move", "rename":
		return os.Rename(s.To, s.From)
	case "link":
		fi, err := os.Lstat(s.Path)
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			return fmt.Errorf("%s is no longer the symlink the move left", s.Path)
		}
		return os.Remove(s.Path)
	case "relink":
		return relink(s.Path, s.From)
	case "rewrite":
		return os.Rename(s.Backup, s.Path)
	case "answer":
		if err := renameModel(s.To, NewName, OldName); err != nil {
			return err
		}
		return os.Rename(s.To, s.From)
	case "verdicts":
		return renameVerdicts(s.Path, NewName, OldName)
	}
	return fmt.Errorf("unknown step %q", s.Kind)
}
