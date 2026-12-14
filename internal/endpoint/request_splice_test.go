package endpoint

import (
	"bytes"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/dialect"
)

// The members a client's conversation lives in: a Dialect must leave their bytes as sent, whitespace, key order,
// escapes, big numbers and all.
var conversation = map[string]string{
	"tools": `[ {"type":"function", "function":{"parameters":{"type":"object","properties":{"z":{"type":"string"},"a":{"enum":["<b>","&"]}}},"name":"f"}} ,
  {"name":"g","input_schema":{"required":["y","x"],"type":"object"}}]`,
	"messages": `[{"role":"user","content":"<a & b> \u00e9 é \"q\" \\ ","n":12345678901234567890123},
 {"role":"assistant","content":[{"type":"text","text":"x"},{"type":"tool_use","input":{"b":1,"a":2}}]}]`,
	"input":  `[ {"role":"user","content":[{"type":"input_text","text":"hi <&>"}]} ]`,
	"stream": `true`,
	"seed":   `98765432109876543210`,
}

// splicePaths pairs a surface with the conversation members its requests carry.
var splicePaths = []struct {
	surface, path string
	members       []string
}{
	{"chat", "/v1/chat/completions", []string{"tools", "messages", "stream", "seed"}},
	{"messages", "/v1/messages", []string{"tools", "messages", "stream", "seed"}},
	{"responses", "/v1/responses", []string{"tools", "input", "stream", "seed"}},
}

// spliceBody writes a body the way a client does: its members in the given order, loosely spaced, with the effort
// members first, in the middle or last.
func spliceBody(effort string, members []string, effortAt int) string {
	parts := []string{`"model" : "inkling"`}
	for _, m := range members {
		parts = append(parts, fmt.Sprintf("%q :%s", m, conversation[m]))
	}
	if effort != "" {
		parts = slices.Insert(parts, min(effortAt, len(parts)), effort)
	}
	return "{ " + strings.Join(parts, " ,\n ") + " }\n"
}

var efforts = []string{
	"",
	`"reasoning_effort":"minimal"`,
	`"reasoning_effort":"high"`,
	`"reasoning_effort":"medium","reasoning_budget":4096`,
	`"reasoning":{"effort":"low","summary":"auto"}`,
	`"reasoning":{"effort":"high"},"chat_template_kwargs":{"enable_thinking":false,"k":"<&>"}`,
	`"chat_template_kwargs":{"reasoning_effort":"low","x":[1,2]},"reasoning_effort":"xhigh"`,
	`"reasoning_budget":0`,
	`"reasoning_budget":-1,"thinking":{"type":"enabled","budget_tokens":9000}`,
	`"thinking":{"type":"enabled","budget_tokens":5000}`,
	`"thinking":{"type":"disabled"},"output_config":{"effort":"high","format":"json"}`,
	`"output_config":{"effort":"max"}`,
	`"reasoning":{"summary":"auto"}`,
}

// memberBytes returns raw[key:end] of the scanned member name: its key and its value as the client wrote them.
func memberBytes(t *testing.T, rb *reqBody, name string) []byte {
	t.Helper()
	i := rb.find(name)
	if i < 0 {
		t.Fatalf("no member %q in %s", name, rb.raw)
	}
	return rb.raw[rb.members[i].key:rb.members[i].end]
}

