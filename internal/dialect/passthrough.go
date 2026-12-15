package dialect

// passthrough is an engine whose way of taking reasoning effort Vesta does not know: the request goes to it as the
// client sent it, so a chat works and an effort the engine does not read does nothing. It is what a launch with no
// entry in dialects.json and no built-in default gets (cookbook.Catalog.DialectOf); `vesta cookbook check` warns about
// it. It lists the levels every OpenAI client knows, so a Harness is offered an effort setting it may use or not.
type passthrough struct{}

func (passthrough) Name() string { return "passthrough" }

func (passthrough) Levels() []string { return []string{"low", "medium", "high"} }

func (passthrough) Chat(map[string]any) (Edit, string, error) { return Edit{}, "", nil }

func (passthrough) Messages(map[string]any) (Edit, string, error) { return Edit{}, "", nil }

func (passthrough) Responses(map[string]any) (Edit, string, error) { return Edit{}, "", nil }
