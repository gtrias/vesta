# Onboarding audit: install to first answer, as a stranger (2026-12-14)

vestahq/vesta is now public. This is what a person who has never seen it meets between "I read the landing
page" and "my coding tool got an answer from my GPU", walked for real in a throwaway environment, with timings, every
error and every place a newcomer has to read code or guess. The design that follows from it is
[2026-12-14-install-onboarding-design.md](../superpowers/specs/2026-12-14-install-onboarding-design.md).

## How it was walked

- **Environment.** A fresh `ubuntu:24.04` container (no Go, no git, no Nix, no `~/.config/vesta`, no Cookbook, no
  Registry), then a second container from the same image with Docker (`docker.io`, its own daemon) so engine images
  could be pulled and run. A user `newbie` with an empty `$HOME`. No GPU, no systemd, no Tailscale. Nothing of any real
  Host was touched.
- **Read as a newcomer first:** <https://getvesta.app/>, <https://getvesta.app/docs/> and its "Set up a Host" page, the
  README. Then followed them literally.
- **Not walked, so everything about it below is read from docs and code and marked [INFERENCE]:** a real NVIDIA or AMD
  card, the systemd unit, macOS. The no-GPU path was walked to its end; the Apple path as far as a Linux process can
  (`vesta install`, `fit` and `up` do not depend on the OS up to the point named).
- Times are wall clock on a 100 Mbit link, run once, so read them as orders of magnitude.

## The path, step by step

What the docs tell a newcomer to do ("Set up a Host", 7 steps, then "Connect a Harness"), what happened.

