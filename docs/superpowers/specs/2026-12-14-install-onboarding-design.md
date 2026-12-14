# Install and first run: from nothing to a first answer in ten minutes

Status: accepted 2026-12-14 (Genar accepted all ten recommendations in [Open decisions for Genar](#open-decisions-for-genar)); not built. Evidence:
[docs/research/onboarding-audit.md](../../research/onboarding-audit.md) (the walk, with timings and a ranked friction
list). Related: [macOS Hosts](2026-12-14-macos-host-design.md), [ADR 0016](../../adr/0016-registry-is-shared-cookbook-is-yours.md),
[ADR 0018](../../adr/0018-hosts-without-berth-run-a-local-executor.md).

## Problem

Vesta is public. A stranger who follows the docs on a clean Linux machine does about sixteen things and writes three
files by hand, and on a machine without an NVIDIA (or RDNA3/4) card never gets an answer at all: the walk in the audit
stopped at `vesta up` after four minutes of machine time. Peers get a stranger to a first answer in one or two
commands (`ollama run`, `lms get` plus `lms server start`, a three-line llama-swap config). Vesta's differences (a Fleet,
GPU arbitration, measured fit, Cookbook) matter after the first answer, not before it.

The five facts that decide the design (audit, "Friction list"):

1. A Registry recipe cannot answer a request until a Cookbook has an alias and a dialect for it, and no command writes
   either (S1).
2. Without a card Berth supports, no Host can run anything, and the messages blame the wrong thing (S1).
3. The only install is `go install ...@latest`: no tags, no releases, a build that was four commits stale, a pseudo
   version (S1).
4. A Registry recipe for a Mac does not run: the Metal launches' `install` is a URL form Vesta does not read as an
   archive (S1).
5. The systemd unit and plist exist only in a clone, the card id is a guess, the NVIDIA container toolkit is not checked,
   and nothing connects "installed" to "my tool talks to it" (S2).

## Target first run

Four commands, three of them one-liners a person can paste, on a machine that already has Docker (and, for NVIDIA, the
NVIDIA container toolkit) and a 100 Mbit link:

```sh
curl -fsSL https://getvesta.app/install.sh | sh     # about 15 s: a 24 MB binary into ~/.local/bin, checksum checked
vesta init                                          # about 1 min, 3 questions with defaults: writes everything, starts the service
vesta try                                           # picks a model for this card, installs it, starts it, says hello
vesta connect claude-code                           # or omp, opencode, codex, pi, hermes, --all
```

Budgets (a failing budget is a bug in the slice that owns it):

| From | To | Budget |
|---|---|---|
| nothing | `vesta` on `PATH` | 30 s |
| `vesta` | a running service, a healthy `vesta doctor` | 90 s hands-on, at most 3 questions |
| service | first answer (`vesta try`), model of at most 8 GiB | 10 minutes wall clock in all, dominated by the download; 30 s from the end of the download |
| first answer | a coding tool configured and checked | 30 s |

"Ten minutes" is therefore install to first answer for a first model of 5 GiB or less on 100 Mbit; hands-on time is
under three minutes and the user types four commands. The first model is chosen by what the card can hold and prove, not
by the user reading a catalogue (see [`vesta try`](#5-first-model-by-capacity-vesta-suggest-and-vesta-try)).

What `vesta try` prints at the end, so the first answer is felt (an illustration of the shape: the model and every figure
are made up, not measured):

```
qwen3.5-9b on rtx-4060-laptop-8gb: 5.3 GiB, Registry lab proof 41 tok/s, tools ok
installed in 6 min 12 s, started in 14 s
> Say hello in five words.
Hello, nice to meet you.      (38 tok/s, first token 0.4 s)
next: vesta connect --all      the Web UI: vesta ui pair phone
```

## What exists

- Every building block is there; the gap is that none is reachable without reading the README. `vesta host check`
  (internal/preflight) already has fixes per finding; `vesta cookbook init`; `vesta berth install` (pinned, hashed);
  `vesta install` (verified, resumable); `vesta fit` (measured, then proofs); `vesta clients add|sync|check`;
  `vesta ui pair`; the control API's `POST /install` and `GET /install` (progress); `AppleCardID` (card from `sysctl`
  brand and memory); every card's `match.names` for NVIDIA name matching; the Registry's proofs (`gates`, `tps`,
  `prefill`) per recipe.
- `executor: local` runs on Linux (the walk used it), but its guard watches its parent with kqueue, a macOS call, and it
  refuses container launches with a Mac message.
- `go:embed` covers only the web UI and omp's extension: the unit and the plist are not in the binary.
- `macos.yml` builds `vesta-darwin-arm64` as an Actions artifact (login needed, expires); there is no other build.
- `docs-site` generates the Start pages from README sections (`sync.mjs`); a README section is all a Quick start needs.
- `internal/ui/devserver` has `-fixture empty` (one Host, nothing to run), the right place to build the first-run state.

## Design

Nine pieces. 1 to 4 are the spine (install, doctor, recipes that just work, init); 5 and 6 make the first answer and
connect the tools; 7 and 8 are the Web UI and the docs; 9 is hardware. The order in [Slices](#slices-kata-cards) follows
the dependencies.

### 1. Releases and `install.sh`

- Tags `v0.1.0` and on. `.github/workflows/release.yml` on a tag: build (`CGO_ENABLED=0`; the sqlite driver is pure Go)
  for `linux/amd64`, `linux/arm64`, `darwin/arm64` with `-X main.Version=<tag>` and the commit, tar.gz each, write
  `checksums.txt`, publish a GitHub Release with generated notes. goreleaser does all of it with one file; a plain
  matrix job does too. Either is fine, the choice is the implementer's (the artefact names are the contract:
  `vesta_<version>_<os>_<arch>.tar.gz`).
- `site/install.sh`, served at `https://getvesta.app/install.sh` (the landing is published by Genar). POSIX `sh`:
  detects OS and arch, resolves the latest release (or `VESTA_VERSION`), downloads, verifies the sha256 against
  `checksums.txt`, installs to `~/.local/bin` (or `VESTA_BIN_DIR`), never uses `sudo`, prints the `PATH` line to add when
  the directory is not on `PATH`, and ends with `run: vesta init`. It refuses an unsupported OS or arch and says what is
  supported. It is short enough to read in a screen and the page shows how to read it before running it.
- `vesta version` prints the tag and the commit; `vesta --version` and `-v` are accepted. `go install
  github.com/vestahq/vesta/cmd/vesta@latest` works unchanged and now resolves to a tag; it stays documented as the
  developer path.
- Upgrade is re-running `install.sh`. `vesta doctor --online` warns when a newer release exists. No `self-update` (see
  decisions).

### 2. `vesta doctor`

`vesta host check` plus the checks a first run needs, grouped so the first line is what blocks:

```
$ vesta doctor
blocking
  fail  docker: the NVIDIA container toolkit is missing (docker has no gpu runtime): models in containers cannot see the card
        fix: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html  (Ubuntu: sudo apt install nvidia-container-toolkit && sudo nvidia-ctk runtime configure --runtime=docker && sudo systemctl restart docker)
good to fix
  warn  PATH: ~/.local/bin is not on PATH; add: export PATH="$HOME/.local/bin:$PATH"
ok      card rtx-4060-laptop-8gb (NVIDIA GeForce RTX 4060 Laptop GPU, 8 GiB) ... 9 more
1 blocking, 1 to fix, 9 ok
```

- New checks, each with its copy-paste fix and never a `sudo` run by Vesta: `vesta` and `berth` dirs on `PATH`; Docker
  reachable by this user (the `docker` group / socket permission) and its GPU runtime (`docker info` runtimes or a CDI
  device; `--deep` runs a tiny image with `--gpus all` to prove it); a systemd user session and `XDG_RUNTIME_DIR`, linger
  (`loginctl enable-linger`); port 7700 free; Berth's own GPU inventory result translated (`no supported GPU backend` is
  "this card is not supported by Berth: Vesta runs on NVIDIA and AMD RDNA3/RDNA4 on Linux, and Apple Silicon on macOS;
  `vesta init --cpu` runs a CPU evaluation Host"); the card named in `host.json` against the card in the machine; free
  disk against the Host's store; recipe kinds vs the Executor (a container recipe on a macOS Host says it is not
  installable there, with the Registry recipe's actual `install`).
- `vesta host check` stays as an alias. `--json` is the same findings, grouped. Exit 1 only for blocking findings.
- The honest-error fixes that belong with it, found in the walk: `vesta up` and the Web UI's Start say `no readable GPU
  sample: run vesta doctor` when the sampler cannot read the card, not `card contested: other processes hold 0.0 GiB`;
  `vesta fit` says `fits: unknown` instead of `yes` in that case; the local executor's container refusal names the actual
  OS and the real reason; `berth install` prints the reason for a failed `systemctl --user` (and `vesta doctor` tells
  what to do when there is no user session); `vesta` with no arguments prints a short "getting started" page (five
  commands) and `vesta help` the full list, grouped; the endpoint's 500 for a missing dialect (it goes away with piece 3, but any other
  Cookbook mistake) names the file to edit.

### 3. Registry recipes run with no Cookbook edits

- **Dialects.** A launch with no entry in `vesta/dialects.json` gets Vesta's built-in default for its engine family
  when it has one (an embedded `dialects.default.json`, keyed by the launch's `engine`: `tabbyapi`, `basalt`; a family
  that serves models with different chat templates, llama.cpp and vLLM, has none) and `passthrough` otherwise: a Dialect
  that sends the request to the engine as the client sent it. (`none` is not the fallback: it is the classifier's
  Dialect and refuses chat requests.) `vesta cookbook check` reports a launch that ends up `passthrough`, when the
  Cookbook's own recipes or an alias use it, as a warning (`reasoning effort is not translated for ...`), not an error;
  an explicit entry in the Cookbook still wins; an unknown dialect name stays an error. This relaxes today's rule ("a
  recipe whose launch has no entry fails `vesta cookbook check`"); decision 4.
- **Aliases.** `vesta alias add NAME RECIPE`, `vesta alias rm NAME`, `vesta alias ls`: they write `vesta/aliases.json`
  atomically (as Drafts write theirs) and, when the Cookbook is a git repo, commit it. NAME defaults to the model's short
  name (`lfm3-1.7b`) when unique. `vesta/default.json` is set when the first alias is added. The Web UI's Install and
  `vesta try` do the same, so a recipe a user installed is reachable by a name that has no dots in it.
- **`clients sync` without an alias** says `no alias yet: vesta try, or vesta alias add NAME RECIPE`, not `no alias runs on
  the Fleet's cards [...]`, and still writes the section so a tool that is already configured keeps its provider.

### 4. `vesta init`

One command that does the whole of README "Set up a Host" for this machine, idempotent (a second run repairs what is
missing and changes nothing else), safe (`--dry-run` prints every file and command; an existing `host.json` is never
overwritten without a `.bak` and a question), and short (at most three questions, all with defaults; `--yes` asks none).
Flags: `--yes`, `--dry-run`, `--card ID`, `--name NAME`, `--cookbook DIR`, `--executor berth|local`, `--cpu`,
`--no-service`.

1. **Detect** OS and arch; GPUs: `nvidia-smi` name and memory matched against the Catalog's `match.names`, AMD through
   sysfs, Apple through `sysctl` with `AppleCardID`. A card with no Catalog entry is offered its nearest smaller one with
   the words "no proofs for your card; Vesta will estimate". `--card` skips the question. Question 1: "I found NVIDIA
   GeForce RTX 4060 Laptop (8 GiB): rtx-4060-laptop-8gb. Right? [Y/n]".
2. **Prerequisites** as in `vesta doctor`, printed with the distro's commands (`apt`, `dnf`, `pacman`, `brew`), never
   run. Blocking ones stop `init` before it writes anything, with the same text as `doctor`.
3. **Registry.** `git clone --depth 1 https://github.com/sybil-solutions/local-ai-registry` into
   `$XDG_DATA_HOME/vesta/registry-repo` and `registry` set to its `registry/` subdirectory (no symlink, no guessing a
   subdirectory); with no `git`, the GitHub tarball of the default branch over https. `vesta registry update` pulls it.
   Registry updates are never automatic (ADR 0016: it is shared).
4. **Cookbook.** `vesta cookbook init` in `~/vesta-cookbook` (question 2: where; it is the user's, a git repo they may push
   anywhere) and `cookbook` set in `host.json`.
5. **Executor.** Linux with a Berth-supported card: `vesta berth install`. macOS: `local`. Anything else: stops with the
   `doctor` text, or, with `--cpu` (decision 5), `executor: local` and the CPU card.
6. **`host.json`.** `name` from the hostname, the detected card, loopback `listen`. Question 3 only when Tailscale is
   present: "Also listen on your tailnet address 100.x.y.z (to reach the Web UI from your phone, and to join a Fleet
   later)? [y/N]". Never `0.0.0.0`.
7. **Service.** `vesta service install` (new; below), `systemctl --user enable --now` or `launchctl bootstrap`, linger
   attempted without `sudo` and otherwise printed as the one command to run. Waits until `vesta ps` answers.
8. **Finish.** Runs `vesta doctor`, prints the pairing URL and QR for the Web UI, and `next: vesta try`, with how long it
   took.

`vesta service install|uninstall|status` embeds the unit (`deploy/vesta.service`) and the plist template
(`deploy/app.getvesta.vesta.plist.in`) in the binary (`go:embed` from a package next to `deploy/`, so the files in the
repo stay the single source) and replaces the README's `cp` and `sed` steps. `deploy.sh` keeps working unchanged.

### 5. First model by capacity: `vesta suggest` and `vesta try`

`vesta suggest [--n 3] [--max-download 8GiB] [--json]` lists recipes to try first; `vesta try [RECIPE]` takes the first
(or RECIPE), installs, adds an alias, starts, sends one request, and prints the answer and its speed (the transcript
above). Both are thin over existing code (Catalog, `fit`, `install`, `up`, the endpoint).

Selection, a pure function (`internal/starter`) with a table test over a Registry snapshot:

1. Candidates: recipes of this Host's cards (Registry and Cookbook) whose launch this Host can install and run: a
   container image with Docker and its GPU runtime, an archive, a Nix package only when Nix is present; a launch whose
   `install` is a pip or shell hint is not a candidate (it is shown by `suggest --all` with `install it yourself`).
2. Fits: `fit` says yes with a reserve of 15 % of the card's memory, and the disk has the weights plus 5 GiB.
3. Evidence: a proof for this exact card whose `gates` include `chat` and `tools` (the first answer should survive a
   coding tool), speed at least 20 tok/s.
4. Download: at most `--max-download` (default 8 GiB), so the first answer comes inside the budget.
5. Order: Artificial Analysis index (the Models view's own), then size ascending. The Cookbook's `vesta/starter.json`
   (a list of model names) overrides the order for an owner who has an opinion.

With no candidate (`apple-m1-8gb`, today), it says why in the doctor's words and names the closest option (a smaller
quant, the CPU model), never a blank list. The Registry has 2 recipes for an 8 GB RTX 4060 laptop and 14 for a 12 GB
RTX 3060: the policy must work with 2 and not drown in 14.

### 6. `vesta connect`

`vesta connect [HARNESS...|--all] [--test]`: for each named Harness (default: those found on `PATH`: `claude`, `codex`,
`opencode`, `omp`, `pi`, `hermes`): `clients add` if absent (name = harness), `clients sync`, `clients check`, then print
the line that starts it with Vesta (`claude --settings ~/.config/vesta/claude-code.settings.json`, `codex --profile
vesta`, ...). `--test` sends one request with the Harness's own key and prints the answer. A Harness not on `PATH` is
skipped with its install link; `--force` writes its config anyway. `vesta connect other` prints the base URL, the key
file and a `curl`. It needs one alias; without one it runs `vesta try` first after asking.

### 7. Web UI: first run

- A **Get started** card at the top of Telemetry while the Host has served no request, four steps with live state:
  Host healthy (the doctor summary, each blocking finding with its fix), a model installed (the suggested recipe, an
  **Install and start** button over `POST /install`, with progress from `GET /install`; the same command to copy),
  a tool connected (the Harnesses `vesta connect` found, the command to copy), the first request (a `curl` with the
  key, done when the requests table gets its first row). The card goes away for good, per browser, after step four or on
  dismiss.
- The Models view's **Not installed** row gets an Install button; Start on a model that is not installed starts the
  install first (asks once). Start errors use the doctor's wording, not `Card contested ... 0.0 GiB`.
- No GPU widgets where there is no GPU: no `Free the GPU`, no VRAM meter, a host-kind label, as the unified-memory words
  already do for a Mac. An empty Models list explains itself: "No Registry recipe is proven on rtx-xxxx; closest
  cards: ...".
- `vesta ui pair` prints the URL for the address the user can reach (the tailnet address when `listen` has one) and says
  so when it is loopback only ("open it on this machine, or `ssh -L 7700:127.0.0.1:7700 host`").
- Built and checked in the dev server's `empty` fixture; `internal/ui/devserver/check.mjs` and a new screenshot of the
  first-run card go in the same commit (`scripts/uicheck.sh` green).

### 8. Docs

- A **Quick start** at the top of the README and the docs site (the generator maps a README section to a page; one new
  entry in `sync.mjs`), five screens at most: the requirements table, the four commands above with their expected
  output, "what you have now", and where to go next. The landing page's hero gets the `install.sh` line and the same
  table, and its "Good to know" stops saying "Linux with NVIDIA cards" while the README has a Mac.
- The requirements table is the single statement of support:

  | Machine | Status | Needs | First model |
  |---|---|---|---|
  | Linux, NVIDIA | works, daily-driven | Docker with the NVIDIA container toolkit (Nix only for Nix launches) | chosen by `vesta try` |
  | macOS, Apple Silicon | experimental | none (engines are archives) | chosen by `vesta try` once piece 9 lands |
  | Linux, AMD RDNA3/RDNA4 | Berth supports the card; no Vesta walk yet | Docker with ROCm devices | not promised |
  | Linux, Intel, older AMD, CPU | not supported (CPU evaluation mode if decision 5) | | LFM3 1.7B |
  | Windows | not supported | | |

- "Set up a Host" becomes "Set up a Host by hand" for what `init` automates (the details, and the Fleet), starts with a
  pointer to `vesta init`, and no longer asks a user with `go install` to `cp deploy/...`. "Moving existing services in"
  moves to Operate. The CLI reference gains `init`, `doctor`, `try`, `suggest`, `connect`, `alias`, `registry`,
  `service` (`docs_test.go` fails without them). The README's `Commands` list too (`readme_test.go`).
- A "Troubleshooting" page keyed by `vesta doctor` finding names.

### 9. Hardware the walk could not pass

- **macOS.** Accept the Registry's Metal launches as they are: an `install` of the form `https://...tar.gz#sha256=<hex>`
  on a launch whose backend is `metal` is the archive kind, as if it said `archive:`; the Registry is shared and read-only
  (ADR 0016), so Vesta adapts, and the Registry may adopt `archive:` later. `vesta install` never says `already
  installed` for a launch whose engine directory is not there. Pip and shell `install` hints are shown as "not installable
  by Vesta: run ..." and excluded from `suggest`. Ship the Metal engine profile and Apple cards with `cookbook init` on a
  Mac so the README's `testdata/apple` copy is not needed. The release binary for `darwin/arm64` is piece 1's, so `go
  build` is not a Mac user's first step.
- **CPU evaluation mode** (decision 5). The local executor runs container launches on Linux without `--gpus` when the
  card's backend is `cpu`; its guard watches its parent on Linux through `prctl(PR_SET_PDEATHSIG)` set by the guard
  itself (kqueue stays for macOS); the refusal text names the OS it is on. `vesta init --cpu` writes `executor: local`
  and the `x86-64-avx2-cpu` card; `vesta try` picks LFM3 1.7B (the Registry's CPU proof is 49.6 tok/s on an Intel Core Ultra
  9). It is labelled "evaluation" in `doctor`, the Web UI and the docs. It also lets CI run the product end to end.
- **AMD and Intel** stay a doctor message until someone proves a card through the Registry's lab; the message says which
  Berth and Vesta support.

### Verification

- **Unit and table tests** for every piece: detection (a recorded `nvidia-smi -L`, sysfs and `sysctl` per card), the
  starter policy over a Registry snapshot, `init`'s file plan under `--dry-run` golden files, `doctor` findings from
  fake `Env`s, `alias`' atomic write, the archive-form acceptance.
- **`scripts/onboarding-smoke.sh`**, the acceptance test and a CI job (nightly and `workflow_dispatch`, not per
  pull request: it pulls 1.2 GiB): in a fresh `ubuntu:24.04` container with Docker, `install.sh` from the release (or the
  local build), `vesta init --yes --cpu`, `vesta try`, a `curl` with the key, `vesta connect other`; prints the budgets
  above and fails over them. It is the machine form of the audit.
- A **fresh-machine walk** by Genar on the GPU Host that is not in daily use, for NVIDIA, and the borrowed-MacBook
  protocol of the macOS design for Mac, with the Quick start only, timed. Filed as a card per deviation.

## Decisions

These stand unless Genar changes them.

1. **Order.** Spine first: releases, `doctor` with the honest errors, recipes that just work, `init`; then `try`,
   `connect`, the UI and the docs. A stopgap Quick start (a README section that is true for today's path, twelve lines)
   ships in the first week so the public repo's front page is not the 1,100-line README.
2. **Nothing runs as root.** `init` and `doctor` print the `sudo` command and never run it. No Docker, NVIDIA toolkit or
   Nix installation by Vesta.
3. **No telemetry on installs.** No ping from `install.sh` or `init`; `doctor --online` and the update check are explicit.
4. **The Registry stays unmodified and shared** (ADR 0016). Everything Vesta adds for a first run lives in the Cookbook,
   in Vesta's embedded defaults or in `vesta init`'s output.
5. **`host check` stays**, as an alias of `doctor`, and so does `go install`.
6. **The Fleet is not part of the first run.** `vesta host add` is the "next step" the Quick start ends with.

## Open decisions for Genar

Resolved 2026-12-14: Genar accepted the recommendation of each. The cards are `ready-for-agent`.

1. **Cut `v0.1.0` and start publishing GitHub Releases** (linux amd64 and arm64, darwin arm64, `checksums.txt`, no code
   signing in v1)? *Recommended: yes, tag-driven, a `0.x` scheme until the CLI settles.* It is the only way `@latest` and
   an installer stop pointing at an arbitrary commit.
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
2. **Host `install.sh` at `getvesta.app/install.sh`**, published with the landing, as a checked `curl | sh`? *Recommended:
   yes; Homebrew tap and a `.deb` later, if people ask.*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
3. **May `vesta init` write to the home directory and start the service on its own** (Registry clone, a Cookbook at
   `~/vesta-cookbook`, a user systemd unit or LaunchAgent), with `--dry-run` and three questions? *Recommended: yes, never
   with `sudo`.*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
4. **Relax the dialect rule**: a launch without a `dialects.json` entry gets the built-in default or `none` and a warning,
   instead of an error and a 500? *Recommended: yes; it is the one rule that stops a Registry recipe from running as
   is.* Today's README says the opposite.
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
5. **Support a CPU-only Linux Host as "evaluation"** (local executor plus Docker, `--cpu`, LFM3 1.7B)? *Recommended:
   yes: it lets a stranger try Vesta without a GPU and lets CI prove the whole path. Cost: a Linux guard (a day).*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
6. **How is the first model chosen?** Computed from the Registry's proofs (fits with 15 % headroom, `chat` and `tools`
   gates, at most 8 GiB to download, ordered by index) with an owner override file, or a hand-curated list per card
   class? *Recommended: computed, with `vesta/starter.json` as the override; a curated list rots with the Registry.*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
7. **Accept the Registry's plain `install: URL#sha256` for Metal launches as the archive kind** (rather than waiting for
   the Registry to adopt `archive:`)? *Recommended: yes, accept both.*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
