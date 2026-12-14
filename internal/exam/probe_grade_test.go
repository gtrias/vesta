package exam

import (
	"strings"
	"testing"
)

func reply(finish, message string) []byte {
	return []byte(`{"choices":[{"finish_reason":"` + finish + `","message":` + message + `}]}`)
}

func call(name, args string) []byte {
	return reply("tool_calls", `{"content":null,"tool_calls":[{"function":{"name":"`+name+`","arguments":`+args+`}}]}`)
}

func TestGradeNamesWhatWentWrong(t *testing.T) {
	read := ProbeCase{Want: "read", Has: map[string]string{"path": "a/b.go"}, Ints: map[string]int{"limit": 20}}
	prose := ProbeCase{Says: "Four"}
	for _, c := range []struct {
		name    string
		c       ProbeCase
		raw     []byte
		outcome string
		detail  string
	}{
		{"right call", read, call("read", `"{\"path\":\"./a/b.go\",\"limit\":20}"`), OutcomePass, ""},
		{"wrong tool", read, call("bash", `"{\"command\":\"cat a/b.go\"}"`), OutcomeWrongTool, "called bash, wanted read"},
		{"invented tool", read, call("cat", `"{}"`), OutcomeWrongTool, "no tool named cat"},
		{"arguments as an object", read, call("read", `{"path":"a/b.go"}`), OutcomeBadArguments, "not a JSON string"},
		{"arguments not JSON", read, call("read", `"{path: a/b.go,}"`), OutcomeBadArguments, "not valid JSON"},
		{"arguments not an object", read, call("read", `"[1]"`), OutcomeBadArguments, "not a JSON object"},
		{"missing required", read, call("read", `"{\"limit\":20}"`), OutcomeBadArguments, "arguments.path is missing"},
		{"unknown parameter", read, call("read", `"{\"path\":\"a\",\"mode\":\"r\"}"`), OutcomeBadArguments, "arguments.mode is not a parameter"},
		{"integer sent as a string", read, call("read", `"{\"path\":\"a/b.go\",\"limit\":\"20\"}"`), OutcomeBadArguments, "arguments.limit is not an integer"},
		{"fractional integer", read, call("read", `"{\"path\":\"a/b.go\",\"limit\":20.5}"`), OutcomeBadArguments, "not an integer"},
		{"enum", ProbeCase{Want: "todo"}, call("todo", `"{\"op\":\"remove\",\"text\":\"x\"}"`), OutcomeBadArguments, `"remove", not one of add, done`},
		{"second call is invalid", read, reply("tool_calls", `{"tool_calls":[`+
			`{"function":{"name":"read","arguments":"{\"path\":\"a/b.go\",\"limit\":20}"}},`+
			`{"function":{"name":"read","arguments":"{}"}}]}`), OutcomeBadArguments, "arguments.path is missing"},
		{"wrong path", read, call("read", `"{\"path\":\"c.go\",\"limit\":20}"`), OutcomeWrongArguments, `path should contain "a/b.go"`},
		{"wrong integer", read, call("read", `"{\"path\":\"a/b.go\",\"limit\":2}"`), OutcomeWrongArguments, "limit should be 20, got 2"},
		{"prose for a call", read, reply("stop", `{"content":"I will read the file."}`), OutcomeProse, "text where a call to read was due"},
		{"call as text", read, reply("stop", `{"content":"<tool_call>{}</tool_call>"}`), OutcomeProse, "written as text"},
		{"silent", read, reply("stop", `{"content":""}`), OutcomeSilent, "no text and no call"},
		{"silent with null content", read, reply("stop", `{"content":null}`), OutcomeSilent, ""},
		{"never stops", read, reply("length", `{"content":"and and and"}`), OutcomeNoStop, "token limit"},
		{"call where text is due", prose, call("read", `"{\"path\":\"x\"}"`), OutcomeUnwantedCall, "called read"},
		{"wrong answer", prose, reply("stop", `{"content":"Five."}`), OutcomeWrongAnswer, `lacks "Four"`},
		{"right answer", prose, reply("stop", `{"content":"It is four."}`), OutcomePass, ""},
		{"answer in parts", prose, reply("stop", `{"content":[{"type":"text","text":"Four"}]}`), OutcomePass, ""},
		{"not a completion", read, []byte(`<html>bad gateway</html>`), OutcomeError, "not a chat completion"},
	} {
		outcome, detail := grade(c.c, c.raw)
		if outcome != c.outcome || !strings.Contains(detail, c.detail) {
			t.Errorf("%s: got %s %q, want %s %q", c.name, outcome, detail, c.outcome, c.detail)
		}
	}
}

// Every case of the script names a tool the Probe offers; 16 of the 20 are due a call.
func TestProbeCasesAreConsistent(t *testing.T) {
	cases := ProbeCases()
	if len(cases) != 20 {
		t.Fatalf("%d cases, the Probe's floor is stated in 20", len(cases))
	}
	seen := map[string]bool{}
	calls := 0
	for _, c := range cases {
		if seen[c.Name] {
			t.Errorf("two cases are named %q", c.Name)
		}
		seen[c.Name] = true
		if c.Want == "" {
			continue
		}
		calls++
		found := false
		for _, tool := range ProbeTools {
			found = found || tool.Name == c.Want
		}
		if !found {
			t.Errorf("%s wants unknown tool %s", c.Name, c.Want)
		}
	}
	if calls != 16 {
		t.Errorf("%d cases are due a call, want 16", calls)
	}
}