// Under every Dialect, on every surface and wherever the effort member sits, the conversation members reach the engine
// byte for byte and in their order, the members of the Edit hold the Dialect's values, the model is renamed, and the
// decoded body equals what decoding, changing and encoding the whole body gave.
func TestSpliceKeepsTheConversationByteForByte(t *testing.T) {
	for _, dn := range []string{"basalt", "llamacpp-inkling", "llamacpp-qwen4", "vllm-qwen3", "tabbyapi"} {
		d, err := dialect.Get(dn)
		if err != nil {
			t.Fatal(err)
		}
		for _, sp := range splicePaths {
			for _, effort := range efforts {
				for _, at := range []int{0, 2, 99} {
					body := spliceBody(effort, sp.members, at)
					name := fmt.Sprintf("%s/%s/%d/%s", dn, sp.surface, at, effort)
					t.Run(name, func(t *testing.T) {
						rb, err := parseRequest([]byte(body))
						if err != nil || !rb.scanned {
							t.Fatalf("parse: %v, scanned %v", err, rb != nil && rb.scanned)
						}
						apply := map[string]func(map[string]any) (dialect.Edit, string, error){
							"chat": d.Chat, "messages": d.Messages, "responses": d.Responses}[sp.surface]
						e, _, err := apply(rb.reads(dialect.Reads))
						if err != nil {
							t.Fatal(err)
						}
						out, err := rb.rewrite("served", e)
						if err != nil {
							t.Fatal(err)
						}
						got, err := parseRequest(out)
						if err != nil || !got.scanned {
							t.Fatalf("not a JSON object: %s", out)
						}
						// The conversation, byte for byte.
						last := -1
						for _, m := range sp.members {
							if !bytes.Equal(memberBytes(t, got, m), memberBytes(t, rb, m)) {
								t.Fatalf("%s changed:\n%s\nwas\n%s", m, memberBytes(t, got, m), memberBytes(t, rb, m))
							}
							if i := got.find(m); i < last {
								t.Fatalf("%s moved to member %d, after %d", m, i, last)
							} else {
								last = i
							}
						}
						// Every member the Edit leaves alone is as sent; the others hold the Edit's values.
						for _, m := range rb.members {
							_, set := e.Set[m.name]
							if set || m.name == "model" || slices.Contains(e.Delete, m.name) {
								continue
							}
							if !bytes.Equal(memberBytes(t, got, m.name), memberBytes(t, rb, m.name)) {
								t.Fatalf("%s changed", m.name)
							}
						}
						// The whole body as the proxy always sent it: decoded, changed, encoded.
						want := e.Apply(decodeOr(t, body))
						want["model"] = "served"
						gotObj, err := decodeObject(out)
						if err != nil {
							t.Fatal(err)
						}
						if !reflect.DeepEqual(gotObj, want) {
							t.Fatalf("body %s\nwant %v", out, want)
						}
						// Members the Dialect adds come after everything the client sent, in key order.
						var added []string
						for k := range e.Set {
							if rb.find(k) < 0 {
								added = append(added, k)
							}
						}
						slices.Sort(added)
						if len(added) > 0 {
							tail := make([]string, 0, len(added))
							for _, m := range got.members[len(got.members)-len(added):] {
								tail = append(tail, m.name)
							}
							if !slices.Equal(tail, added) {
								t.Fatalf("added members %v, want %v at the end", tail, added)
							}
						}
					})
				}
			}
		}
	}
}