8. **`vesta doctor` as the name, `host check` kept as an alias?** *Recommended: yes.*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
9. **What may the Quick start promise?** NVIDIA on Linux and Apple Silicon (marked experimental), with AMD, Intel and CPU
   listed as "not yet" until proven. *Recommended: exactly that.* Listing AMD RDNA3/4 as supported needs one real walk
   on a Radeon first.
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.
10. **Should the Web UI be able to install and start a model** (an Install button, `POST /install` exists)? Until now the
    UI never starts a download. *Recommended: yes; it is the empty state's one button.*
   - **Decision, 2026-12-14: accepted.** Genar accepted the recommendation.

## Done when

- On a fresh `ubuntu:24.04` container with Docker, `scripts/onboarding-smoke.sh` is green and prints each budget
  met; it runs in CI nightly.
- On a Linux NVIDIA Host and on an Apple Silicon Mac, a person who has only the Quick start reaches a first answer
  through `vesta try` and a configured coding tool through `vesta connect`, timed, with no hand-edited Cookbook file.
- `vesta doctor` on the walk's failures (no GPU, Docker without the toolkit, no user session, `PATH`, a card not in the
  machine, a container recipe on a Mac) names each cause and its fix, and `vesta up`, `vesta fit`, the endpoint and the
  Web UI never say `card contested ... 0.0 GiB` for a missing card.
