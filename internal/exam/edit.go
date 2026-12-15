package exam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// ErrExists is Append's refusal to replace an Exercise with another that has the same id.
var ErrExists = errors.New("the Exam already has another Exercise with that id")

// ErrLast is Remove's refusal to leave an Exam with no Exercise.
var ErrLast = errors.New("that would leave the Exam with no Exercise")

// editMu makes the changes to Exams one at a time: each reads the whole Exam, then writes a new version of it.
var editMu sync.Mutex

func entryOf(x Exercise) Entry {
	return Entry{ID: x.ID, Repo: x.Repo.Name, Kind: x.Kind, Graded: x.Graded, Heldout: x.Heldout, Source: x.Source}
}

// examFiles reads the Exercise files of e as they are on disk.
func examFiles(dir string, e Exam) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, en := range e.Exercises {
		b, err := os.ReadFile(filepath.Join(dir, "exercises", en.ID+".json"))
		if err != nil {
			return nil, err
		}
		files[en.ID] = b
	}
	return files, nil
}

// exists reports whether the Exam at dir has been written.
func exists(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, "exam.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Append adds the Exercise x to Exam name at dir, which Path gives, and writes it as the Exam's next Version; an Exam
// that is not there yet starts at version 1. An Exercise already in the Exam with the same content changes nothing
// (changed false); another with the same id is ErrExists. x.Heldout is set so the halves stay even.
func Append(dir, name string, x Exercise, built time.Time) (e Exam, changed bool, err error) {
	editMu.Lock()
	defer editMu.Unlock()
	var old Exam
	files := map[string][]byte{}
	if ok, err := exists(dir); err != nil {
		return Exam{}, false, err
	} else if ok {
		if old, err = Load(dir); err != nil {
			return Exam{}, false, err
		}
		if files, err = examFiles(dir, old); err != nil {
			return Exam{}, false, err
		}
	}
	if have, ok := files[x.ID]; ok {
		prev, err := LoadExercise(dir, x.ID)
		if err != nil {
			return Exam{}, false, err
		}
		x.Heldout = prev.Heldout
		b, err := marshal(x)
		if err != nil {
			return Exam{}, false, err
		}
		if bytes.Equal(b, have) {
			return old, false, nil
		}
		return old, false, fmt.Errorf("%w: %s; remove it first to replace it", ErrExists, x.ID)
	}
	x.Heldout = len(old.Exercises)%2 == 1
	b, err := marshal(x)
	if err != nil {
		return Exam{}, false, err
	}
	files[x.ID] = b
	e = Exam{Name: name, Version: old.Version + 1, Hash: hashOf(files), Built: built.UTC(),
		Exercises: append(slices.Clone(old.Exercises), entryOf(x))}
	slices.SortFunc(e.Exercises, func(a, b Entry) int { return cmpStr(a.ID, b.ID) })
	if err := os.MkdirAll(filepath.Join(dir, "exercises"), 0o755); err != nil {
		return Exam{}, false, err
	}
	// The Exercise file first: an index that never names it still hashes to what it did.
	if err := atomicfile.Write(filepath.Join(dir, "exercises", x.ID+".json"), b, 0o644); err != nil {
		return Exam{}, false, err
	}
	return e, true, writeIndex(dir, e)
}

// Remove takes the Exercises ids out of the Exam at dir and writes it as the next Version. An id the Exam does not
// hold is an error and so is removing every Exercise (ErrLast).
func Remove(dir string, ids []string, built time.Time) (Exam, error) {
	editMu.Lock()
	defer editMu.Unlock()
	old, err := Load(dir)
	if err != nil {
		return Exam{}, err
	}
	files, err := examFiles(dir, old)
	if err != nil {
		return Exam{}, err
	}
	drop := map[string]bool{}
	for _, id := range ids {
		if _, ok := files[id]; !ok {
			return Exam{}, fmt.Errorf("the Exam %s has no Exercise %q", old.Name, id)
		}
		drop[id] = true
	}
	e := Exam{Name: old.Name, Version: old.Version + 1, Built: built.UTC()}
	for _, en := range old.Exercises {
		if drop[en.ID] {
			delete(files, en.ID)
		} else {
			e.Exercises = append(e.Exercises, en)
		}
	}
	if len(e.Exercises) == 0 {
		return Exam{}, fmt.Errorf("%w: delete the directory %s to delete the Exam", ErrLast, dir)
	}
	e.Hash = hashOf(files)
	// The index first: a file left behind is not part of any Exam.
	if err := writeIndex(dir, e); err != nil {
		return Exam{}, err
	}
	for id := range drop {
		if err := os.Remove(filepath.Join(dir, "exercises", id+".json")); err != nil {
			return Exam{}, err
		}
	}
	return e, nil
}

func writeIndex(dir string, e Exam) error {
	b, err := marshal(e)
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, "exam.json"), b, 0o644)
}

// CommitDir commits the files of the Exam at dir when the Cookbook is a git repository, and returns the commit, or ""
// for a Cookbook that is not a repository or a commit git refused. It does not push.
func CommitDir(ctx context.Context, cookbook, dir, msg string) string {
	if _, err := os.Stat(filepath.Join(cookbook, ".git")); err != nil {
		return ""
	}
	rel, err := filepath.Rel(cookbook, dir)
	if err != nil {
		return ""
	}
	for _, args := range [][]string{{"add", "-A", "--", rel}, {"commit", "-q", "-m", msg, "--", rel}} {
		if exec.CommandContext(ctx, "git", append([]string{"-C", cookbook}, args...)...).Run() != nil {
			return ""
		}
	}
	out, err := exec.CommandContext(ctx, "git", "-C", cookbook, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