func decodeOr(t *testing.T, raw string) map[string]any {
	t.Helper()
	m, err := decodeObject([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// rewrite splices what an Edit names and nothing else, wherever the members are and however the object is spaced.
func TestRewriteSplicesSetsAndDeletes(t *testing.T) {
	for _, c := range []struct {
		name, body string
		edit       dialect.Edit
		want       string
	}{
		{"replaces in place", `{"model":"m","a":1,"b":2,"c":3}`, dialect.Edit{Set: map[string]any{"b": "x"}},
			`{"model":"m","a":1,"b":"x","c":3}`},
		{"keeps the spacing", "{ \"a\" : 1 ,\n  \"b\" : [1, 2] ,\n \"model\" : \"m\" }\n", dialect.Edit{Set: map[string]any{"b": 5}},
			"{ \"a\" : 1 ,\n  \"b\" : 5 ,\n \"model\" : \"m\" }\n"},
		{"deletes the first", `{"a":1,"b":2,"model":"m"}`, dialect.Edit{Delete: []string{"a"}}, `{"b":2,"model":"m"}`},
		{"deletes a middle one", `{"a":1, "b":2, "model":"m"}`, dialect.Edit{Delete: []string{"b"}}, `{"a":1, "model":"m"}`},
		{"deletes the last", `{"model":"m","a":1,"b":2}`, dialect.Edit{Delete: []string{"b"}}, `{"model":"m","a":1}`},
		{"deletes two in a row", `{"model":"m","a":1,"b":2,"c":3}`, dialect.Edit{Delete: []string{"a", "b"}}, `{"model":"m","c":3}`},
		{"deletes all but the model", `{"a":1,"model":"m","b":2}`, dialect.Edit{Delete: []string{"a", "b"}}, `{"model":"m"}`},
		{"deletes what is not there", `{"model":"m"}`, dialect.Edit{Delete: []string{"zz"}}, `{"model":"m"}`},
		{"appends in key order", `{"model":"m"}`, dialect.Edit{Set: map[string]any{"z": 1, "b": []any{"<&>"}}},
			`{"model":"m","b":["<&>"],"z":1}`},
		{"appends to an empty object's model", `{ "model":"m" }`, dialect.Edit{Set: map[string]any{"b": nil}}, `{ "model":"m","b":null }`},
		{"sets, deletes and appends", `{"a":1,"model":"m","b":2}`,
			dialect.Edit{Set: map[string]any{"a": "A", "n": true}, Delete: []string{"b"}}, `{"a":"A","model":"m","n":true}`},
		{"a key spelled with an escape", `{"model":"m","re\u0061soning":{"effort":"x"},"a":1}`,
			dialect.Edit{Set: map[string]any{"reasoning": map[string]any{}}}, `{"model":"m","re\u0061soning":{},"a":1}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			rb, err := parseRequest([]byte(c.body))
			if err != nil || !rb.scanned {
				t.Fatalf("parse: %v", err)
			}
			out, err := rb.rewrite("m", c.edit)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != c.want {
				t.Fatalf("got  %s\nwant %s", out, c.want)
			}
		})
	}
}

// A body that repeats a key is decoded and encoded whole: a splice could not say which copy it meant.
func TestRewriteOfARepeatedKeyDecodesTheBody(t *testing.T) {
	rb, err := parseRequest([]byte(`{"model":"m","reasoning_effort":"low","reasoning_effort":"high"}`))
	if err != nil || rb.scanned {
		t.Fatalf("parse: %v, scanned %v", err, rb != nil && rb.scanned)
	}
	out, err := rb.rewrite("m", dialect.Edit{Set: map[string]any{"reasoning_effort": "none"}})
	if err != nil || string(out) != `{"model":"m","reasoning_effort":"none"}` {
		t.Fatalf("got %s, %v", out, err)
	}
}

// reads decodes only the members asked for, with numbers kept as json.Number.
func TestReadsDecodesOnlyWhatIsAsked(t *testing.T) {
	rb, err := parseRequest([]byte(`{"model":"m","messages":[{"x":1}],"reasoning_budget":1000,"thinking":{"budget_tokens":5}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := rb.reads(dialect.Reads)
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"reasoning_budget", "thinking"}) {
		t.Fatalf("decoded %v", keys)
	}
	if rb.obj != nil {
		t.Fatal("reads decoded the whole body")
	}
}

// End to end, the engine receives the conversation of each surface as the client sent it, whichever Dialect
// translates the effort.
func TestEngineGetsTheConversationUntouched(t *testing.T) {
	for _, alias := range []string{"inkling", "coder-3d"} { // basalt and llamacpp-inkling
		for _, sp := range splicePaths {
			for _, effort := range efforts {
				body := spliceBody(effort, sp.members, 1)
				body = strings.Replace(body, `"model" : "inkling"`, fmt.Sprintf(`"model" : %q`, alias), 1)
				t.Run(alias+sp.surface+effort, func(t *testing.T) {
					got, code := engineBody(t, "served", sp.path, body)
					if code != http.StatusOK {
						t.Fatalf("code = %d", code)
					}
					sent, err := parseRequest([]byte(got))
					if err != nil || !sent.scanned {
						t.Fatalf("engine got %q", got)
					}
					for _, m := range sp.members {
						if want := "\"" + m + "\" :" + conversation[m]; !strings.Contains(got, want) {
							t.Fatalf("engine body lacks %s as sent:\n%s", want, got)
						}
					}
				})
			}
		}
	}
}

// A body may carry any number of top-level keys: the scan finds a repeated one wherever it is, and stays linear, so a
// client cannot spend the Host's CPU with a wide body (200k keys took 32 s when each key was compared with all before).
func TestScanFindsARepeatedKeyInAWideBodyQuickly(t *testing.T) {
	wide := func(n int, repeat string) []byte {
		var b strings.Builder
		b.WriteString(`{"model":"m"`)
		for i := range n {
			fmt.Fprintf(&b, `,"k%d":0`, i)
		}
		if repeat != "" {
			fmt.Fprintf(&b, `,%q:1`, repeat)
		}
		b.WriteString("}")
		return []byte(b.String())
	}
	for _, c := range []struct {
		n      int
		repeat string
		ok     bool
	}{
		{3, "", true}, {3, "k1", false}, {40, "k2", false}, {40, "model", false}, {200_000, "", true}, {200_000, "k7", false},
	} {
		start := time.Now()
		_, ms, ok := scanMembers(wide(c.n, c.repeat))
		if ok != c.ok {
			t.Errorf("%d keys repeating %q: ok %v, want %v", c.n, c.repeat, ok, c.ok)
		}
		if ok && len(ms) != c.n+1 {
			t.Errorf("%d keys: scanned %d members", c.n, len(ms))
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("%d keys took %v: the scan is not linear", c.n, took)
		}
	}
}