- `go install ...@latest` and the release binary report the same `vesta version`; the README, the landing page and the
  docs site say the same thing about what is supported; `scripts/check.sh`, `scripts/docscheck.sh` and
  `scripts/uicheck.sh` are green.

## Slices (kata cards)

Cards are `needs-triage` until the decisions above are answered; the ones that need Genar's answer say `## Review:
decision`.

1. Releases and `install.sh`: the tag workflow, the three binaries, checksums, `vesta version`, `site/install.sh`.
   (Decisions 1 and 2.) (kata t0vk)
2. `vesta doctor`: the new checks, grouped output, `host check` alias, and the honest errors in `up`, `fit`, the local
   executor, `berth install`, and `vesta` with no arguments. (kata kbjq)
3. Registry recipes without Cookbook edits: dialect defaults, `vesta alias`, `clients sync` without an alias.
   (Decision 4.) (kata nhxp)
4. `vesta init` and `vesta service install`: the embedded unit and plist, the Registry clone, the three questions.
   Needs 2 and 3. (kata nqsr)
5. `vesta suggest` and `vesta try`. Needs 3. (kata 2r7d)
6. `vesta connect`. Needs 3. (kata kb72)
7. Web UI first run: the Get started card, Install button, no-GPU widgets, pairing text. Needs 5 for the suggested
   recipe. (Decision 10.) (kata 532h)
8. Quick start and docs: README section, landing, requirements table, Set up a Host by hand, Troubleshooting, a stopgap
   version in week one. (kata 8ehe)
9. macOS first run: the Registry's Metal `install` form, "not installable" hints, the Apple Cookbook seeds in
   `cookbook init`. (Decision 7; the macOS design's own trial protocol stays.) (kata 082v)
10. CPU evaluation mode on Linux and `scripts/onboarding-smoke.sh` with its CI job. (Decision 5.) Needs 4 and 5. (kata czsn)

## Not in scope

- Windows and WSL as a Host; Intel Arc and AMD cards Berth does not support (a doctor message only).
- Installing Docker, the NVIDIA toolkit, Nix or drivers for the user; anything that needs `sudo`.
- Fleet setup (`vesta host add`) inside `init`; Tailscale installation (`init` only notices an address).
- A `self-update` command, signed releases, a Homebrew tap, `.deb` and `.rpm` packages, winget (all later, on demand).
- A model downloader beyond `vesta install` (no search, no HuggingFace browsing in the UI), model quality evaluation.
- Install telemetry of any kind.
- Changing the Registry's own format; `archive:` adoption there is a request to Sybil, not a task here.
