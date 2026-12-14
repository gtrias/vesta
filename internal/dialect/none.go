package dialect

import "errors"

// errNoChat answers a chat, messages or responses request sent to an engine that has no chat template.
var errNoChat = errors.New("this model does not chat: it serves /v1/classify or /v1/embeddings only")

// none is an engine with no chat template, such as a text classifier: it honors no effort level and refuses chat,
// messages and responses requests, so they fail with 400 before the engine is started.
type none struct{}

func (none) Name() string { return "none" }

func (none) Levels() []string { return nil }

func (none) Chat(map[string]any) (Edit, string, error) { return Edit{}, "", errNoChat }

func (none) Messages(map[string]any) (Edit, string, error) { return Edit{}, "", errNoChat }

func (none) Responses(map[string]any) (Edit, string, error) { return Edit{}, "", errNoChat }
