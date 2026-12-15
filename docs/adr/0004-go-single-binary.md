# One Go binary, web UI embedded

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

`llos` is a single Go binary: CLI, per-Host server, `llos connect` for SSH peers, inference proxy and the web UI embedded
with `go:embed`, all on one API that the CLI and the UI share. Its work is proxying streamed inference, supervising
processes, calling the Executor and engines over HTTP and writing SQLite, which is what Berth and llama-swap already do
well in Go and where their code is worth reading.

## Considered options

- Rust, as herdr is: leaner and stricter, slower to iterate, with nothing here that needs its performance; herdr's SSH
  pattern does not depend on the language.
- A desktop app: cannot be opened from a phone or a Steam Deck to free the cards.
- Bun `--compile`: shares types with the UI, but a heavy binary with weak NVML and SSH libraries.

## As built

The web UI is plain ES modules and CSS embedded with `go:embed` in `internal/ui`, with uPlot vendored; there is no
JavaScript build step. It uses the control API the CLI uses, mounted under `/ui/api/` behind a cookie of a paired `web`
Client, plus read routes (`/status`, `/series`, `/events`, `/requests`) and an SSE `/stream` that the CLI can use too.