| # | Step | Time | What happened |
|---|---|---|---|
| 0 | Prerequisite the docs state: Go 1.27 or later | 84 s | `apt install golang-go git curl` gave Go 1.22.2. Nothing on the landing or in step 1 says which Go the distro must have. |
| 1 | `GOBIN=~/.local/bin go install github.com/vestahq/vesta/cmd/vesta@latest` | 44 s | Worked, through Go's own toolchain switch: `requires go >= 1.27; switching to go1.27.5`, then it downloaded that toolchain and the modules. The build is a 24 MB binary. `@latest` resolved to `v0.0.0-20261214133815-ea38f34c6f3d`: four commits behind `main` (the macOS archive install, the LaunchAgent and the prove-only prerequisites docs are missing). The repo has no tags and no releases (`gh release list` is empty). |
| 1b | Is it on `PATH`? | | No. `which vesta` is empty until the user adds `~/.local/bin` (Ubuntu's `.profile` does only when the directory existed at login). Not mentioned. |
| 2 | First command, `vesta` | 7 ms | A 40-line usage dump, exit 2. `vesta --version` is "unknown command" plus the same dump; the version is `vesta version`, and it prints the pseudo-version above. |
| 3 | `vesta host check` before any config | 5 ms | Good: names the file, prints a `host.json` to copy. But the example's card is `rtx-5090-32gb` while the docs site's example is `rtx-4060-laptop-8gb`; nothing says where card ids come from. |
| 4 | `vesta berth install` | 1.4 s | Downloaded the pinned Berth, wrote `berth.toml`, then `[ERROR] systemctl --user daemon-reload failed:` with an empty reason (no systemd user session in a container; same in WSL without systemd, or `su` without a login session). |
| 5 | `vesta cookbook init ~/src/vesta-cookbook` | 0.13 s | Good: creates the layout and a README that says what goes where, one commit. The directories are all empty and `aliases.json` is `{}`. |
| 6 | `git clone https://github.com/sybil-solutions/local-ai-registry` | 3.9 s | 12,441 files, 6.4 MB. `registry` must be its `registry/` subdirectory, so the clone was symlinked to the default `~/.local/share/vesta/registry`. `host check` does catch a wrong path (`registry: ... has no cards/ directory; fix: ...`), once there is a `host.json`. |
| 7 | Write `host.json` | | By hand. The user must find the card id in `registry/cards/<vendor>/` (100 cards with recipes, 5 vendors). `vesta host check` accepts any id the Catalog knows and does not compare it with the card in the machine. |
| 8 | `vesta host check` | 0.15 s | `7 ok, 3 warn, 1 error`. Each line has a fix. Berth's socket was the error (no berthd). |
| 9 | Start `berthd` by hand | | It exits at once: `[ERROR] gpu inventory: no supported GPU backend: need nvidia-smi or Linux amdgpu with an RDNA3/RDNA4 discrete GPU or Phoenix APU`. On Linux every Host needs Berth, and Berth needs such a card: a CPU-only, Intel Arc, older AMD or Nouveau machine stops here. |
| 9b | Workaround found by reading `internal/config`: `"executor": "local"` in `host.json` | | `host check` is then clean, `vesta serve` starts and the endpoint answers. Not in the Linux docs. |
| 10 | Install a first model: `vesta models`, then `vesta install lfm3-1.7b.llama.cpp.32k` | 53 s | The Registry's only CPU recipes are two LFM models. `vesta models` showed two recipes for the card, with a hint on how to install. The install was good: 1001 MiB checked against the hub's hashes, `ghcr.io/ggml-org/llama.cpp` pulled by digest, progress shown. Needs Docker, which `host check` reported as a warning, then OK once present. The recipe id is a long dotted name the user must copy from `vesta models`. |
| 11 | `vesta up lfm3-1.7b.llama.cpp.32k` | 25 ms | `card contested: other processes hold 0.0 GiB; ... needs 1.1 GiB free; ... or vesta up --force`. Wrong: there is no card, and `vesta fit` had just said `fits: yes`. `--force` then says `is a container launch and this Host has no Berth: Docker on a Mac has no Metal, so a container cannot use the GPU`, on Linux. **No first answer is possible on a Host without a Berth-supported GPU.** |
| 12 | A request, `curl :7700/v1/chat/completions` | 7 ms | 401 `missing API key` (right). With a key from `vesta clients add scratch --harness other`: 500 `server_error`: `x86-64-avx2-cpu/lfm3-1.7b.llama.cpp.32k: no dialect for launch "llama.cpp-lfm3-1.7b-qad-q4-0-32k-cpu-docker"`. The message does not say where a Dialect is written. |
| 13 | `vesta clients add` for claude-code, omp, opencode, codex, then `vesta clients sync` | 0.1 to 0.7 s each | Four errors: `no alias runs on the Fleet's cards [x86-64-avx2-cpu]`. An alias is a line in the Cookbook's `vesta/aliases.json`; there is no command to write one. The shape is in the Cookbook README and in the README's "Cookbook files" table, 700 lines below the setup steps. |
| 14 | Hand-write `aliases.json` | | `{"lfm": "x86-64-avx2-cpu/lfm3-1.7b.llama.cpp.32k"}`. `vesta cookbook check` now fails with `alias "lfm": ...: no dialect for launch ...`; it said `ok cookbook: 0 recipes` before, because it only checks what an alias reaches. |
| 15 | Hand-write `dialects.json` | | `{"<launch id>": "none"}`; the valid names (`basalt`, `llamacpp-inkling`, `llamacpp-qwen4`, `tabbyapi`, `vllm-qwen3`, `none`) are in the README only. Nothing explains what a Dialect is to someone who does not know that engines take reasoning effort differently. |
| 16 | `vesta clients sync` again | 8 ms | omp, OpenCode and Codex now `ok`. Claude Code: `section myhost has no models`. OpenCode's file got a `vesta` provider with `"models": {}`, since nothing is startable. `~/.omp` and `~/.codex` were created though neither tool is installed. |
| 17 | `vesta ui pair browser` | 6 ms | Good: URL plus QR, single use, 10 minutes. The page paired at once. |
| 18 | Web UI, empty Host | | See [the Web UI](#the-web-ui-on-a-first-run). |

Path total (machine time only, without reading and guessing): about 4 minutes, of which 84 s were Go from apt and 53 s
the model. **The first answer was never reached.** On this Host nobody can reach it without a Berth-supported GPU.

Counting what a newcomer must do on a Linux NVIDIA Host that has none of these yet, from the docs: install Go, install
vesta, fix `PATH`, `vesta berth install`, init a Cookbook, clone the Registry and link it, write `host.json`, fetch the
unit from the repo (step 7 says `cp deploy/vesta.service`, which needs a clone, while step 1 offered `go install`),
enable linger, `vesta install` a recipe, write an alias, write a dialect, `vesta up`, `clients add`, `clients sync`, plus
Docker with the NVIDIA container toolkit and, for a Nix launch, Nix. About 16 actions and three hand-written files,
none of the three explained in "Set up a Host".

## Hardware outside "Linux with an NVIDIA card"

- **NVIDIA** [INFERENCE: not run, no card]. At least 362 of the 425 Registry recipes for NVIDIA cards name a launch with a container image (the other 63 go
  through an engine profile), and those need `docker run --gpus all`. In the second container, with
  Docker but without the NVIDIA container toolkit, that is
  `docker: Error response from daemon: could not select device driver "" with capabilities: [[gpu]]`. `vesta host check`
  only asks that Docker answers (`ok docker: /usr/bin/docker answers`), so a missing toolkit shows up at the first
  `vesta up`, as a failed start. The README documents Nix setup (root, `trusted-users`, `tmpfiles.d` links for CUDA
  libraries) in the middle of "Install a recipe", not the toolkit.
- **AMD.** Berth supports RDNA3 and RDNA4 discrete cards and the Phoenix APU only, per its own error. The Registry has
  14 AMD cards and 50 AMD recipes. Older AMD (RDNA2: `rx-6700-xt-12gb`, `rx-6800-xt-16gb` are Registry cards), Intel Arc
  (5 cards, 39 recipes) and CPU have a Registry card and recipes and no way to run them: `host check` calls the card
  known and says nothing about Berth.
- **No GPU.** See steps 9 to 12: a clean `host check` with `executor: local`, a catalog that lists two CPU recipes, a
  working install, then a refusal at `up` with a message about macOS. A CPU Host cannot be used even to try Vesta.
- **Apple Silicon** [INFERENCE for the run on a Mac]. README has a Mac section (archive install, Metal llama.cpp,
  launchd). Three gaps found from Linux, where the same code runs:
  1. The Registry's Metal launches pin the engine as `"install": "https://github.com/ggml-org/llama.cpp/releases/...tar.gz#sha256=..."`,
     and Vesta's archive kind wants `archive:<url>#sha256=<hex>`. With the Registry's recipe
     (`lfm3-1.7b.llama.cpp.256k` on `apple-m1-max-64gb`), `vesta install` printed
     `already installed` without unpacking anything, and `vesta up` died with
     `exit status 127: vesta guard: fork/exec .../llama-b12588/llama-server: no such file or directory`.
  2. The two recipes the Registry has for a small Mac (`apple-m1-8gb`) are a container launch (refused on a Mac) and an
     MLX launch whose `install` is a `python3 -m pip install ...` hint. `vesta fit` says `fits: no ... launch needs
     0.0 GiB RAM, 0.0 GiB disk`; `vesta install` downloaded 1.7 GiB of weights anyway.
  3. The README's own Mac recipe is the example Cookbook under `internal/cookbook/testdata/apple` in the source
     tree: a user who installed with `go install` or the CI artifact has no copy. The CI artifact
     (`vesta-darwin-arm64`, `.github/workflows/macos.yml`) is a GitHub Actions artifact, which needs a GitHub login and
     expires. And the `plist` step needs `deploy/app.getvesta.vesta.plist.in` from a clone, again.

## The Web UI on a first run

Paired and opened at `http://<host>:7700/ui/`, empty Cookbook, one alias, nothing installed, CPU Host:

- It works and looks finished. The Models view found both CPU recipes of the card, with the Registry's lab speed
  (49.6 tok/s) and `Proven · Frozen`. Good.
- The rail shows `VRAM NOW —`, a `Free the GPU` button and `Nothing is running.` on a Host that has no GPU. The VRAM
  chart says `No samples in this window yet.`; the events axis shows the red "Failure" triangles of my own failed starts.
- Nothing tells a first-timer what to do next. The only hint is `Only this Host. vesta host add NAME adds another.` There
  is no checklist (check ok, model installed, tool connected, first request), no copy-paste command for the first
  install, and the Models view has **no Install button**: a recipe is tagged "Not installed" and Start answers with
  a toast (`lfm: Card contested: other processes hold 0.0 GiB; ... needs 1.1 GiB free.` plus "Start anyway"). The
  install is a CLI-only step.
- Pairing needs a shell on the Host, then a browser that can reach port 7700 without TLS. For a headless Linux box that
  is a tailnet address or an SSH forward; nothing in the CLI output says so (it prints the first `listen` address).

## Friction list, ranked

Severity: **S1** stops a stranger before a first answer; **S2** makes them read code or guess; **S3** paper cuts.

### S1 — stops the first answer

1. **A Registry recipe cannot answer a request without three hand edits in the Cookbook.** An alias
   (`vesta/aliases.json`) and a dialect (`vesta/dialects.json`) in the Cookbook, neither created by a command, neither in
   the setup steps. Failures: `clients sync` `no alias runs on the Fleet's cards`; the endpoint's 500
   `no dialect for launch ...`; `cookbook check` silent until an alias exists. Evidence: steps 12 to 16.
2. **No GPU that Berth supports, no Host, and no honest message.** Berth exits with `no supported GPU backend`; the
   documented workaround (`executor: local`) is undocumented for Linux and then refuses containers with a Mac message;
   `vesta up` blames a contested card that does not exist; `vesta fit` says `fits: yes`. Evidence: steps 9 to 11. This
   also blocks CI: nothing can run the product end to end on a GitHub runner.
3. **`go install ...@latest` is the only install, with no tags and no releases.** It needs Go 1.27 (works on Ubuntu 24.04
   only through the toolchain download, 44 s; [INFERENCE: Go older than 1.21, such as Ubuntu 22.04's 1.18, cannot
   switch and fails with a "go.mod requires newer Go" style error]), and the version it picks is whatever the Go proxy
   cached, here four commits behind `main`: the macOS support announced the same day is not in it. `vesta version` prints
   a pseudo-version. There is no checksum, no upgrade path except repeating the command, and no way to say "I have
   v0.1.0". A Mac user has no binary to download.
4. **A Mac cannot run a Registry recipe.** Registry Metal launches use a URL form Vesta does not read as an archive
   (`install` says "already installed", `up` exits 127); the other Mac recipes are Docker or pip. Evidence: Apple section.

### S2 — read code or guess

5. **The unit and the plist exist only in the repository.** Step 7 says `cp deploy/vesta.service ~/.config/systemd/user/`
   right after step 1 offered `go install`; the Mac section needs `deploy/app.getvesta.vesta.plist.in` and a `sed`.
   Nothing embeds them in the binary (`go:embed` covers only the web UI and the omp extension).
6. **The card id is a guess.** `host.json` wants an id from the Registry's `cards/`; the printed example and the docs
   site's example differ, and `host check` does not compare with the real card. A wrong id makes `Fit` and the Models
   view answer for another card.
7. **Docker without the NVIDIA toolkit passes `host check`.** The failure shows at the first `vesta up`, in Docker's
   words. Evidence: `could not select device driver "" with capabilities: [[gpu]]`. The docs give no toolkit steps.
8. **No guidance from "installed" to "connected".** Setup ends at "start the unit". The first model, the first request
   and the Harness commands are in different README sections (Run models, Connect a Harness), and the docs site's
   Start section has no first-request page at all. The Quick start the README promises in its second paragraph is two
   lines (`go build`, then "follow Set up a Host and Connect a Harness").
9. **Recipe ids are the only handle.** `lfm3-1.7b.llama.cpp.32k`, `x86-64-avx2-cpu/lfm3-1.7b...`: you copy them from
   `vesta models`. There is no "recommend a model for this card" (`vesta fit` answers for one you already picked; the
   Models view ranks by Artificial Analysis index, not by "what should I install first"). The Registry has 14
   recipes for a 12 GB `rtx-3060-12gb` and 2 for an 8 GB `rtx-4060-laptop-8gb`.
10. **`vesta berth install` fails on any machine with no systemd user session, and the error is empty**
    (`[ERROR] systemctl --user daemon-reload failed:`). Containers, WSL1, `sudo su`. The `host check` text for the
    socket is better (`$XDG_RUNTIME_DIR is empty here`).
11. **Web UI first-run state is a dashboard of empty charts**, shows GPU words on a GPU-less Host, has no install action
    and no hint of the next step.
12. **The Registry wiring is manual.** Clone, pick the `registry/` subdirectory, link it to a default path (or set
    `registry`). `host check` reports a wrong path well; it does not tell a newcomer that the Registry is a separate
    clone to begin with (the docs say so in step 4, after the Cookbook).

### S3 — paper cuts

13. `vesta` with no arguments dumps the whole 40-line command list (exit 2); `--version` is an unknown command.
    No grouping of the 45 commands into "getting started" and the rest.
14. `clients add` writes configs for tools that are not installed (`~/.omp`, `~/.codex` created) and `clients sync`
    writes an empty `models` object. It cannot tell which Harness is on the machine.
15. The docs site's section after "Set up a Host" is "Moving existing services in" (basalt.service, HyperQwen,
    llama-swap): it describes the author's migration, not a newcomer's next step.
16. The landing page's "Good to know" still says "Linux with NVIDIA cards" while the README has a Mac section; the
    README's intro says Linux with NVIDIA and Berth. The docs index says "needs Go 1.27 or later" only on the front page.
17. A running `vesta serve` logs `WARN telemetry sample err="nvidia-smi: exec: ... not found"` and keeps `vesta metrics`
    at `sample unavailable` with no hint why.
18. The pairing URL printed on a headless Host is `http://127.0.0.1:7700/...` when `listen` is loopback, which is
    right for the Host and wrong for the browser on another machine; the QR code encodes it too.

### What already works and must be kept

`vesta host check` (every finding has a one-line fix); `vesta cookbook init` and the README it writes; `vesta fit`'s
reasons; verified, resumable installs with per-file progress; `vesta clients add`'s `next:` lines; `vesta ui pair`
(URL plus QR, single use); the Models view with lab proofs; the dev server and its `empty` fixture for UI work.

## What peers do on a first run

Only for ideas; read from each project's own page on 2026-12-14.

| | Install | First run | Ideas worth taking |
|---|---|---|---|
| **Ollama** | Download for macOS, Windows, Linux; running `ollama` in a terminal "follows the setup prompts" and offers a local model or sign-in | `ollama run gemma4:e2b` downloads and chats (about 7.2 GB, "8 GB of available VRAM recommended"). `ollama launch claude\|codex\|opencode` sets the tool up and offers to install it. | A single verb that goes from nothing to a chat, a hardware note next to the size, a `launch TOOL` verb that configures the Harness. |
| **LM Studio** | Installer; `lms` ships with it and needs the app run once. Headless: `llmster` | In-app Discover tab with curated models, a model loader, Chat. CLI: `lms get`, `lms load`, `lms server start`, `lms chat`. | Curated first list, one chat in the same tool, a daemon verb (`lms daemon up`) next to the server verb. |
| **llama-swap** | Docker image per GPU family (`unified-cuda13`, `unified-vulkan`), Homebrew, WinGet, release binaries for Linux, Mac, Windows, FreeBSD, or source | One binary and one `config.yaml` whose minimum is three lines (`models: model1: cmd: llama-server ... --model x.gguf`); web UI at `/ui/`; an in-UI Help agent that answers questions about the config. | Prebuilt binaries first, a "minimum viable config" that fits on a slide, a Docker tag per GPU family. |
| **Basalt** | Build from source with CMake plus `pip install` and a model download (`hf download`) | A JSON config file and `bin/basalt serve --config ...`, then `curl`. Needs an NVIDIA Blackwell GPU with CUDA 13. | Its Quick start is a single anchor on the landing page, with the hardware requirement stated in the same box as the commands. |

What this adds up to for Vesta: all four get a stranger to a first answer in one or two commands and one config of
three lines at most; Vesta needs about sixteen actions and three hand-written files. Three of the four ship binaries
(none asks for a Go toolchain). Ollama states the hardware next to the model and LM Studio curates the first list; Ollama also has a one-line launcher
per coding tool.
Vesta's differences (Fleet, Berth arbitration, measured fit, Cookbook) are real but belong after the first answer.

## Appendix: commands and outputs quoted above

Run in the second container as `newbie`; `vesta version` was `v0.0.0-20261214133815-ea38f34c6f3d`.

```text
$ vesta host check            (no host.json)
error host.json: /home/newbie/.config/vesta/host.json does not exist; create it with at least:
{ "name": "myhost", "cards": ["rtx-5090-32gb"], "cookbook": "/home/me/src/vesta-cookbook", "listen": ["127.0.0.1:7700"] }

$ berth daemon --gpu all --poll 2s
[ERROR] gpu inventory: no supported GPU backend: need nvidia-smi or Linux amdgpu with an RDNA3/RDNA4 discrete GPU or Phoenix APU

$ vesta up lfm3-1.7b.llama.cpp.32k                    (executor: local, installed)
vesta: start lfm3-1.7b.llama.cpp.32k: card contested: other processes hold 0.0 GiB; lfm3-1.7b.llama.cpp.32k needs 1.1 GiB free; ...
$ vesta up --force lfm3-1.7b.llama.cpp.32k
vesta: start ...: is a container launch and this Host has no Berth: Docker on a Mac has no Metal, so a container cannot use the GPU

$ curl -H "Authorization: Bearer $KEY" :7700/v1/chat/completions -d '{"model":"lfm3-1.7b.llama.cpp.32k",...}'
{"error":{"message":"x86-64-avx2-cpu/lfm3-1.7b.llama.cpp.32k: no dialect for launch \"llama.cpp-lfm3-1.7b-qad-q4-0-32k-cpu-docker\"","type":"server_error"}}

$ vesta clients sync
client claude (claude-code)
  error no alias runs on the Fleet's cards [x86-64-avx2-cpu]
...
$ vesta install lfm3-1.7b.llama.cpp.256k              (card apple-m1-max-64gb, Registry recipe)
lfm3-1.7b.llama.cpp.256k is already installed (vesta install --force lfm3-1.7b.llama.cpp.256k installs it again)
$ vesta up lfm3-1.7b.llama.cpp.256k
vesta: start ...: exit status 127: vesta guard: fork/exec .../run/llama.cpp-metal-lfm3-1.7b-qad-q4-0-256k/llama-b12588/llama-server: no such file or directory
```
