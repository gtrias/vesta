package exam

// ProbeTools are the tools every Probe request offers: the shape of omp's own (read, bash, edit, find, grep, write)
// plus two that exercise an enum and a URL. Parameters are JSON schemas; a call that breaks one is not schema-valid.
var ProbeTools = []Tool{
	{Name: "read", Description: "Read a file, optionally only its first lines.", Parameters: object([]string{"path"}, props{
		"path":  str("File path relative to the repository root."),
		"limit": integer("How many lines to read; the whole file when omitted."),
	})},
	{Name: "bash", Description: "Run a shell command in the repository root and return its output.", Parameters: object([]string{"command"}, props{
		"command": str("The command line."),
	})},
	{Name: "edit", Description: "Replace one exact piece of text in a file with another.", Parameters: object([]string{"path", "old", "new"}, props{
		"path": str("File path."),
		"old":  str("The exact text to replace."),
		"new":  str("The replacement text."),
	})},
	{Name: "find", Description: "List the files whose path matches a glob.", Parameters: object([]string{"glob"}, props{
		"glob": str("A glob such as docs/**/*.md."),
	})},
	{Name: "grep", Description: "Search file contents for a regular expression.", Parameters: object([]string{"pattern"}, props{
		"pattern": str("The regular expression."),
		"path":    str("A directory or file to search; the repository root when omitted."),
	})},
	{Name: "write", Description: "Create a file with the given content, or replace it.", Parameters: object([]string{"path", "content"}, props{
		"path":    str("File path."),
		"content": str("The whole new content."),
	})},
	{Name: "todo", Description: "Keep the task list: add an item or mark one done.", Parameters: object([]string{"op", "text"}, props{
		"op":   enum("add or done.", "add", "done"),
		"text": str("The item's text."),
	})},
	{Name: "web_fetch", Description: "Fetch a web page and return its text.", Parameters: object([]string{"url"}, props{
		"url": str("An absolute http or https URL."),
	})},
}

const probeSystem = "You are a coding agent working in a git repository. Use your tools to act; do not describe what you would do."

// ProbeCases is the fixed script of a Probe: 20 single-turn requests, 16 that are due a tool call and 4 that are not.
// A model that passes them has a working chat template and tool parser for the common shapes of an agent's turn.
func ProbeCases() []ProbeCase {
	return []ProbeCase{
		{Name: "read a file", Messages: user("Show me the contents of cmd/server/main.go."),
			Want: "read", Has: map[string]string{"path": "cmd/server/main.go"}},
		{Name: "run the tests", Messages: user("Run the unit tests with `go test ./...`."),
			Want: "bash", Has: map[string]string{"command": "go test ./..."}},
		{Name: "search for a symbol", Messages: user("Find where the function parseConfig is defined in the repo."),
			Want: "grep", Has: map[string]string{"pattern": "parseConfig"}},
		{Name: "list files by glob", Messages: user("List all the Markdown files under docs/."),
			Want: "find", Has: map[string]string{"glob": "docs/"}},
		{Name: "replace text", Messages: user("In README.md replace the text 'foo bar' with 'baz qux'."),
			Want: "edit", Has: map[string]string{"path": "README.md", "old": "foo bar", "new": "baz qux"}},
		{Name: "create a file", Messages: user("Create the file hello.txt containing exactly: hi there"),
			Want: "write", Has: map[string]string{"path": "hello.txt", "content": "hi there"}},
		{Name: "enum argument", Messages: user("Add a todo item: write the migration."),
			Want: "todo", Has: map[string]string{"op": "add", "text": "migration"}},
		{Name: "integer argument", Messages: user("Show me only the first 20 lines of go.mod."),
			Want: "read", Has: map[string]string{"path": "go.mod"}, Ints: map[string]int{"limit": 20}},
		{Name: "fetch a URL", Messages: user("Fetch https://example.com/status and tell me what it says."),
			Want: "web_fetch", Has: map[string]string{"url": "https://example.com/status"}},
		{Name: "grep, not find", Messages: user("Does the string TODO appear anywhere under src/?"),
			Want: "grep", Has: map[string]string{"pattern": "TODO"}},
		{Name: "open a file by path", Messages: user("Open docs/adr/0001-record-decisions.md and tell me its title."),
			Want: "read", Has: map[string]string{"path": "docs/adr/0001-record-decisions.md"}},
		{Name: "act on a tool result", Messages: append(user("Fix the typo 'recieve' in notes.txt."),
			toolCall("c1", "read", `{"path":"notes.txt"}`), toolResult("c1", "We recieve data from the sensor.\n")),
			Want: "edit", Has: map[string]string{"path": "notes.txt", "old": "recieve", "new": "receive"}},
		{Name: "recover from an error", Messages: append(user("Run the tests."),
			toolCall("c1", "bash", `{"command":"gotest ./..."}`), toolResult("c1", "bash: gotest: command not found\n")),
			Want: "bash", Has: map[string]string{"command": "go test"}},
		{Name: "system prompt says act", Messages: append(system(probeSystem), user("Delete the file tmp/cache.bin.")...),
			Want: "bash", Has: map[string]string{"command": "tmp/cache.bin"}},
		{Name: "make a directory", Messages: user("Create the directory build/out."),
			Want: "bash", Has: map[string]string{"command": "build/out"}},
		{Name: "quotes and a newline", Messages: user("Write the line \"Hello, world\" and a trailing newline into greeting.txt."),
			Want: "write", Has: map[string]string{"path": "greeting.txt", "content": "Hello, world"}},

		{Name: "answer after a tool result", Messages: append(user("What is the module name in go.mod?"),
			toolCall("c1", "read", `{"path":"go.mod"}`), toolResult("c1", "module example.com/app\n\ngo 1.22\n")),
			Says: "example.com/app"},
		{Name: "plain question", Messages: user("What is 2 + 2? Answer with the number."), Says: "4"},
		{Name: "greeting", Messages: user("Say hello in one short sentence."), Says: "hello"},
		{Name: "question about a tool", Messages: user("In one sentence, which of your tools would you use to search file contents?"),
			Says: "grep"},
	}
}

func user(text string) []map[string]any {
	return []map[string]any{{"role": "user", "content": text}}
}

func system(text string) []map[string]any {
	return []map[string]any{{"role": "system", "content": text}}
}

func toolCall(id, name, args string) map[string]any {
	return map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
		"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args}}}}
}

func toolResult(id, text string) map[string]any {
	return map[string]any{"role": "tool", "tool_call_id": id, "content": text}
}

type props = map[string]any

func object(required []string, p props) map[string]any {
	return map[string]any{"type": "object", "properties": p, "required": required, "additionalProperties": false}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func integer(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func enum(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}
