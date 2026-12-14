package prove

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

// A new proof goes first; the recipe keeps the two newest it had, and every other member keeps its value and place.
func TestWithProofPutsTheNewProofFirstAndKeepsTwo(t *testing.T) {
	file := []byte(`{"model":"m","weights":"org/m@aaa","engine":"p@1","set":{"ctx":131072},"card":"c",` +
		`"proof":[{"at":"3"},{"at":"2"},{"at":"1"}]}` + "\n")
	got, err := withProof(file, json.RawMessage(`{ "at": "4", "served": "a<b>&c" }`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"m","weights":"org/m@aaa","engine":"p@1","set":{"ctx":131072},"card":"c",` +
		`"proof":[{"at":"4","served":"a<b>&c"},{"at":"3"},{"at":"2"}]}` + "\n"
	if string(got) != want {
		t.Fatalf("withProof =\n%s\nwant\n%s", got, want)
	}
}

func TestWithProofAddsTheListToARecipeWithout(t *testing.T) {
	got, err := withProof([]byte(`{"model":"m","card":"c"}`), json.RawMessage(`{"at":"1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"model":"m","card":"c","proof":[{"at":"1"}]}` + "\n"; string(got) != want {
		t.Fatalf("withProof = %s, want %s", got, want)
	}
}

// The proof in a run record lacks the log lab.py adds when it writes the recipe: the run record's own sha256.
func TestOutcomeAddsTheLogAndListsFailedGates(t *testing.T) {
	record := []byte(`{
 "passed": false,
 "proof": {
  "at": "2026-12-09",
  "on": "owner",
  "gates": "load chat",
  "tps": 0,
  "prefill": null,
  "served": null
 },
 "evidence": {"ok": {"load": true, "chat": true, "tools": false, "reasoning": false}}
}
`)
	o, err := outcome("c.m.run.json", record)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(record[:len(record)-1])
	log := "sha256:" + hex.EncodeToString(sum[:])[:16]
	wantProof := `{"at":"2026-12-09","on":"owner","gates":"load chat","tps":0,"prefill":null,"served":null,"log":"` + log + `"}`
	if string(o.Proof) != wantProof {
		t.Fatalf("Proof = %s, want %s", o.Proof, wantProof)
	}
	if o.Passed || o.Gates != "load chat" || o.Failed != "reasoning tools" || o.Prefill != 0 || o.Served != "" {
		t.Fatalf("Outcome = %+v", o)
	}
}
