package audition

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/telemetry"
)

var badIDs = []string{"", "../victim", "../../victim", "/etc/passwd", `..\victim`, "abc", "0D78C2C788", "0d78c2c78g", "0d78c2c7881",
	"0d78c2c78/", "0d78c2c788\x00"}

// An id names a file, so every Store method refuses one that is not 10 hex digits: nothing is written, read or
// reported present, wherever the id points.
func TestStoreRefusesIdsThatAreNotSampleIDs(t *testing.T) {
	root := t.TempDir()
	store := &Store{Dir: filepath.Join(root, "auditions")}
	victim := filepath.Join(root, "victim.json")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, id := range badIDs {
		if err := store.PutSample(Sample{ID: id}); !errors.Is(err, ErrBadID) {
			t.Errorf("PutSample(%q) = %v, want ErrBadID", id, err)
		}
		if err := store.PutAnswer(id, Answer{Model: "p/m"}); !errors.Is(err, ErrBadID) {
			t.Errorf("PutAnswer(%q) = %v, want ErrBadID", id, err)
		}
		if store.HasSample(id) || store.HasAnswer(id, "p/m") {
			t.Errorf("id %q reported present", id)
		}
		if _, ok, err := store.Sample(id); ok || err != nil {
			t.Errorf("Sample(%q) = %v, %v, want not found", id, ok, err)
		}
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("victim file now holds %q", b)
	}
	if _, err := os.Stat(store.Dir); !os.IsNotExist(err) {
		t.Fatalf("a refused id created %s (%v)", store.Dir, err)
	}
}

// The prototype import takes ids from files, so an id that climbs out of the Store fails the import and writes
// nothing outside it.
func TestImportPrototypeRefusesTraversalIds(t *testing.T) {
	root := t.TempDir()
	victim := filepath.Join(root, "victim.json")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	tel, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Close()
	for name, files := range map[string]map[string]string{
		"sample": {"samples/x.json": `{"id":"../../victim","group":"tool-short","reference":{"model":"p/m"}}`},
		"answer": {"results/x.json": `{"sample":"../../victim","model":"p/m","text":"pwn"}`},
	} {
		dir := t.TempDir()
		for rel, body := range files {
			p := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		store := &Store{Dir: filepath.Join(root, "a", "b")}
		if _, err := store.ImportPrototype(dir, tel); !errors.Is(err, ErrBadID) {
			t.Errorf("%s: import = %v, want ErrBadID", name, err)
		}
		if b, _ := os.ReadFile(victim); string(b) != "keep" {
			t.Fatalf("%s: victim file now holds %q", name, b)
		}
	}
}

func TestValidIDAcceptsWhatSampleIDReturns(t *testing.T) {
	if id := SampleID("/s/x.jsonl", "e1"); !ValidID(id) {
		t.Fatalf("SampleID gave %q, which ValidID refuses", id)
	}
}
