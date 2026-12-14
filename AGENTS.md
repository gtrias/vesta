# Vesta — agent notes

Personal project of Genar. Read `README.md` and `CONTEXT.md` (vocabulary) first; decisions live in `docs/adr`.

## Where things live

`cmd/vesta` is the CLI: one file per command group, each registering its commands into the `commands` map of `main.go`
from an `init`. `README.md`'s Commands section must list every command (`cmd/vesta/readme_test.go` checks it).
In text output, `cmd/vesta/format.go` is where times, durations, shares and token counts are written and where a line
longer than 119 columns is wrapped.

`docs-site/` is the public documentation (Starlight, served at getvesta.app/docs; README "Documentation site"). Its
pages come from README.md, CONTEXT.md, `docs/adr` and `skills/vesta/SKILL.md` by `docs-site/scripts/sync.mjs`, so edit
those, not `docs-site/src/content/docs/{start,guides,concepts,adr}`. `reference/cli.md` and `reference/control-api.md` are
written by hand: a command or flag added to `cmd/vesta` needs its place in `cli.md` (`cmd/vesta/docs_test.go` fails
without it) and a changed route needs `control-api.md`. A README link to an anchor that no longer exists fails the docs
build. `scripts/docscheck.sh` is its gate. The docs are public: no real Host names (the generator rewrites them with the
landing's aliases) and no links into this private repo. Their design is the landing's (`site/index.html`'s tokens, read
at build time; style in `docs-site/src/styles/vesta.css`). The README's screenshots are `docs-site/public/shots/*.png`,
captured from the dev server by `docs-site/scripts/shots.mjs`: recapture the ones a UI change alters.

The packages are under `internal/`; each has a package doc comment (`go doc ./internal/NAME`). Tests sit next to the
code in `*_test.go`, and so does code only a test calls. These contracts are not in the doc comments' first line:

- `wire` is the composition root: `wire.Build` assembles the control API, the web UI (`/ui/`) and the endpoint on one mux
  from the adapters `vesta serve` and the dev server bring.
- `control` has one `*_routes.go` file per route group; the web UI's subset and the Fleet forwarding reuse it. The
  unix socket answers `GET /metrics` (the Host's state, read by `vesta metrics`), `GET /ps?warnings=1` (what `vesta ps`
  reads; plain `GET /ps` is the bare list peers read) and `GET /plans?fleet=1`.
- `apierr` maps the errors of `deploy` and `cookbook` to one HTTP status for the endpoint and the control socket.
- `deploy`: a `Cause` is a typed token (`cause.go`); `causeStep` is the one place that turns a cause into the next
  step, which feeds the error's text and the `Hint`. `Hint.Next` writes each command with a `{host}` marker,
  `Hint.NextFor` fills it for a peer, `Hint.Force` says a forced start gets past it.
- `dialect`: a Dialect reads the members named in `Reads` and returns an `Edit`, the top-level members it sets or
  deletes, never a whole body; the endpoint splices them into the request's raw bytes, so messages, tools and input
  reach the engine as the client sent them.
- `endpoint`: every reply carries the request's id (`X-Request-Id`, `Request-Id`), which telemetry keeps; a peer Host
  adopts the id it is sent; an engine's own id is kept as `X-Engine-Request-Id`.
- `fleet`: `Route` is the one rule for which Host serves a model (endpoint, Pool members, peer paths, `clients` all call
  it); `PeersOf` serves a Host that may have no Fleet; `ReadKey` is the one way a token or Client key file is read.
  `peerapi` is how this Host calls a peer (one HTTP client, one GET), and `Classify` files a failed call in a `Bucket`
  that gives the one sentence the 502, the Host switcher and `vesta host ls` show.
- `strictjson.Decode` reads `host.json` and the Cookbook's files and refuses unknown fields; `atomicfile` writes every
  file a reader may see half-written (holds, marks, manifests, configs); `httpjson` writes the JSON replies of every
  HTTP surface; `units` and `duration.Short` write sizes, shares and durations.
- `cookbook`: `cookbook/cookbooktest` builds a throwaway Cookbook for tests, `cookbook/testdata` holds the golden launch
  pins. `fit/fittest` lays out a Host's files for tests; `executor/executortest` is the contract every Executor
  adapter's tests run.
- `clients` embeds `omp_extension.ts`; `clients/jstest` tests it under node.

## Git workflow

- No pull requests for your own work: work on a branch in a worktree under `.worktrees/`, merge it into `main`
  locally. Push only when asked.
- Gate before merging: `scripts/check.sh` (about 30 s; the script lists its steps and stops at the first red one). Plain
  `go vet ./... && go test ./...` skips its guards, staticcheck, the `uidev` build, the race runs and the node suites.
- Browser gate: `scripts/uicheck.sh [ADDR]` (about 40 s), green before merging any change under `internal/ui/assets` or
  `internal/ui/devserver`; update `internal/ui/devserver/check.mjs` in the same commit when a change moves text or
  selectors it looks for. `scripts/check.sh` does not run it.

## Web UI dev server

`internal/ui/devserver` (build tag `uidev`) serves the web UI over fake engines, with its config, state and data in a
temporary directory, so the UI runs without a GPU and never touches the real config, Berth or ports 7700 and 18200.
`scripts/uicheck.sh` builds it, starts three (`-fixture full`, `empty` and `single`), runs `check.mjs` in Chromium and
stops them; its header lists the environment it takes. To run one by hand:

    go build -tags uidev -o /tmp/vesta-devserver ./internal/ui/devserver
    /tmp/vesta-devserver -addr 127.0.0.1:18300 > /tmp/vesta-devserver.log 2>&1 &
    grep -o 'http://[^ ]*' /tmp/vesta-devserver.log | head -1

- Build a binary first: the fake engines are child processes of the same executable. Stop it with SIGTERM.
- The pair URL works once: start a fresh dev server for every run.
- The fake engines listen on the `-addr` port plus an offset (20 ports at most), so each worktree or agent uses its own
  `-addr`, at least 20 ports from any other (100 for `scripts/uicheck.sh`).
- `-fixture full|single|empty` picks the starting state; `-claim-at` and `-claim-for` fake a claim on the cards (`-h`
  lists the flags).

## Live services: hands off

`vesta serve` runs as `vesta.service` on alpaca and vicuna (`llos.service` on a Host not yet moved, see README
"Move a Host from llamOS") and serves every Harness. Build and test only: never
restart, stop or reinstall it, never run `vesta up/down/free/berth install` or anything else that loads or unloads
models on the cards, and never edit `~/.config` Harness files, unless the issue asks for exactly that. The landing page
(`site/`) is published by Genar.

## Deploying

Only when Genar asks. `scripts/deploy.sh [--dry-run] [--rollback] [HOST...]` deploys (README, "Update a Host"); agents
may run `--dry-run`, never the real thing. It refuses a dirty tree, except for `--rollback`.

## kata lanes

The Board's Lanes are labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `waiting`.
Take work from `ready-for-agent`; close with `--commit` and `--test`.

Every issue ends with a `## Review: <type>` section saying how its result is checked, written when the issue is
created (an issue you create needs one too):

- `auto`: gates are enough; the agent closes it.
- `code`: Genar reads the diff and the design.
- `live`: checked on a real Host; the section lists the steps and what should come out.
- `decision`: Genar's call; not agent work.

Anything but `auto`: do what the section lists that you can (never touch live services, see above), then leave
the issue open in `ready-for-human` with one comment answering the section item by item. Never pick a lighter type.

<!-- BEGIN KATA (managed by `kata init --with-agents`) -->
Use kata for requested changes, not questions, explanations, or reviews that
change nothing.

Before a change, search for an issue:

    kata search "<one or two distinctive words>" --agent

Search matches every word. Reuse an open issue, or create one:

    kata create "<title>" --body "<what and why>" --idempotency-key <key> --agent

Labels p0 through p4 and labels starting with priority: are rejected; use --priority.

If create reports a look-alike, reuse it unless the work differs (--force-new).
Link related work with --related <ref>, or its parent with --parent <ref>.

Claim before you work:

    kata claim <ref> --if-unowned --ttl 2h --agent

Renew before expiry by claiming again with --ttl, without --if-unowned.
When asked only to record something, create the issue and stop.

Comment only with findings a later reader needs. Pass the text through a
quoted heredoc so the shell leaves backticks and $ alone; replies such as
--reply c:<id> take --body-stdin too:

    kata comment <ref> --body-stdin --agent <<-'EOF'
	<finding>
	EOF

Correct your own comment with kata comment edit <ref> <comment-uid>. Keep
live status in work.attention_msg and an open PR's URL in work.pr_url:

    kata meta set <ref> work.attention_msg "<what remains>"
    kata meta set <ref> work.pr_url <url>

A PR that is open and not merged is unfinished. If you stop before the work is
done, leave the issue open, update work.attention and work.attention_msg, and
run kata label add <ref> needs-review.

Close a done issue that has a PR with --pr <url>; otherwise --commit <sha> or
--test "<command>" is valid evidence.

Close verified work with a message of 40+ characters and evidence.
For work without a PR:

    kata close <ref> --done --message "<what changed and how you verified it>" --test "<command>" --agent

Never run kata delete or kata purge unless the user asks for that exact action.

For subagents, inboxes, attention signals, scheduling, and relationship rules,
run kata quickstart.
<!-- END KATA -->
