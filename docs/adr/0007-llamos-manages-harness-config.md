# llamOS writes its own section of each Harness's config, and translates Dialects at the endpoint

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

Harness configs were written by hand per model, per engine and per Host (context window, max output, vision, how to turn
reasoning on, which token field), drifted from what actually ran, and pointed at ports where nothing listened. llamOS is
the only place that knows what runs, with which context and how it reasons, so `llos clients sync` writes and `llos
clients check` watches one provider section per Host (`llamos-<host>`) in each Harness's config on each Host, with that
Harness's Client key, and never touches the rest of the file. The endpoint accepts one reasoning convention and translates
it to each engine's Dialect, so those sections carry no per-model compatibility blocks; model facts come from recipes,
engine profiles and proofs. First Harnesses: omp, Pi, OpenCode, Codex, Claude Code.

## Considered options

- Print snippets to paste: the drift this is meant to end stays.
- Translate Dialects but leave the files to the user: half the pain stays.

## Consequences

The one convention is OpenAI's `reasoning_effort` levels (`none` … `xhigh`). On `/v1/messages` an Anthropic thinking
budget is mapped to a level by bands. Each engine profile declares how every level reaches its engine; a level a model
lacks falls to the nearest one it has and the response says so in a header. The generated Harness sections list, per
model, only the levels that really work.

## As built

Claude Code does not get a section in a shared file. `llos clients sync` writes its own file,
`<config dir>/claude-code.settings.json` (mode 0600, the Client's token inline in `env`), used through
`claude --settings <path>`. The file never touches `~/.claude/settings.json`.

Paired browsers are Clients with harness `web`. They have no Harness config, so `llos clients sync` and `check` skip
them; their token lives only in the browser's cookie.

Since the Fleet (ADR 0008) each Harness has one section, `llamos`, listing every model of every Host and pointing at
its own Host's endpoint; each model's name says which Host runs it. `llos serve` rewrites the sections by itself when
it starts, when a new Cookbook or Registry commit passes check, and when `llos host add` or `host rm` changes the
Fleet. `sync` removes the older per-Host `llamos-<host>` sections; roles in omp's `config.yml` stay the user's to edit.

OpenCode and Pi keep their models in JSON (`opencode.json`'s `provider`, Pi's `models.json` `providers`). llamOS
edits those files as strict JSON, replacing only its own `llamos` member and removing `llamos-*` ones, and refuses a
file with comments rather than rewrite it. As with omp's `config.yml`, the default models (OpenCode's `model` and
`small_model`, Pi's `settings.json`) stay the user's; `llos clients check` warns when one names a model llamOS no
longer serves.

Codex reaches custom providers only through the Responses API, so the endpoint also serves `/v1/responses`, forwarded
to the engines (llama.cpp, vLLM and Basalt all implement it) with the Dialect translating `reasoning.effort`. Codex's
model catalog is an internal schema that needs Codex's own agent prompt, so llamOS writes no catalog: it writes
profiles it owns entirely, `$CODEX_HOME/llamos.config.toml` and `llamos-<alias>.config.toml`, each naming one model,
its context window and default effort, and never touches `config.toml`.

Hermes Agent keeps its providers in `$HERMES_HOME/config.yaml` (else `~/.hermes`), a file Hermes also writes. llamOS
splices `providers.llamos` there as it does omp's `models.yml`, keeping every other byte: the endpoint, transport
`chat_completions`, `key_cmd: cat <key file>` so the key stays out of the file, the default alias, model discovery
off, and per model only its context and vision, since Hermes sends its `reasoning_effort` level to a custom endpoint
unchanged and the Dialect takes it from there. `model`, `model_aliases` and `fallback_model` stay the user's; `llos
clients check` warns when one names a model llamOS does not serve.
