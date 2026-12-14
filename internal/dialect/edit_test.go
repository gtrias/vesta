package dialect

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"testing"
)

func surfaceOf(d Dialect, surface string) func(map[string]any) (Edit, string, error) {
	switch surface {
	case "chat":
		return d.Chat
	case "messages":
		return d.Messages
	}
	return d.Responses
}

// plain normalizes a decoded body to what plain json.Unmarshal gives, so bodies decoded with and without UseNumber
// compare.
func plain(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every Dialect, on every surface and corpus body, sends what it sent when it returned a whole rewritten body: the
// decoded body, the applied level and the error all equal the recorded results of that version
// (testdata/old_results.json).
func TestEditsEqualTheWholeBodyRewrites(t *testing.T) {
	raw, err := os.ReadFile("testdata/old_results.json")
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]struct {
		Out     map[string]any `json:"out"`
		Applied string         `json:"applied"`
		Err     string         `json:"err"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if want := len(registry) * len(corpus); len(old) != want {
		t.Fatalf("recorded %d results, want %d: regenerate testdata", len(old), want)
	}
	for _, name := range slices.Sorted(maps.Keys(registry)) {
		d := registry[name]
		for _, c := range corpus {
			t.Run(name+"/"+c.surface+"/"+c.name, func(t *testing.T) {
				want := old[name+"/"+c.surface+"/"+c.name]
				body := corpusBody(c.body)
				before := clone(body)
				e, applied, err := surfaceOf(d, c.surface)(body)
				if !reflect.DeepEqual(body, before) {
					t.Fatalf("the Dialect mutated its body: %v, was %v", body, before)
				}
				if err != nil {
					if err.Error() != want.Err {
						t.Fatalf("err = %q, want %q", err, want.Err)
					}
					return
				}
				if want.Err != "" {
					t.Fatalf("no error, want %q", want.Err)
				}
				if applied != want.Applied {
					t.Fatalf("applied = %q, want %q", applied, want.Applied)
				}
				if (want.Out == nil) != e.IsZero() {
					t.Fatalf("edit %+v, but the whole-body result was %v", e, want.Out)
				}
				if want.Out != nil {
					if got := plain(t, e.Apply(body)); !reflect.DeepEqual(got, plain(t, want.Out)) {
						t.Fatalf("sent %v, want %v", got, want.Out)
					}
				}
			})
		}
	}
}

// An Edit names only members a Dialect owns, never the ones that hold the conversation, and never both sets and
// deletes one member.
func TestEditsLeaveTheConversationAlone(t *testing.T) {
	owned := map[string]bool{}
	for _, k := range Reads {
		owned[k] = true
	}
	for _, name := range slices.Sorted(maps.Keys(registry)) {
		for _, c := range corpus {
			e, _, err := surfaceOf(registry[name], c.surface)(corpusBody(c.body))
			if err != nil {
				continue
			}
			for k := range e.Set {
				if !owned[k] || slices.Contains(e.Delete, k) {
					t.Errorf("%s/%s/%s: sets %q", name, c.surface, c.name, k)
				}
			}
			for _, k := range e.Delete {
				if !owned[k] {
					t.Errorf("%s/%s/%s: deletes %q", name, c.surface, c.name, k)
				}
			}
		}
	}
}

// A Dialect reads only the members named in Reads: given just those, it answers as it does for the whole body.
func TestReadsIsEnough(t *testing.T) {
	for _, name := range slices.Sorted(maps.Keys(registry)) {
		for _, c := range corpus {
			full := corpusBody(c.body)
			part := map[string]any{}
			for _, k := range Reads {
				if v, ok := full[k]; ok {
					part[k] = v
				}
			}
			fe, fa, ferr := surfaceOf(registry[name], c.surface)(full)
			pe, pa, perr := surfaceOf(registry[name], c.surface)(part)
			if fa != pa || (ferr == nil) != (perr == nil) || !reflect.DeepEqual(fe, pe) {
				t.Errorf("%s/%s/%s: whole body %+v %q %v, Reads only %+v %q %v", name, c.surface, c.name, fe, fa, ferr, pe, pa, perr)
			}
		}
	}
}
