<p align="center"><img src="brand/vesta-avatar.svg" width="96" height="96" alt="Vesta logo: a chip with a flame"></p>

# Vesta

A control plane for local AI models on your own GPU machines (formerly llamOS): it installs and starts models on the
cards each machine has, serves them behind one OpenAI- and Anthropic-compatible endpoint, joins machines into a Fleet,
and writes the configs of coding agents (omp, Claude Code, OpenCode, Pi, Codex, Hermes) so they call it. CLI: `vesta`.
Website and documentation: https://getvesta.app/ (docs at https://getvesta.app/docs).

It is a personal project, built for and run on its author's machines. What it runs on is in the
[requirements table](#quick-start); a first run is the [Quick start](#quick-start). Vocabulary:
[CONTEXT.md](CONTEXT.md). Decisions: [docs/adr](docs/adr); the rename is
[ADR 0014](docs/adr/0014-the-project-is-called-vesta.md).

Licence: [MIT](LICENSE).

The examples below use three Hosts: alpaca (RTX 5090), vicuna (RTX 3090) and guanaco (RTX 4060 laptop, 8 GB). Each runs its own
`vesta serve` over Berth; `vesta host add` joins them into a Fleet. Not built yet: image and speech Deployments.

## Quick start

What Vesta runs on. This table is the one statement of support; the landing page and the other pages point here.

| Machine | Status | Needs |
|---|---|---|
| Linux, NVIDIA | works, daily-driven | Docker with the [NVIDIA container toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html); Nix only for recipes built from Nix |
| macOS, Apple Silicon | experimental | nothing else for llama.cpp (an archive); [`uv`](https://docs.astral.sh/uv/) or `python3.12` and macOS 14 or later for MLX; there is no Berth or Docker |
| Linux, AMD RDNA3 or RDNA4 | Berth supports the card; not yet walked through with Vesta | Docker with ROCm devices |
| Linux x86-64 with no supported GPU (Intel, older AMD, none) | evaluation only: `vesta init --cpu` runs small models on the CPU, slowly; `vesta try` answers with LFM3 1.7B | Docker |
| Windows | not supported | |

`vesta init` does everything between installing `vesta` and `vesta models` below for this machine in one run, with at most three
questions and no `sudo` (`vesta init --dry-run` shows what it would do first; a second run changes nothing). The steps by
hand, on Linux, on a machine with Docker and an NVIDIA card (about ten minutes, most of it the model's download):

```sh
curl -fsSL https://getvesta.app/install.sh | sh        # vesta into ~/.local/bin, sha256 checked, no sudo
vesta berth install                                    # Berth, which arbitrates the card, as a user service
vesta cookbook init ~/src/vesta-cookbook               # your own Cookbook: a git repo, nothing to edit yet
git clone https://github.com/sybil-solutions/local-ai-registry ~/.local/share/vesta/local-ai-registry
ln -s local-ai-registry/registry ~/.local/share/vesta/registry
vesta doctor                                           # says what is missing and the command that fixes it
```

Without `~/.config/vesta/host.json`, `vesta` prints an example to save there; set `cookbook` to the directory
`cookbook init` made and `cards` to your card's id (`vesta doctor` names the one it finds). Run `vesta doctor` again until
its last line says `0 blocking`. Then start the service and ask for a model:

```sh
mkdir -p ~/.config/systemd/user && curl -fsSL https://raw.githubusercontent.com/vestahq/vesta/main/deploy/vesta.service \
  -o ~/.config/systemd/user/vesta.service
systemctl --user daemon-reload && systemctl --user enable --now vesta && loginctl enable-linger "$USER"
vesta models                                           # what this Host's card can run
vesta install MODEL && vesta up MODEL                  # MODEL is a name from the list
vesta alias add MODEL                                  # a short name for it; the first alias is the default
vesta connect claude-code                              # or omp, opencode, pi, codex, hermes, --all
```

On a Mac there is no `berth install` and the service is a LaunchAgent: take the steps of
[Run `vesta serve` on a Mac](#run-vesta-serve-on-a-mac) instead of the ones above that start the service. The commands from `vesta models` on are the same on both.

What you have now: `vesta serve` answers on `127.0.0.1:7700` (OpenAI- and Anthropic-compatible), the web UI is at
`http://127.0.0.1:7700/ui/`, and your tool calls the model you started. A command that fails names its fix; the
[Troubleshooting](#troubleshooting) page lists what `vesta doctor` can say. Next: [Run models](#run-models), the
[web UI](#web-ui), a second machine ([Join a Fleet](#join-a-fleet)). The pieces of the first run, one by one, are
[Set up a Host by hand](#set-up-a-host-by-hand).

## Contents

- [How it fits together](#how-it-fits-together)
- [Quick start](#quick-start)
- [Set up a Host by hand](#set-up-a-host-by-hand)
- [Connect a Harness](#connect-a-harness)
- [Web UI](#web-ui)
- [Run models](#run-models): [install](#install-a-recipe), [start](#start-and-stop), [choose](#choose-a-model-the-models-view), [Drafts](#drafts)
- [Join a Fleet](#join-a-fleet)
- [Pools](#pools)
- [Plans, Roles and Auditions](#plans-roles-and-auditions)
- [Operate](#operate): [metrics](#metrics), [a failing Cookbook commit](#a-cookbook-commit-that-fails), [update a Host](#update-a-host), [releases](#releases), [moving existing services in](#moving-existing-services-in), [move a Host from llamOS](#move-a-host-from-llamos)
- [Troubleshooting](#troubleshooting)
- [Landing page](#landing-page)
- [Documentation site](#documentation-site)
- [Reference](#reference): [Commands](#commands), [Settings](#settings), [Cookbook files](#cookbook-files), [Engine profiles](#engine-profiles)

## How it fits together

`vesta serve` runs on each Host as a systemd user unit (a LaunchAgent on a Mac) and does three things:

- It serves the endpoint on port 7700: an OpenAI- and Anthropic-compatible API that Clients call with their own keys,
  with Dialect translation of reasoning effort per engine. It starts the model a request names and forwards the request
  to the engine (or to the Host that runs it, see [Join a Fleet](#join-a-fleet)).
- It owns a control socket (`~/.local/state/vesta/control.sock`) that most `vesta` commands call.
- It serves the [web UI](#web-ui) at `/ui/`.

A Host knows its models from two git repos: the **Cookbook** (ours: cards, engine profiles, recipes, Drafts, aliases,
Pools, Plans) and the **Registry** (the public local-ai-registry). It starts them as Deployments through Berth, which
arbitrates the cards. Harnesses (omp, Claude Code, OpenCode, Pi, Codex, Hermes) call the endpoint; Vesta writes their
config.

## Set up a Host by hand

The [Quick start](#quick-start) is the short path. This is what it does, step by step, and what it leaves out: the Fleet
and a Host that is not your own laptop. On the new Host, in order:

1. Put `vesta` in `~/.local/bin` (the unit and `vesta host add` look there):
   `curl -fsSL https://getvesta.app/install.sh | sh` installs the latest [release](#releases) (Linux amd64 and arm64,
   macOS on Apple silicon), checks its sha256, never uses `sudo` and says when `~/.local/bin` is not on your `PATH`.
   Read the script first at https://getvesta.app/install.sh. To build it yourself instead:
   `GOBIN=~/.local/bin go install github.com/vestahq/vesta/cmd/vesta@latest`, or from a clone of
   [this repo](https://github.com/vestahq/vesta) `go build -o ~/.local/bin/vesta ./cmd/vesta`. Use the same `vesta` on
   every Host.
2. `vesta berth install` downloads the pinned Berth release to `~/.local/bin/berth` (checking its sha256), writes
   `~/.config/berth/berth.toml` when missing, creates `~/.config/systemd/user/` and runs `berth service install` to
   start `berthd`. `--bin PATH` puts the binary elsewhere; then set `berth.bin` in `host.json`.
3. Create your Cookbook, your own git repo (see [ADR 0016](docs/adr/0016-registry-is-shared-cookbook-is-yours.md)):
   `vesta cookbook init ~/src/vesta-cookbook` writes the layout (`cards/`, `engines/`, `launches/`, `recipes/`,
   `vesta/aliases.json`) and a README that says what goes where, and makes the first commit. It refuses a directory that
   is not empty and needs no network. It sets `cookbook` in `host.json` when that file exists without one; otherwise it
   prints the line for step 5.
4. Clone the Registry, `https://github.com/sybil-solutions/local-ai-registry`. `registry` in `host.json` must be its
   `registry/` subdirectory (the one holding `cards/`, `engines/`, `launches/`, `recipes/` and `models.json`), not the
   clone's root. Left out, it defaults to `~/.local/share/vesta/registry`, so a clone elsewhere can be linked there.
   A missing directory counts as empty: no Registry recipes load. To read more than one Registry (your own fork next
   to Sybil's), make `registry` a list instead (see [Several Registries](#several-registries)).


   `python3` and the clone's `lab/` are optional: only `vesta prove` runs Sybil's Python lab. A Host that only serves
   recipes needs neither, and `vesta doctor` reports a missing one as a warning, not an error. Without them
   `vesta prove` stops before loading anything and names both (see [ADR 0016](docs/adr/0016-registry-is-shared-cookbook-is-yours.md)).
5. Write `~/.config/vesta/host.json`; a missing file makes `vesta` print this example (every key: [host.json](#hostjson)):

   ```json
   {
     "name": "myhost",
     "cards": ["rtx-4060-laptop-8gb"],
     "cookbook": "/home/me/src/vesta-cookbook",
     "listen": ["127.0.0.1:7700"]
   }
   ```

   To join a Fleet later, `listen` must also hold the Host's tailnet address (`"100.x.y.z:7700"`).
6. `vesta cookbook check` loads the Cookbook and Registry and says what is wrong with them; `vesta doctor` checks
   the Host itself (see [Commands](#commands)).
7. `vesta service install` writes the unit (a LaunchAgent on a Mac) from the copy built into the binary and starts it
   (`systemctl --user enable --now vesta`, or `launchctl bootstrap`). It runs `vesta serve` after `berthd.service`.
   It also tries `loginctl enable-linger`, which keeps it running without a login session, and prints the `sudo` command
   when that is refused. `vesta service status` and `vesta service uninstall` do the rest.

Then [connect a Harness](#connect-a-harness) and, for a second Host, [join the Fleet](#join-a-fleet).

### Run `vesta serve` on a Mac

On macOS (Apple Silicon, [ADR 0018](docs/adr/0018-hosts-without-berth-run-a-local-executor.md)) there is no Berth and
no systemd, so steps 2 and 7 differ: steps 1 and 3 to 6 are the same, with `go build` run on the Mac or the
`vesta-darwin-arm64` build of CI put at `~/.local/bin/vesta`. `vesta serve` runs as a LaunchAgent of your own user,
`app.getvesta.vesta`, loaded in your GUI session: it runs while you are logged in, and no `sudo` is involved:

```sh
vesta service install
```

launchd has no `~` or `%h`, so `vesta service install` fills the home directory into the plist it embeds (`deploy/app.getvesta.vesta.plist.in`) and runs `launchctl bootstrap`. The agent starts at load and again after a crash or a kill (`KeepAlive`
with `SuccessfulExit` false, so a clean exit stays stopped), waits up to 270 seconds when it is stopped, as
`vesta.service` does (`ExitTimeOut`: serve drains for up to 2 minutes, then stops the engines for up to 2 more), and runs
as `ProcessType` Interactive so launchd does not throttle it as a background job. Its output goes to
`~/.local/state/vesta/serve.log`, which launchd does not rotate and Vesta does not cap yet. To stop it and take it away: `vesta service uninstall`.

After an update, `launchctl kickstart -k gui/$(id -u)/app.getvesta.vesta` restarts it. [Yield](#start-and-stop) takes
launchd labels on a Mac.

To try a Mac that is not yours, `scripts/mactrial.sh` makes everything in one folder (`~/vesta-trial`), runs the
verification steps one at a time (the Metal readings against `ioreg` and llama.cpp's own log, Fit, the engine's
lifetime, launchd, optionally the Fleet) and takes it all away again: the LaunchAgents, the ssh key and the Tailscale
key made for the trial, the peer keys. It prints an uninstall checklist first and refuses to start without it
(`scripts/mactrial.sh checklist`); nothing it does needs `sudo`.

## Connect a Harness

`vesta connect [HARNESS...|--all] [--test]` does the three steps below for each Harness and prints the command that
starts it with Vesta: `vesta connect claude-code` ends with `claude --settings ~/.config/vesta/claude-code.settings.json`,
`vesta connect codex` with `codex --profile vesta`. Without names it takes the Harnesses it finds on `PATH`; a named one
that is not installed is skipped with its install link (`--force` writes its config anyway). `--test` sends one request
with each Harness's own key. `vesta connect other` makes a key and prints the base URL, the key file and a `curl` for
anything else. It needs one alias, and without one it says to run `vesta try` or `vesta alias add`.

By hand: `vesta clients add NAME --harness omp|claude-code|opencode|pi|codex|hermes|other` registers each tool that will call the
Host and makes its key (`other` gets a key only). `vesta clients sync` writes the Harness configs and `vesta clients
check` verifies them: it reports where they differ and whether the default alias and each Harness's Vesta model is
served.

A Harness has nothing to ask for until the Cookbook has an alias: `vesta alias add NAME RECIPE` makes one (see
[Commands](#commands)). `vesta clients sync` with no alias says so, and still writes the section for the Harnesses that
can be configured without a model (Claude Code cannot).

Each Harness's `vesta` section lists the Fleet's models. `vesta serve` rewrites it when the Cookbook moves (a `git pull`
on that Host) or the Fleet changes. The Harnesses written are:

- omp, and Claude Code (see below);
- OpenCode (`opencode.jsonc` if it exists, else `opencode.json`, edited in place; it keeps its comments and trailing commas.
  OpenCode merges `config.json`, `opencode.json` and `opencode.jsonc`, the last one winning; `vesta clients check` warns about
  a `vesta` provider in another of them);
- Pi (`~/.pi/agent/models.json`);
- Codex (profiles `vesta` and `vesta-<alias>` in `~/.codex`: `codex --profile vesta-qwen`);
- Hermes Agent (`providers.vesta` in `~/.hermes/config.yaml`: `/model custom:vesta:auto`).

A file Vesta replaces is first copied to `<file>.<stamp>.bak` (the newest 5 are kept) and, the first time, to
`<file>.orig`, which is kept for good; so are the Codex profiles Vesta deletes (`.bak` only) and Claude Code's settings
file. A file that is a symlink stays one: Vesta rewrites its target, and the backups sit beside the link, not in the
target's folder (omp's `models.yml` may be a link into a Syncthing folder). Removing a Client rewrites none of these
files: `vesta clients rm` lists those that still name its key and `vesta clients check` warns about a Harness that has such
files and no Client.

**Default alias.** The Cookbook's `vesta/default.json` (`{"alias": "inkling"}`) names the model Claude Code asks for
(`ANTHROPIC_MODEL`), Codex's `vesta` profile runs and Hermes's `vesta` provider defaults to; without it, or when the
Fleet does not serve that alias, they take the first alias. omp, OpenCode, Pi and Hermes keep their own default models;
Vesta only lists models for them.

**Claude Code.** Its settings file (`claude-code.settings.json`, for `claude --settings`) also:

- pins `sonnet`, `opus` and `haiku` (`ANTHROPIC_DEFAULT_SONNET_MODEL`, `_OPUS_`, `_HAIKU_`) to the Pool `roles.json`
  gives that Role when the endpoint serves it (a Pool with a Fleet member), else to the default model, so `/model
  sonnet` and agents with `model: sonnet` do not ask for a `claude-*` id;
- sets `CLAUDE_CODE_ALWAYS_ENABLE_EFFORT=1` (effort is sent for models Claude Code does not know);
- lists every alias and Pool the endpoint serves in `/model` through `modelPicker` (one row per model, labelled with its
  id, `replaceBuiltInOptions: true`; Claude Code 2.1.242 or later reads it from `--settings`). Gateway model discovery
  would not list them: it keeps only the ids of `/v1/models` that contain `claude` or `anthropic`, so Vesta does not
  set `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY`;
- sets `CLAUDE_CODE_MAX_CONTEXT_TOKENS` to the smallest context of the default model and the three aliases; a model
  picked by hand from `/model` with a smaller context is not covered.

**omp.** omp applies its claimed Roles by itself, through an extension; see [Roles](#roles).

## Web UI

`vesta serve` serves the web UI at `/ui/` on every listener, so any device that can reach the Host's port 7700 can open
it. Pair a device once, from a shell on the Host:

```
vesta ui pair deck
```

The command prints a URL and a QR code. Open the URL on the device within 10 minutes; the code works once. The device
then holds a `web` client cookie, valid for a year. Pairing the same name again replaces its cookie. Remove a device with
`vesta clients rm deck`; it loses access within about 2 seconds.

The page shows the Host's VRAM (with GPU power, temperature, load and host RAM), its Deployments with start and stop,
the speed and first-token charts, and the recent requests. Under Fleet the same page reads every Host at once: a card per
Host in the rail (its head shows it), a VRAM chart per Host, the speed charts and one requests table. Local answers get
the speed tiles and the charts; the Provider calls the Harnesses reported sit in a table of their own (Vesta has no
decode speed for them) and join the first-token chart only when you ask. A run of repeated failed starts is one marker
with its count. The table filters by Local or Provider, Host and Pool, shows the newest 20 and 20 more on request, and
opens a row to its detail (the request id, the Client and the Host that forwarded it, the Pool's decision, tokens and
speeds); the Pool in a row links to the Pools view. "Free the GPU" stops every Deployment and holds the cards
until you press "Release the GPU" (the same as `vesta free` and `vesta free --release`); the hold survives a restart of
`vesta serve`. Under the models, "Outside vesta" lists the units of `yield` with a Pin button: a pinned unit is never
stopped for a model and no model can start until you unpin it (the same as `vesta keep`, see
[Start and stop](#start-and-stop)). The Models view is covered in [Run models](#choose-a-model-the-models-view), the
Host switcher in
[Join a Fleet](#join-a-fleet), the Pools view in [Pools](#pools), the Roles view in
[Plans, Roles and Auditions](#plans-roles-and-auditions) and the Exams view in [Write your own Exercises](#write-your-own-exercises).

![The web UI's Telemetry view: the rail with the VRAM meter, the Deployments with Start and Stop, the unit outside vesta with its Pin and Free the GPU, beside the VRAM chart with its readouts, the speed and first-token charts and the recent requests](docs-site/public/shots/telemetry.png)

When something else holds the cards, the rail says so above the models in an amber banner, and Start waits: "GPU held
by vesta free" after Free the GPU, "Card kept for" a pinned unit, and "GPU held by" the name of a Berth claim, such as a
game taking the GPU, while it lasts. Running models drain and new starts wait until the claim ends.

![The rail while a game holds the GPU: the banner reads "GPU held by steam-game" and says running models drain and new starts wait until it ends](docs-site/public/shots/games.png)

When no card can be used, the banner says so and why: "GPU unusable", with the versions of the kernel module and of the
libraries when `nvidia-smi` cannot start NVML, or "GPU lost" with the bus id of a card that fell off the bus. A Start is
refused at once with the same words.

![The rail when nvidia-smi cannot start NVML: the banner reads "GPU unusable" and says the driver and its libraries are two versions (kernel module 620.70, libraries 620.85), to reboot or reload the nvidia module, and that models cannot start until it works](docs-site/public/shots/unusable.png)

The page follows the OS's light or dark setting. The Theme control at the foot of the rail (Auto, Dark, Light) overrides
it; the pick is kept in this browser's local storage, and Auto follows the OS again.

There is no TLS. The page relies on the tailnet's WireGuard encryption, so do not expose port 7700 on a public
interface. Aliases and Clients are managed from the CLI.

## Run models

### Install a recipe

`vesta install MODEL` makes a recipe ready to start on this Host, and follows the install's log; Ctrl-C stops
following, `vesta install --cancel MODEL` stops the install. Until it has run, the recipe does not start (`vesta up
--force` included) and the Models view tags it "Not installed".

![A recipe this Host never installed in the Models view: its row is tagged Not installed, has no Start, and its launch says to run vesta install there](docs-site/public/shots/not-installed.png)

Weights first ([ADR 0010](docs/adr/0010-llos-fetches-pinned-weights-into-its-store.md)). Each weights entry of the
launch that is not adopted is fetched from Hugging Face into the store, `<store>/<org>/<repo>@<revision>/`, each
file at its path in the repo; `files` are fnmatch patterns (`["Q2_0/*"]`), none for the whole revision. A container
engine profile names the files its recipes read with `weights_files`, Vesta's own (`["${gguf}"]`, a setting that
expands to nothing is dropped); without it a recipe takes the whole revision. Every file
is checked against the hashes Hugging Face lists for the pinned commit as it arrives, an interrupted download
resumes, and a manifest, `.vesta-weights.json`, is written last. The install fails before downloading when the store
lacks the disk: `needs.disk_gb` when the launch says it, else the size the hub lists for the files still to fetch. A gated repo needs a token: `HF_TOKEN`, or the file `huggingface-cli login` writes
(`~/.cache/huggingface/token`). A file already in its place at the right size is hashed instead of downloaded, so
weights already on disk move in with `mv` into their store path and `vesta install`. Adopted directories (`adopted` in
`host.json`) are used as they are: never checked, fetched into or removed; adopt weights that are not files of a
Hugging Face commit, such as a Basalt conversion.

Other sources ([ADR 0015](docs/adr/0015-weights-come-from-more-than-the-hub.md)). The hub stays the default. `sources`
in `host.json` orders where the files still missing come from: `hf`, `http`, `peers`, `torrent`; each file comes from the first source
that sends bytes with the listed hash, and a source that fails (down, refused, other bytes) passes it to the next.
`vesta install --source NAME MODEL` uses that one source alone. A source other than the hub needs the revision in the
Cookbook's **weights lock**, `vesta/weights.lock.json`, because a commit pins a file's hash only as the hub lists it:
`vesta cookbook lock MODEL` (or `--all`, the Cookbook's own recipes) writes, while the hub answers, every file of the
pinned revision with its sha256 and the sources the lock may name, and looks the revision up in the public torrent
catalogs ([Pirate Face](https://pirateface.co), [OpenFace](https://openface.co)): a torrent whose file hashes do not
agree with the lock's is left out. Commit the lock with the Cookbook. With a revision in the lock, the install lists
its files from the lock and does not ask the hub for the tree, so it also runs while the hub is down.

- `hf`: the hub (`HF_ENDPOINT`, `HF_TOKEN`), as above.
- `http`: `{"type": "http", "url": "https://mirror/{repo}/{revision}/{path}"}` entries of the lock, written by hand, tried
  in order; no credentials are sent.
- `peers`: the other Hosts of the Fleet. A Host that sets `serve_weights` answers its peers' keys (never a Client's) at
  `/v1/vesta/weights/<org>/<repo>@<revision>/<path>` with the files its store verified; nothing else, adopted
  directories included, is shared.
- `torrent`: the `{"type": "torrent", "magnet": ...}` entries of the lock, downloaded with `aria2c`
  (`torrent.aria2c`, else on PATH) as a subprocess of the daemon, only the files the recipe takes, into `.torrent-staging/` in
  the weights directory; a file moves out of it once its sha256 is the lock's. Download only: `--seed-time=0`, upload
  capped at `torrent.max_upload` (`"256K"`), the swarm and DHT and the magnet's trackers, never a web seed. Peers and
  trackers see this Host's IP address, and aria2c listens on a port in its default range while it runs. It gives up after
  five minutes with no metadata or no bytes. A torrent may lack files of the revision (Pirate Face's leave out dot files
  such as `.gitattributes`): it supplies those it has, and the next source in `sources` the rest.

Without a weights lock entry, `peers`, `http` and `torrent` are left out with that reason. `vesta doctor` reports the
sources set and whether aria2c is there; `vesta cookbook check` warns about the Cookbook's pins the lock lacks.

Then the engine. A container launch's image is pulled (`docker pull` of the pinned reference, the one `docker run` is
given) with docker's progress in `install.log` in the launch's run directory, so the first start does not spend its
Ready timeout on a download; the recipe counts as installed while docker has the image or the install said it pulled
it, and `--force` pulls again. `vesta doctor` asks docker's daemon (`docker info`), not only the PATH.

For a launch built from a Nix package in the Cookbook's flake, `nix/flake.nix` ([ADR
0009](docs/adr/0009-llos-installs-native-engines-from-nix.md)), the launch names the package and pins its store path:

```json
"install": "nix:/nix/store/5n89s7534bd7c8zarvrjyxxdah72cmiw-strata-0.1.40.3",
"nix": {"package": "strata-0_1_40_3-sm86", "prepare": ["${nix}/bin/strata-instance", "--family", "qwen", "..."]},
"command": [".venv/bin/python", "serve/server.py", "--port", "8080"]
```

`vesta install` builds the package on this Host, refuses it when the store path differs from the pin, links the
launch's weights into its run directory (`~/.local/state/vesta/run/<launch id>`), and runs `prepare` there once
(`${nix}` is the store path, in `command` too). What the engine derives from its weights stays in that directory.
`--force` builds and prepares again; a changed `prepare` needs a new install, and changes the launch's pin. After a
change to the package, `vesta cookbook pin ID` writes the new store path into the launch (then re-pin the recipes
that name it), and `vesta cookbook check` reports launches whose package no longer evaluates to their pin.

A Host without Nix (a Mac, [ADR 0018](docs/adr/0018-hosts-without-berth-run-a-local-executor.md)) installs an engine
from a release archive instead. The launch, or the engine profile, pins the archive's URL and sha256 and says it is an
archive:

```json
"install": "archive:https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-macos-arm64.tar.gz#sha256=2aabc6be…",
"archive": {"prepare": []},
"command": ["${engine}/llama-b13171/llama-server", "--model", "models/m.gguf", "--port", "18110"]
```

`vesta install` downloads it, refuses it when its sha256 is not the pinned one, unpacks it (a `.tar.gz`; a path or link
that leaves the directory is refused) into `$XDG_DATA_HOME/vesta/engines/<launch id>/<first 12 hex of the sha256>/`,
links the weights into the run directory, runs `archive.prepare` there once (`${engine}` is the unpacked directory, in
`command` too) and writes the mark last. A changed archive is a changed pin, so a recipe's proofs of the old build stop
counting, and `--force` does not download an archive again whose directory is already there. The Cookbook example in
`internal/cookbook/testdata/apple` has the Apple cards (`cards/apple/`, `unifiedMemory`, backend `metal`), the llama.cpp
Metal engine profile, the MLX one and a recipe for each to copy. `vesta cookbook init` on a Mac writes the Apple cards and the two engine profiles into the new Cookbook. A Registry
Metal launch whose `install` is a plain `https://...tar.gz#sha256=<hex>` is read as the archive kind. A host launch
whose `install` is a pip or shell hint is not installable by Vesta: `vesta install` refuses it and prints the hint.

An engine that is a Python program (mlx-lm, `mlx_lm server` on MLX weights) installs from a hash-locked environment, the
third kind. The profile or launch carries the whole environment as `python`, and Homebrew and an unpinned `pip install`
are not used, since neither can be part of a pin:

```json
"python": {
  "version": "3.12",
  "lock": ["annotated-doc==0.0.7 ; sys_platform == 'darwin' --hash=sha256:0a30…  --hash=sha256:6bc3…", "…"],
  "prepare": ["mkdir", "-p", "${engine}/hf-hub"]
},
"command": ["${engine}/bin/python", "-m", "mlx_lm", "server", "--model", "model", "--port", "18111"],
"env": {"HF_HUB_OFFLINE": "1", "HF_HUB_CACHE": "${engine}/hf-hub"}
```

`lock` is a requirements file, one requirement per line, each pinned with `==` and carrying the `--hash=sha256:` of every
file it may be installed from (an environment marker may follow the version; an extra, a URL or any option but `--hash`
may not); `uv lock` then `uv export --format requirements-txt --hashes --no-annotate`, joined one requirement to a line, makes one.
`vesta install` writes it to a file and has `uv` (else `python3.<minor>` with its `pip`) build a virtual environment of
`version` under `$XDG_DATA_HOME/vesta/engines/<launch id>/<first 12 hex of the lock's sha256>/` and install exactly the
lock into it with `--require-hashes --no-deps`, building nothing (`--no-build`, `--only-binary :all:`): a file whose hash
differs, or one with no wheel for the Mac, fails the install and leaves no environment. `uv` also fetches the
interpreter when the Mac has none; with `pip` the interpreter must be on `PATH`. The preparation runs as for an
archive, the weights are linked, the mark is written last, and the lock is in the launch's pin: a changed lock is a new
pin, so proofs of the old environment stop counting, and `--force` does not build an environment again that is
already there. The environment is built in a staging directory and renamed into place, so a `command` starts it with
`${engine}/bin/python -m <module>`, not with a script pip wrote into `bin/`. `${engine}` is the environment's directory
in `command` and in `env`.

An engine whose `GET /v1/models` does not say when it serves its model names a `ready` probe in its profile or launch:
`{"health": "/health", "model": "default_model", "warm": true}` waits for that path to answer 200 and, with `warm`, for
one one-token `POST /v1/completions` to be answered (an engine that is still loading queues it), and then serves the
model name given (the one Vesta puts in every request it forwards). `mlx_lm server` needs it: it listens before its
model loads and keeps running when the load fails, `/v1/models` lists the Hugging Face cache (an error where there is
none, hence `HF_HUB_CACHE`) and a request that names another model than `default_model` makes it fetch that model from
the hub (hence `HF_HUB_OFFLINE`).

The install checks the disk where each part lands, and adds the parts that share a filesystem: the weights to fetch in
the store, the preparation in the run directory (`needs.disk_gb` of a launch with `prepare` is what the preparation
writes there, weights not included), and a Nix build in `/nix/store` (8 GiB, or `needs.nix_gb`, when the pinned path
is not in the Nix store yet).

Once per Host, as root: install Nix with its daemon (`systemctl enable --now nix-daemon`), add `trusted-users = root
<user>` to `/etc/nix/nix.conf` to copy store paths in from another Host (`nix copy --to ssh-ng://<host>`), and for
CUDA engines link the driver's libraries where Nix-built programs look for them, with a `tmpfiles.d` file such as
`/etc/tmpfiles.d/nix-cuda-driver.conf`:

```
d  /run/opengl-driver/lib 0755 root root -
L+ /run/opengl-driver/lib/libcuda.so.1 - - - - /usr/lib/libcuda.so.1
L+ /run/opengl-driver/lib/libcuda.so - - - - /usr/lib/libcuda.so
L+ /run/opengl-driver/lib/libnvidia-ptxjitcompiler.so.1 - - - - /usr/lib/libnvidia-ptxjitcompiler.so.1
L+ /run/opengl-driver/lib/libnvidia-nvvm.so.4 - - - - /usr/lib/libnvidia-nvvm.so.4
L+ /run/opengl-driver/lib/libnvidia-ml.so.1 - - - - /usr/lib/libnvidia-ml.so.1
```

then `systemd-tmpfiles --create`. vesta passes `--extra-experimental-features "nix-command flakes"` itself.

### Start and stop

`vesta up MODEL` starts a recipe or alias and waits until it is ready; `vesta down` stops it. `vesta fit MODEL` says
whether MODEL fits this Host, from measured data.

Every start (`vesta up`, the web UI's Start, or a client's request that loads the model) checks the recipe's RAM and
disk needs first, and is refused before anything running is stopped, unless the recipe has reached Ready on that Host
before. A client gets a 409 with `x-should-retry: false`, so the OpenAI and Anthropic SDKs do not retry it. `vesta up
--force MODEL` starts it anyway, for a `needs` you know is too cautious (swap, a smaller context); once it has reached
Ready, later starts of that recipe on that Host are not checked.

A Host whose cards cannot take any engine says so and refuses a start at once, instead of letting it wait for a card that
nothing grants. A card that fell off the bus (Xid 79) is `gpu-lost`. When `nvidia-smi` itself cannot start NVML (after a
driver package update the kernel module and the userspace libraries are two versions, "Driver/library version mismatch";
or the driver is not loaded) the cards are `gpu-unusable`, and the reason names both versions: "kernel module 620.70,
libraries 620.85: reboot, or reload the nvidia module". Both answer a start with 503 and no `Retry-After`; `vesta ps`,
`vesta metrics`, `vesta fit` (the answer is `no`), the web UI's rail and `vesta host ls` show them, and the Fleet stops
routing to that Host: a Pool moves on to its next member, an Alias pinned to it answers the cause. They end when
`nvidia-smi` answers again. A start that has waited for the card longer than `timings.card_wait` (3 minutes) with no other
Deployment, claim or hold ahead of it says so under its row in `vesta ps`: whatever holds the card is then outside vesta,
or the card does not answer.

A start whose card is contested (other processes hold memory the recipe needs) first stops the systemd user units (on a
Mac, the launchd jobs, see below) that `yield` in `host.json` lists and that are active, then judges the card again on a
fresh sample: a demo that keeps a model in GPU memory gives the card up instead of refusing the start with a 409. Vesta never starts a unit again; `vesta
ps` says which it stopped, for which Deployment and when, and the start's refusal, if the card is still short, names
them. List only units that hold the card and that you can run again by hand. `vesta.service` cannot be listed, and
nothing outside the list is stopped. The same stop happens before an OOM refusal of a Deployment whose engine ran out of
memory, since the unit may be what held the card then.

On a Mac `yield` lists launchd labels of your own LaunchAgents (`"com.example.idol-demo"`; `app.getvesta.vesta`, which
runs `vesta serve`, cannot be listed). A job is active when `launchctl print gui/UID/LABEL` shows it running; Vesta stops
it with `launchctl stop LABEL`, waits for its process to exit and leaves the job loaded, and you start it again with
`launchctl kickstart gui/$(id -u)/LABEL`. A job with `KeepAlive` in its plist would be restarted by launchd the moment it
stops and take the card back, so give a yielded job no `KeepAlive`; `vesta doctor` warns about each one that has it.

A unit you are using must not be stopped: **keep** the card for it. `vesta keep idol-demo.service` (or the pin on its
card, under "Outside vesta" in the web UI, which lists every unit `yield` names with whether it runs) stops Vesta from
ever stopping that unit and refuses every start of a Deployment, forced or not, with a 409 that names the unit and says
how to release it (`x-should-retry: false`; a Pool moves on to its next member, on this Host or a peer's). A Deployment
already serving keeps serving: a Keep refuses starts, it stops nothing, so stop it first if it holds the card. The Keep
lasts until you release it (`vesta keep --release UNIT`, or the pin again), or until `--for 4h` ends; `--note` says why,
to whoever is refused. It survives a restart of `vesta serve` (`~/.local/state/vesta/keeps.json`). Only units listed
under `yield` can be kept; `vesta keep` lists them with their state, and `vesta ps` shows the Keeps in force.

![The rail with idol-demo pinned: the banner reads "Card kept for idol-demo", every Start is disabled, and the unit says vesta will not start models or stop it](docs-site/public/shots/keep.png)

Two Clients asking for different Deployments on one card take turns: a switch waits until the requests using the
current Deployment, including one still waiting for it to load, have finished (at most 10 minutes), and requests for another Deployment that
arrive meanwhile queue behind the switch; requests for the current Deployment go ahead of it.

### Choose a model: the Models view

The Models view lists the models your Fleet can run and ranks them: Smartest (the Artificial Analysis index from
`models.json`), Fastest (the best decode speed a Host of yours can run) or Most used (cards the Registry has proven the
model on). A model's page shows its recipes on every Host, each with its decode and prefill speed: measured by Vesta
from the requests that Host served in the last 30 days (a filled dot), else the newest lab proof from the Registry
(a ring; "Reported" when only the recipe's author ran it).

A recipe whose speed Vesta measured has a Replay button under its decode figure. It opens a dialog that writes a fixed
answer, prose around a code block, at that speed after the measured time to first token, so the figure can be felt
instead of read. The dialog says where the speed comes from (the Host, how many answers, the last 30 days) and that the
answer is not live model output; with `prefers-reduced-motion` it shows the whole text at once. A lab proof or a
reported speed has no Replay, since it was not measured on your Fleet. The landing page has one next to the
`vesta fit` figures (`scripts/landing/landing.mjs refresh` reads the speed from `vesta metrics --since 30d`).

![The Models view: models ranked Smartest with their best speeds, and Inkling-2-Mini's page with its index, best speed and adoption above its recipes on each Host of the Fleet, measured and lab speeds marked](docs-site/public/shots/models.png)

A recipe gets no Start, and models no Host can run sort last, when it:

- needs more cards than the Host has;
- needs more host RAM than the Host has (`needs.host_ram_gb`, for models that keep part of their weights in RAM) or
  more free disk for weights it does not have yet (`needs.disk_gb`);
- is not in the Host's own Cookbook and Registry.

Each Host judges its own, and a recipe that answered there in the last 30 days counts as fitting. `vesta fit` applies the
same checks as every start.

Each recipe names its quantization when its weights' names say (Q2_0, 3.05 bpw, NVFP4, …). The Artificial Analysis
index rates the full model, so under it the model page says what your Fleet runs at best, and the list marks models it
runs under 4 bits ("2-bit"). "Show on <host>" puts that Host on screen; its speeds come from the peer.

### Drafts

On this Host's recipes on an engine profile, Edit opens the Draft editor (context, slots, KV type, extra arguments,
…); the launch they render shows as you type. "Save Draft" writes a Draft into the Cookbook, commits that one file and
pushes it; "Save and Start" also starts it. A Draft without an alias answers on the endpoint to its recipe id
(`rtx-5090-32gb/inkling-2-mini.basalt.256k.kv-int8`). Delete removes a Draft no alias points at, the same way. The
other Host sees a Draft after `git pull` in its Cookbook.

![The Draft editor on the inkling template: the context changed from its default, the launch preview highlighting the new argument, the Cookbook file the Draft will be, and Save Draft and Save and Start](docs-site/public/shots/drafts.png)

A value must have the type of its default. On a native engine profile (kind `host`) a value that becomes command
words may not carry `--host`, `--port`, `--image-*`, `--cors-origin`, `--allowed-host*`, `--api-key*`, `--listen` or
`--bind`, nor a flag the profile's command already fixes. The name before `=` counts, and so does an abbreviation of
such a flag (a long flag of 4 characters or more with the dashes, such as `--hos` or `--image-d`), because argparse
accepts unambiguous prefixes. The editor shows the refusal and `vesta cookbook check` reports it for a Draft already
in the Cookbook.

On an engine profile that takes one, the editor also sets a LoRA adapter: its weights pinned to a commit
(`harness-hub/Inkling-2-Mini-pi-adapted-GGUF@610e917…`) and the file or directory in them to load. Vesta mounts the
adapter next to the recipe's weights and appends the profile's adapter arguments (`--lora` on llama.cpp);
`vesta install` fetches both. An adapter changes the model, so the Draft needs a variant to differ from its base
(`inkling-2-mini.llama.cpp.128k.pi`); the Models view tags it LoRA.

## Join a Fleet

alpaca, vicuna and guanaco form a Fleet once `vesta host add` has run for each of them. Any Host's endpoint then
serves every Host's models and forwards a request to the Host that runs it.

From an existing Host, `vesta host add SSH-TARGET` registers the new one with both sides over SSH (key login, no
prompt; `--remote-vesta PATH` if its `vesta` is not `~/.local/bin/vesta`). Both Hosts need `vesta serve` running and a
tailnet address in `listen`: with loopback only, `host add` refuses. Nothing is kept unless the whole exchange
finishes: if ssh fails (it gives up on a Host that is off after 10 s, and the add after 60 s), both Hosts put back
the entry, tokens and keys they had, and the error says what state each side is in. Adding a Host again repairs
its keys; adding one under another name at an address a peer already has is refused (`vesta host rm` the old name first).

`vesta host ls` probes the other Hosts at once (a peer that does not answer within 1 s is down) and shows each one's vesta
version (marked when it differs from this Host's), whether it answers, and why not: timeout, refused, a refused key, or
an older vesta. A peer that answers but whose cards cannot take an engine (`gpu-lost`, `gpu-unusable`) shows that in the
table and, under it, why. It also refreshes the cards a peer reports (an older vesta reports none) and marks a peer that answers
under another name (it was renamed). The Fleet-wide reports (`vesta plans`, `vesta pools`, Roles) skip a Host that failed
for 30 s instead of waiting on it again. Every Host must run the same `vesta`.

`--host NAME` runs a command on a Fleet Host without ssh (see [Commands](#commands)). In the web UI, with peers the top
bar has a Host switcher: pick vicuna on alpaca's page and the rail, Telemetry and Models show vicuna, and Start,
Stop, Free and Drafts act on it ("Stop qwen on vicuna"). The page's Host forwards these calls to the peer's endpoint
with the peer key from `vesta host add`; the browser only ever talks to the Host it opened. The URL keeps the choice
(`/ui/#host=vicuna`). A peer that does not answer, or runs an older vesta, says so instead.

![The Host switcher open: Fleet with 2 of 4 Hosts answering, then this Host, a peer online, a peer on an older vesta and a peer that does not answer](docs-site/public/shots/host-switch.png)

The switcher's first entry, Fleet (`/ui/#host=fleet`), shows every Host's telemetry together: a card per Host with its
VRAM and what runs, a VRAM chart per Host sharing one crosshair, the speed charts with every Host's answers (colour is
the model's alias, the same on every Host and in every view; shape is the Host), and the newest requests across the
Fleet with their Host. Starting, stopping and freeing stay per Host: Show opens one. `fleet` cannot be a Host's name.

![The Fleet view: a card per Host in the rail, with VRAM and state, and a VRAM chart per Host with its readouts](docs-site/public/shots/fleet.png)

## Pools

A Pool is a model name that stands for an ordered list of Aliases (`vesta/pools.json` in the Cookbook, e.g.
`{"auto": ["inkling", "caveling", "qwen"]}`); ADRs [0011](docs/adr/0011-pools-prefer-the-deployment-that-holds-the-card.md)
and [0012](docs/adr/0012-pools-resolve-across-the-fleet.md) have the why. A request to a Pool goes to one of its
members, on whichever Host of the Fleet serves it:

- Members that cannot take the request drop out: a request with an image needs vision, and its prompt and reply budget,
  estimated high from the body, must fit the member's context.
- If the Deployment that holds this Host's card, Ready or still loading, is one of the members left, it answers.
- Otherwise, if one of them is Ready on a peer, the request goes there; one still loading on a peer does not count,
  since vLLM may take minutes where a load here takes seconds. The Host asks the peer's `GET /ps` at that moment (1 s
  at most), and the peer serves it only if the member still holds its card, else answers 409 and loads nothing. A peer
  that does not answer is not asked again for 30 s.
- Otherwise the first member left in list order loads on this Host, or on a peer when no member here takes the
  request. A member a Host cannot start (not installed, no room) is skipped for the next.
- An image with no member that has vision is a 400. A prompt no member's context seems to fit goes to the members with
  the most context, chosen among them by the rules above, and the engine decides.

A Pool is offered on every Host where some member runs on some Host of the Fleet, and Harness sections list it with
vision if any member has it, the largest context and every effort level of its members. `vesta cookbook check` refuses a
Pool named like an Alias or recipe, a string member that is not an Alias, and chat models mixed with others. An older
`vesta` on a peer would ignore the "only if it holds the card" header and load the member.

A member may also be a Provider's model through a Plan (see [Plans](#plans)), written as an object; such members are for
the Roles of the Harnesses that hold the Plan, never served by the endpoint, so a Pool of only those is not offered:

```json
{
  "default": [{"plan": "max", "model": "claude-opus-5-5", "surplus": true}, {"plan": "max", "model": "claude-sonnet-5-5"}],
  "plan": {"members": [{"plan": "max", "model": "claude-opus-5-5"}], "reserve": true}
}
```

`surplus` keeps a member only while its Plan has a Surplus, and `reserve` lets the Pool spend the last 10 % of a Plan's
week, which every other Pool leaves to it until the last day. A Provider member whose Plan has a key is refused for
now: Vesta serves no keyed Plan yet. A Cookbook with Provider members needs this `vesta` on every Host, since an older
one cannot read them.

The Pools view (`#view=pools`, and `&pool=NAME` for one Pool, which the Pool tag of a request in Recent requests links
to) shows what each Pool decides, over the last 7 days and across the Fleet. Per Pool: where the next request goes
(the member holding a card, else the first that fits); its members in order, each with where it runs (the Host, or the
Plan), whether it holds the card, and what every Strategy says of it now, kept or dropped with the reason: *Served* (some
Host of the Fleet serves the Alias), *Fits* (the Fit verdict on that Host), and for a Provider member *Plan held* (which
Harnesses hold the Plan), *Ceiling*, *Quota*, *Pace*, *Surplus* and *Reserve*; how many requests each answered and why
(`ready`, `first`, `context`); who sends to the Pool (each claimed Role that points at it, with the member the
Strategies keep for that Harness, with the share of its steps over 7 days that Vesta chose and the owner kept, and the
Clients that asked, with the Host that forwarded them); what the Harnesses' steps said of each member (below); and its
newest requests with the reason recorded. All of it is what Vesta already records or computes from the Cookbook, the Plans'
readings and the Fit; `GET /pools` carries it.

![The Pools view: the auto Pool says where its next request goes, lists its members in order with where each runs and what every Strategy says of it, then who sends to it and its newest requests](docs-site/public/shots/pools.png)

`vesta pools` shows each Pool across the Fleet over the last 30 days (`--since 7d` or `--since 12h` for another
window), asking each peer: its members in order with the Host that serves each, their speed, how many of the Pool's
requests each answered and why (`ready` without a switch, `first` or `context` with a load), how many times each
loaded on its Host whoever asked, the switches the Pool would have avoided per client (requests that named a member's
Alias and switched a card away from another member that takes what they needed), advice such as a later member on the
same Host that is faster and takes everything the first does, and the peers it could not reach.

### Was Vesta's choice right?

Vesta's purpose is that the owner stops choosing models by hand, so it measures how often its choice stood. omp's
extension reports every call as a **Step** (never its content): the Role it was made for, the Pool member Vesta chose for
it and what happened. `vesta pools` (and `GET /pools`, with `--json`) show, per Pool member over the window:

- `STEPS`: the calls the member answered;
- `OVERRIDES`: steps where the owner put another model in its place (omp's `/model`, `--model`, or `/vesta off`; the call
  is then no use of the member, and counts only here);
- `CANCELS` and `ERRORS`: of its steps, those that ended cancelled or failed;
- `RETRIES`: of its steps, those cancelled or failed that the same Client tried again, for the same Role, within a
  minute (a step that began before the first ended, a parallel subagent's, is not a retry).

Per Role that points at the Pool, `kept` is the headline: of the Role's steps over the last 7 days (whatever the
window), the share that Vesta chose and the owner kept, that is not overridden, cancelled or retried. Steps Vesta made no
choice for (it did not answer) count in the total and not as kept. The Pools view shows the same beside each Role and
under each member. Only calls an omp session reports are steps, so a Client that just sends to a Pool (Claude Code,
OpenWebUI) has none; the Fleet's numbers are the Hosts' summed.

## Plans, Roles and Auditions

### Plans

A Plan is how a cloud Provider is paid for ([ADR 0013](docs/adr/0013-pools-choose-subscription-models-harnesses-call-them.md)). The Cookbook declares them in
`vesta/plans.json`, keys never included:

```json
{
  "max": {"provider": "anthropic", "kind": "subscription", "models": ["claude-opus-5-5", "claude-sonnet-5-5"],
          "quota": {"limit": "anthropic:7d", "days": 7}, "ceiling": {"limit": "anthropic:5h"}}
}
```

`kind` is `subscription`, `coding-plan` or `pay-per-token` (which takes no windows); `provider` and each `limit` are
omp's names for them. Vesta never asks a Provider: it reads the newest readings omp keeps in
`~/.omp/agent/agent.db` (table `usage_history`, opened read-only), so a Host without omp has none, and takes for
each window the freshest reading of any Host of the Fleet.

`vesta plans` shows each Plan's quota window (used, share of the window passed, Pace in points, the reset, which Host
read it and when) and its ceiling, and what that does to its models, read-only for now. The thresholds are the
[Pace settings](#pace-pacejson), at their defaults here:

- the ceiling is at 95 % or omp says it is exhausted: its models are out until it resets;
- the quota window is used up (used 1, or omp says it is exhausted): its models are out until it resets, however
  close the reset is and whatever the Pace says;
- ahead of Pace by more than 10 points: its models give way;
- behind by more than 10 points and with a Surplus: its models go first and Roles may move up to stronger ones, since
  the Surplus, what would be left at the reset at the rate used so far minus a 10 % reserve for the main session
  (released in the last 24 h), is lost; behind with no Surplus (only with a `margin` under the reserve) moves nothing;
- otherwise, or when the reading is older than 10 minutes or from before the window renewed, nothing moves.

`--json` prints the reply of `GET /plans?fleet=1`, which also lists the readings, the Hosts whose omp database could
not be read and the peers that did not answer. `vesta cookbook check` validates `plans.json`.

### Roles

`vesta/roles.json` names the Roles the Cookbook claims, per Harness, and the Pool each points at:
`{"omp": {"default": "default", "plan": "plan"}, "claude-code": {"opus": "plan", "sonnet": "default"}}`. Vesta reads
the Roles of omp (`modelRoles` in its `config.yml`), Claude Code (`ANTHROPIC_DEFAULT_OPUS_MODEL`, `_SONNET_`,
`_HAIKU_` in `settings.json`) and Codex (`model` in `config.toml`); each Plan lists the Harnesses that hold it
(`"harnesses": ["omp", "claude-code"]`).

`vesta roles` shows, per Harness on this Host, each claimed Role's model now and the one its Pool recommends: the first
member, in order, that is a Fleet model or that the Harness holds the Plan of, whose Plan's ceiling is not full and is
not ahead of Pace, with a Surplus if the member asks for one, and outside the reserve unless the Pool may spend it. A
Pool that may spend the reserve (`"reserve": true`) keeps a Plan's members while all but the reserve is used, ahead of
Pace or not, until a window is full or exhausted. A Plan with no fresh reading keeps its members, so nothing moves. It shows the members dropped on the way and why, and
changes no Harness config: apply a recommendation by hand.

On a Host with omp, `vesta roles` and `vesta cookbook check` also print warnings (`vesta roles --json` has `warnings`; `vesta cookbook check` has them as `warn` findings of check `omp`), never errors:
a Plan omp holds whose Provider or model is not in omp's model cache (`~/.omp/agent/models.db`), so omp's extension
cannot resolve it; a quota or ceiling limit with no reading in omp's `usage_history`, so `vesta plans` shows none, or whose newest
reading is older than its window (the quota's days; for a ceiling the hours or days its limit id ends in, as in
`anthropic:5h`), so omp has stopped polling it; and a
member of a Role's Pool with no evidence for it (membership is approval): for a Role an [Exam](#exams) covers, a member
whose saved Exam report is missing, stale or below the Role's bar (`exam failed`, `exam missing`, `exam stale`, with the
reason; see [Bars](#bars-what-a-pool-member-must-show)); for the `default` and `task` Roles no Exam covers, a member with no saved Audition for that Role in the
Cookbook, or one that has gone stale. The model the Role uses now (else the Pool's first member) is the reference and
needs none. A failed Exam only warns: Pool membership stays a hand edit and `vesta pools` never refuses a member. The
files are read-only, and a Host without omp gets no warnings.

omp applies its claimed Roles by itself. `vesta clients sync` writes `extensions/vesta.ts` in omp's agent directory
(`vesta clients check` says when it differs from this `vesta`); omp loads it in every session:

- The main session asks for its `default` Role when it starts and after a compaction, and before each prompt while its
  context is under 64k tokens; a long session keeps its model, since a switch re-writes its whole context into the
  new model's cache. A subagent spawned for a claimed Role (`task`) is spawned on the chosen model, with omp's own
  models behind it as its fallbacks, and the task list shows why.
- A model you picked (`--model`, `/model`, even `/model` back to the config's model) stays for the rest of the session.
  Vesta records its choice in the session, so a resumed session on that model is still managed.
- `/vesta off` turns the selection off for the omp process: no choice for the main session or subagents, the model stays
  as it is and the status line says `Vesta: off`; calls are still reported. `/vesta on` turns it on and applies the
  Choice at once, even over a model you picked; `/vesta` alone toggles and `/vesta status` says which. It is not
  remembered: a new omp process starts with the selection on.
- omp sets the model for that session only, with its own logins; its `config.yml` is never changed, and it is what omp
  uses when Vesta does not answer within 300 ms (then Vesta is not asked again for 30 s, though calls are still
  reported). The status line names the model while Vesta acts, and omp says once, with the reason, when the model
  changes. A key Vesta refuses (after a rotation) is read from the file again.
- Each call omp makes to a cloud Provider is reported, never its content, and recorded as a Request record with API
  `provider`, under the Pool member it came from; `vesta pools` shows the calls, tokens and time of each Provider
  member, summed over the Fleet. Every call (a Vesta model's too) is also reported as a Step for its Role, and one on a
  model you picked or with Vesta off names the Choice it displaced as an override (see
  [Was Vesta's choice right?](#was-vestas-choice-right)).

The extension uses two endpoint routes with omp's Client key: `POST /v1/vesta/choose` (`{"role": "default"}`, answers
the Role's Choice as `vesta roles` shows it, 404 for a Role the Cookbook does not claim for that Harness) and `POST
/v1/vesta/report`. A report also names the omp session and directory the call belongs to (an id and a path, never
content), which `vesta exam propose` reads.

The web UI's Roles view starts with the Plans card (what `vesta plans` shows: per Plan its quota used against Pace, what
that does to its models in words, when the window resets and its ceiling, a stale reading marked), then shows, per
Harness, each Role the Cookbook claims with the model it uses now and the one its Pool recommends, under a Role an Exam
covers a tag per Pool member with its Exam status and the advice. Under the Roles is the Evidence card: the Exam results of
each Role first (see [Run an Exam from the web UI](#run-an-exam-from-the-web-ui)), then each Audition's tally collapsed as
"Pairwise (optional)", with the blind pair page where the judge picks a side. The Pools view tags each member with the
status per Role.

![The Roles view: the Plans card with each Plan's quota against Pace, what that does to its models, the reset and the ceiling, then each Harness's Roles with the model now and the one recommended](docs-site/public/shots/roles.png)

### Auditions

An Audition is the quality floor under a Pool: before a model sits in a Role's Pool, a judge compares what it would
have done with what the Role's model did, on real steps. `vesta audition` runs the pipeline on this Host; the
Audition Samples and answers are files under `~/.local/share/vesta/auditions/` (`samples/<id>.json`,
`answers/<id>__<provider>_<model>.json`), the judge's Audition verdicts are in the telemetry database (table `verdicts`).

- `vesta audition sample --role default|task [--n 15] [--days 14] [--seed 1] [--reference provider/model]` picks steps
  the reference model took in omp's sessions (the default Role from main sessions, `task` from subagents'
  transcripts), spread over five groups (tool or reply step, short or long context, the first steps after a manual
  switch to the reference), at most two per session per group, and skips steps it sampled before. The reference is
  the model omp's config gives the Role unless `--reference` says otherwise. It runs locally, not through the daemon.
- `vesta audition run --role ROLE --candidate provider/model` has the candidate answer each Sample it has not answered,
  through `omp -p` with omp's own logins (no tools, no session: the transcript so far, and "write your next turn"). It
  first prints the estimated cost, the reference's recorded API-equivalent $ over those Samples, and refuses when the
  candidate's Plan (the Plan whose Provider and Models hold it; none for `vesta/...`) is ahead of Pace (`give-way`)
  or its ceiling is full (`out`), unless `--force`. A failed or timed-out call is reported and left unanswered, so
  running again retries it. It refuses a Role with no Samples, and a candidate that is neither a model of a Plan in
  `plans.json` (as `provider/model`) nor `vesta/<alias or Pool>` for an Alias or Pool the Cookbook knows, naming up to
  eight that are valid. `sample`, `run` and `ls` end with a `next:` line: the command to run next, or "open the Roles
  view on this Host's web UI" to judge the pairs left.
- The Roles view shows each Audition's tally and the blind pair page: the judge sees the two answers
  as A and B without knowing which is the candidate (`1` picks A, `2` a tie, `3` B). Which side the candidate takes is
  fixed by a hash of the Audition Sample and the model, and the pairs come in a hashed order, so an Audition verdict
  keeps its meaning. The last Audition verdict on a pair counts.
- `vesta audition ls` (`GET /auditions`) prints, per Role and candidate, the wins, ties and losses against the
  reference, in total and the worst group (lowest tie-or-win share among groups with 3 or more judged pairs, as
  `worst reply-short 0/0/6 (W/T/L)`), the median seconds per step, the API-equivalent $ of each side (see below),
  how many answered pairs wait for an Audition verdict, whether the Audition is `stale` (its reference is neither a member of the
  Role's Pool nor the model omp's config gives the Role now) and whether the Cookbook holds it. A fully judged, fresh,
  unsaved Audition ends with `next: vesta audition save ROLE CANDIDATE` only when the candidate tied or won at least 70 %
  of the pairs (`audition.SaveMinPct`); below that it says so. The web UI's Save button asks to confirm below 70 % too.
- `vesta audition save ROLE CANDIDATE` writes the summary to the Cookbook as `vesta/auditions/<role>/<provider>_<model>.json`
  and commits (and pushes) that one file, as a saved Draft is. Nothing approves a candidate: the Pools stay edited by hand.
- `vesta audition import DIR` brings in the throwaway prototype's data (`samples/`, `results/`, `verdicts.jsonl`): its
  groups `task-X` become Role `task` and `default-X` or `X` Role `default`, and its Audition verdicts keep their meaning.

The API-equivalent $ of the two sides are comparable. Replaying a step makes the candidate write the whole context
into its prompt cache, while the reference read it from cache in the real session, so omp's recorded cost of the
replay says little about what the candidate would cost in the Role. The reference's $ is what omp recorded. The
candidate's, per judged step, is the reference's input, cache-read and cache-write tokens at the candidate's own
per-token prices, plus the candidate's own output tokens at its output price. A candidate with no learned cache-write price but an
input price is a Provider that records no cache writes and bills those tokens as input, so the reference's cache-write
tokens are priced at its input price. A Local model (provider `vesta`, or `vesta-<host>` for a peer's) costs no
quota: its $ is 0 whatever omp recorded, as candidate and as reference, and its steps are never unpriced. Every answer keeps omp's token split
and per-category cost (`usage`), and the prices are learned from omp's records: the cost over the tokens of each
category, per provider/model, summed over the assistant messages `vesta audition sample` scans in omp's sessions
(main and subagent files within `--days`) and over every Sample's reference and answer in the store. They are kept in
`prices.json` beside `samples/` (USD per million tokens; a category with no tokens stays unknown) and updated by
`sample`, `run` and `import`; omp's model database is not read. When the candidate has no learned price for any other
category a step needs, or the step has no usage, that step's candidate $ is omp's real one and the summary's
`unpriced` counts such steps; the UI shows it when it is not zero.

The routes (`GET /auditions`, `GET /auditions/next?role=&candidate=`, `POST /auditions/verdicts`, `POST
/auditions/save`, `POST /auditions/import`) are control routes the web UI may call.

### Exams

An Exam is a fixed set of Exercises a candidate model will sit through a Role's Harness (a Probe, Exercises, three Attempts each, graded by tests or a judge). Only
the Probe, the builder, the Attempt runner, the grader and the way to add your own Exercises ([below](#write-your-own-exercises)) exist so far: `vesta exam build --repo PATH [--repo PATH...] [--name main] [--since 90d] [--n 20]
[--build CMD] [--test CMD] [--timeout 600] [--replace]` reads the first-parent history of each repo (a merge commit or a
squash commit is one merge; the PR's title and body come from `gh` when it answers, else the commit message) and keeps
merges that touch 1 to 8 files and under 300 lines, state a goal in 40 or more characters, and are not a revert, bump,
release, bot change, format-only change, lockfile, vendored or generated file. Each one is verified in a throwaway
clone: the parent must build (`--build`, default `go build ./...` for a Go module), and when the merge added or changed
tests the check (`--test`, default `go test` of their packages for a Go module) must **fail at the parent with those tests
applied and pass at the merge**; otherwise the Exercise is judge-graded and marked so. Exercises are spread over repos and
kinds (fix, feature, refactor, docs), half are marked held out, and the instructions have the PR's own links, mentions and
trailers stripped. The reference diff stays in the Exercise file, so the Cookbook stays private.

The Exam is written to the Cookbook as `vesta/exams/<name>/exam.json` and `exercises/<id>.json` and committed when the
Cookbook is a git repository. `exam.json` holds a content hash of every Exercise file: building the same set again leaves
it as is, another set is refused (`--replace` makes the next version, since reports compare only within one), and an
edited Exercise file fails `vesta exam ls`, which lists the Exams (`vesta exam ls NAME` lists the Exercises of one).

`vesta exam probe --candidate MODEL [--client exam] [--url URL] [--timeout 120]` is the one-minute check that gates an Exam.
It asks the model, through this Host's endpoint and as the Client `exam` (make it once with `vesta clients add exam
--harness other`, so telemetry marks the calls), 20 scripted single turns with a list of eight tools: 16 are due a tool
call and 4 are due plain text, one of them after a tool result. A turn is right when the model calls the tool that is due
with arguments that fit its schema and say what was asked, or answers in text where text is due, and stops. It is a
**silent stop** when the turn ends with neither text nor a call. The Probe passes with at least 90 % right turns and no
silent stop; a call written as text, arguments that are not a JSON string of an object, a reply cut at the token limit
and an engine error each count as a wrong turn. It stops asking once the floor is out of reach (a third wrong turn, or the
first silent stop), prints each turn and exits 1 on a failure: a broken chat template or tool parser shows up here
before any GPU hours go to Exercises. `MODEL` is an alias or Pool the endpoint serves; a refused request (an unknown model,
a held card, a bad key) is an error, not a failed Probe.

`vesta exam attempt --candidate MODEL [--exam main] [--exercise ID...] [--attempts 3] [--mode both] [--wall 1200] [--turns 60]
[--network] [--client exam] [--url URL] [--omp omp]` runs the Attempts of an Exam's Exercises, one at a time, through one
Harness for every model: `omp -p` with its tools, pointed at this Host's endpoint as the Client `exam`, the model forced to
`MODEL`. Each Attempt gets a new directory with a shallow clone of the Exercise's parent commit (no later history, no
remote, so no reference diff), a `HOME` and omp agent directory of its own and an environment that passes on only `PATH`
and what Go needs; the directory and any process the Harness left are removed when the Attempt ends. A wall-time cap
(`--wall`, 20 minutes) and a turn cap (`--turns`, 60) end it, and Ctrl-C cancels the run. Unless `--network` is given, the
Harness's proxy variables point at a closed port and only the endpoint is exempt, so a tool that honours them cannot
reach anything else (a first version: a process that ignores proxies is not stopped; containers come later). `--mode`
is `strict` (omp's own tool-call parser sees the model's reply as is), `forgiving` (a loopback proxy first repairs a
call's arguments given as an object, in a code fence, with a trailing comma or encoded twice, and a tool name in the
wrong case, and counts the calls it changed) or `both`, the default, which runs every Exercise in each; the gap between
them says whether a model is poor or only badly parsed. Each Attempt prints how it ended (`done`, `wall`, `turns`,
`cancelled` or `error`), its turns, tool calls and failed ones, silent stops and files changed; `--json` also carries
the diff it left, output tokens, cost and the Harness version for grading. It does not grade.

`vesta exam grade [--exam main] [--attempts FILE] [--judge MODEL] [--confirm-quota] [--force] [--check-timeout 600]
[--judge-timeout 600] [--seed N]` grades what `vesta exam attempt --json` wrote (`FILE`, or standard input). An Exercise with
a check is graded by running it: a shallow clone of the Exercise's parent commit (a new directory, the Harness's environment
with the network denied), the Attempt's diff applied except for the files the merge's tests own (the Attempt's own version of
a test file is dropped, so a test it wrote earns nothing), those test files from the merge, then the check; it passes or it
does not, a diff that no longer applies or a check over `--check-timeout` fails. An Exercise without one is graded by a
**judge**, a model of another family and another Provider than the candidate (`--judge`; a judge sharing a family word or a
Provider with any candidate is refused before anything runs), given the instructions, the reference diff and the
candidate's diff; it answers `accept`, `partial` or `fail` with a one-sentence reason as JSON. An invalid answer is asked
for once more, then the Attempt is **ungraded**: it counts as failed and is listed. An accept solves the Attempt, a partial
counts half, and an Attempt that changed nothing fails without asking the judge. When a check fails and a judge is given it
is asked too, a second opinion that catches a bad test: the check still decides, but a judge's accept on a failed check is a
**disagreement**. The output ends with the **human-check list**, the only Attempts a person needs to look at: every
disagreement, every ungraded Attempt and 3 judge-graded ones picked at random (`--seed` repeats the pick; the output names
the seed). The judge runs through `omp -p` with omp's own logins and no tools. A judge that is a Plan model spends that
Plan's quota, so it needs `--confirm-quota` and stops, as an Audition does, when the Plan is ahead of Pace (`--force`).
`--json` carries every grade, the list and the judge's cost.

### Bars: what a Pool member must show

`vesta/exams/<name>/bars.json` names the Roles an Exam is the evidence for and the bar each must clear. An Exam covers a
Role when its `bars.json` lists it or it holds a saved report for it; the first Exam (by name) that does is the Role's.

```json
{"roles": {"default": {"completion": 0.85, "silent_stops": 0.05}, "task": {}}}
```

A candidate passes when its Probe passed (at least 90 % of calls right, no silent stop in 20), its silent-stop rate is at
most `silent_stops` (default 0.05) and its completion rate is at least `completion` (default 0.85) of the reference's, the
model the Role uses now (the Pool's first member when the Harness sets none), from a fresh saved report of that Exam; the
numbers are the strict Harness mode's. Cost per solved task never excludes a model; it orders those that passed. A member
is `passed`, `failed` (the reasons are listed, and a model that fails strict and passes forgiving mode is called out: a
Dialect or chat template fix would admit it), `missing` (no saved report, or none of the reference to compare with),
`stale` (the Exam's Exercises or the candidate's launch changed since) or the `reference`. `vesta roles` and `vesta pools`
(and `--json`: `exam` on a Role, `exams` on a Pool member) show each status with its reason, and an advice line such as
`inkling solves 71 % against the reference anthropic/opus's 78 %, no quota, 31 GPU-seconds per solved task: add as last
member of pool default` for a candidate with a saved report outside the Pool, or `list inkling ahead of anthropic/opus`
when the cheapest member that passed is not first. They advise and warn only; they never edit `pools.json`.

### Write your own Exercises

`vesta exam build` finds Exercises in your history. You know better what "good" means for your code, so you can add
Exercises by hand, from a commit you point at, from a task you write, or from an omp session. Each goes through the
builder's own verification and is saved in the Exam as its next version. `vesta exam report --role ROLE --candidate MODEL --attempts FILE --grades FILE [--exam main] [--probe FILE]
[--reference MODEL] [--harness VERSION] [--remote] [--save]` makes the Exam report from the files `exam attempt --json`,
`exam grade --json` and `exam probe --json` wrote: per Harness mode the completion rate (a judge's partial counts half and
is shown apart), tool-call accuracy, silent-stop rate, median wall time (also of the solved Attempts), turns and output
tokens, and the cost per solved task, which counts every Attempt, failed ones included (infinite when nothing was solved).
Two figures, never added: the quota/API-equivalent $ (a Provider model's recorded cost; 0 for a local one, whose quota saved
is priced at `--reference` from the learned prices, as a lower bound) and, for a local model, the GPU-seconds its Deployment
served the Attempts (they run one at a time) per solved task. `--save` commits it to the Cookbook as
`vesta/exams/<exam>/reports/<role>/<model>.json`, with the Exam's hash and a digest of the candidate's recipe and launch
pin. `vesta exam reports [EXAM]` lists the saved ones; a report is `stale` when the Exam's Exercises changed or the
candidate's launch did (a new quant or engine bump).

### Online signals close the loop

An Exam predicts; the Steps Harnesses report say whether the prediction held. `vesta exam calibrate [--exam main]
[--since 7d] [--pass 0.5] [--min-steps 20] [--kept 0.6]` sets each saved report beside what the owner did with its
candidate as that report's Role: of the Steps the candidate was chosen for, the share the owner kept (not overridden, not
cancelled, not retried; [Was Vesta's choice right?](#was-vestas-choice-right)). A report passes the Role's bar in
`bars.json` when the report of the model it was measured against is saved too; else it passes when its Probe passed and
its better Harness mode completed at least `--pass` of the Attempts. A passed report whose member got at least
`--min-steps` Steps and had fewer than `--kept` of them kept is `contested`: `exam passed, online poor`, with the
Exercises it did not solve every time to look at first and the commands that re-run the Exam. It is never an automatic
Pool edit, and a failed Exam still only warns. Other statuses: `confirmed`, `unconfirmed` (too few Steps), `failed`,
`stale`.

`vesta exam propose [--exam main] [--since 7d]` lists the omp sessions that struggled (an override, a cancel, a retry or an
error) in a repo of the Exam, so the Exam follows what went wrong: the extension reports each call's session id and
directory with its Step. A session is `ready` when its file is on this Host, a commit from before it started exists and
the owner made a fix commit while it ran, and then prints the `vesta exam add --session` command that makes its
Exercise from the session's task, that start commit and that fix; otherwise it says what is missing. Nothing is added
until you run it.

`vesta exam add EXAM` takes exactly one entry
point (`--repo PATH` is the repository, the current directory by default):

- **A commit or a merged pull request**: `vesta exam add main --commit SHA` (or `--pr 42`, found with `gh`). The commit's
  parent is the start, its message (or the PR's title and body, with the links to its own diff taken out) the
  instructions, its diff without the test files the reference. The size, goal and kind filters of `build` do not apply:
  you chose it. `--task TEXT` replaces the instructions.
- **A task you write**: `vesta exam add main --base SHA --task 'Make the export skip empty rows'`, for work not done yet or
  not code. `--reference SHA` names the commit that does it (its diff is the reference, and a check must pass at it).
- **An omp session**: `vesta exam add main --session ID` (a unique part of the id, or the path of the session file) takes
  the session's first message as the task, the commit before the session started as the start and the last commit made
  while it ran as the reference, your own fix. `--base`, `--reference` and `--task` replace any of them; `--repo` replaces
  the directory the session ran in.

`--check COMMAND` is how an Exercise is graded by tests: with it, the check must **fail at the start (with the reference's
test files applied) and pass at the reference**, so it needs a reference commit; `{files}` stands for the reference's
test files. `--build COMMAND` must pass at the start (`go build ./...` for a Go module by default). When the check does
not hold, or there is none and the reference changed no test, a judge grades the Exercise and the command says so and
why. It prints what it verified. `--kind fix|feature|refactor|docs` replaces the guessed kind.

Adding makes a new version of the Exam (a new hash) with the Exercise in it; adding the same Exercise again changes
nothing, and another Exercise under the same id is refused. Reports compare only within one version of an Exam: an Exam
report (not built yet) records the Exam's hash, so one made before an Exercise was added reads as "older Exam version"
instead of becoming invalid. `vesta exam rm EXAM ID...` takes Exercises out the same
way (an Exam keeps at least one) and `vesta exam ls EXAM` lists them. Both commit to the Cookbook like `build` does.

The web UI's Exams view lists the Exams of the Host's Cookbook, each with its Exercises, and its **Add exercise** action
is the same for the first two entry points: pick a commit, a pull request or a task you write, give the repository's path on
the Host (it starts at the one the Exam's Exercises came from), and press Add and verify. It runs the build and the check
in a copy of the repository on the Host, which can take a few minutes, then shows what was verified and the Exam's new
version. The check and build commands run on the Host as the user running `vesta serve`, like the ones you type
at the CLI, so a browser paired with the Host can run commands there through this form.

![The Exams view: the Exam main with its Exercises, how each is graded and where it came from, and the Add exercise form after adding a commit with a check: version 3, graded by tests, what was verified](docs-site/public/shots/exams.png)

### Run an Exam from the web UI

The Roles view's **Evidence** card shows, per Role, a row for each candidate with a saved Exam report: the Probe's result,
the completion rate, silent-stop rate, median time and cost per solved task of each Harness mode (a local model's cost is
GPU-seconds, a Provider model's API-equivalent $, never added), and a status: `fresh`, `stale` (the Exam's Exercises or the
candidate's launch changed since) or `probe failed`. A failed or stale Exam only shows; nothing refuses a Pool member.
The Audition's tallies sit under it, collapsed, as "Pairwise (optional)".

![The Roles view's Evidence card: a finished run with its Attempts, and the candidates of the Role task with their Probe, completion, silent stops, median time and cost per solved task in each Harness mode, and their status](docs-site/public/shots/evidence.png)

**Run an Exam** on the card does what `vesta exam probe`, `attempt`, `grade` and `report` do in a row: pick the Role, the
Exam, the candidate (an Alias or Pool this Host serves), a judge of another family (needed while any Exercise has no check),
the Attempts per Exercise and the Harness mode. One run goes at a time, because the Attempts hold the card; it needs the
Client `exam` (`vesta clients add exam --harness other`). The card shows the Probe's turns, then the Exercise and Attempt
it is on, with each Attempt's graded result as it ends (solved, partial, failed), and a Cancel that stops the Attempt on
screen and deletes its checkout. A candidate that fails the Probe ends there, with no Exercise run. A judge or a candidate
that spends a Plan's quota is refused until the box saying so is ticked, as `--confirm-quota` does on the CLI. A finished
run is kept in memory (the last eight, until a restart): **Save to Cookbook** commits its report like `vesta exam report
--save`, and **Human check** opens the list of Attempts a person should look at (the check and the judge disagree, an
invalid judge answer, and three random judge-graded ones) with the task, how each was graded, the candidate's diff and the
reference side by side.

## Operate

### Metrics

`vesta metrics` prints the Host's current state in one document: the Deployment running on the card, the latest
hardware sample (VRAM, util, power, temperature, RAM), the cards that fell off the bus or cannot be used, the claims and free-hold, the
aliases the Cookbook serves, what each Plan's quota does to its models (see [Plans](#plans)) and the measured speed of
every recipe it ran (last 24 h by default; `--since 7d` or `--since 12h` for another window). `--json` prints the same
document as JSON, with times to the whole second and without a time that is zero (a quota reading with no reset has no
`resets_at`). Use it for "how is the Host doing" questions instead of scraping several routes; `vesta plans --json` has
the quota of the cloud Plans in detail.

The document comes from `GET /metrics` on the control socket, which every Host serves — `vesta metrics` calls it locally,
or on a peer through `--host NAME` — and which the endpoint forwards to peers as `/v1/vesta/control/metrics` (the Host
switcher). Peers read it with the peer key the same way they read `/v1/vesta/control/status`. `GET /ps?warnings=1`
answers `{deployments, gpu_lost, gpu_unusable, catalog_error, yielded, kept}` where plain `GET /ps` answers the bare list peers read; `vesta ps` uses
it so one call shows both.

### Measuring speed

`scripts/bench-speed.py MODEL` measures a running model through this Host's endpoint (Python 3, standard library only; `vesta
up MODEL` first, it never loads anything): decode tokens/s of one ~1K-token answer with thinking off, seconds to its first
token, prompt tokens/s reading a fresh ~16K-token prompt, and total tokens/s with four answers at once. It prints one row
per run (`--runs N`, default 2: the first read of a Basalt model's n-gram table comes cold from the disk, so a first run can
read prompts slower). `--endpoint URL` (default `http://127.0.0.1:7700/v1`, or a peer's) and `--key-file FILE` (default
`~/.config/vesta/keys/bench.key`) say where to ask and with which Client's key: make one with `vesta clients add bench
--harness other`, so the requests stay apart from a Harness's in the telemetry.

The method is [p4u's `bench-speed.sh`](https://github.com/p4u/rtx5090-vllm) (MIT), unchanged, so a number can be compared with
his table (Qwen4-35B-A3B on Basalt: 444 / 0.05 s / 34,353 / 970 on a headless RTX 5090). It measures the engine as the
endpoint serves it, so the Dialect and the forwarding are in it; it says nothing about quality.

### A Cookbook commit that fails

A Cookbook or Registry commit that fails to load or to pass `vesta cookbook check` does not stop `vesta serve`, at start or
later. A running serve keeps the Catalog it has; a start loads the last good Catalog (the commits of the last good
load, kept in `catalog-good.json` in the state directory and read back from git) or, when none is recorded or it no
longer loads, an empty one with no recipes. The endpoint, the socket and the web UI come up either way, the watcher
keeps looking for the next commit, and the refusal stays in `catalog_error` (null when there is none) of `GET /metrics`
and `GET /status` (the commits, the first problems, when, and what is served instead), in the output of `vesta metrics`
and `vesta ps`, in `GET /roles`' warnings and in a notice in the web UI's rail, until a good commit is swapped in.

### Update a Host

`scripts/deploy.sh [--dry-run] [HOST...]` builds `vesta` once with `-X main.Version=<12 hex of HEAD>`, rolls it to every
peer in `vesta host ls` over ssh (the target `vesta host add` recorded; a peer reported down is skipped with a warning),
then to this Host last, and ends with the `vesta host ls` table, failing if a Host runs another version. Per Host it
swaps the binary atomically, restarts `vesta.service` with `--no-block` and waits up to 5 minutes for a new process to be
active (alpaca drains for up to ~2 minutes). It refuses a dirty tree. `HOST` limits the run to those peers (`local`
or this machine's hostname for this Host). `--dry-run` prints the steps and changes nothing.

Each Host keeps the binary a deploy replaced as `~/.local/bin/vesta.prev` (copied before the swap, so one level deep: the
next deploy of another version overwrites it; a rerun of the same version keeps it). `scripts/deploy.sh --rollback
[--dry-run] [HOST...]` puts it back the same way (peers first, this Host last, same restart and wait), checks first that
every Host has a `vesta.prev` so it restarts none otherwise, builds nothing and needs no clean tree. `vesta.prev` stays
after a rollback.

### Releases

A tag `vX.Y.Z` on `main` publishes a GitHub Release (`.github/workflows/release.yml`): `scripts/release.sh TAG [OUTDIR]`
builds `vesta` with `CGO_ENABLED=0` for linux/amd64, linux/arm64 and darwin/arm64, with the tag and the commit stamped in
(`vesta version` prints both, as does `vesta --version`), into `vesta_X.Y.Z_OS_ARCH.tar.gz` (the binary and `LICENSE`) and a
`checksums.txt`; the workflow installs those archives in a clean container with `site/install.sh` before it publishes
them, with generated notes (`vX.Y.Z-rc1` makes a pre-release). Versions are `0.x` until the CLI settles; nothing is signed.
`go install github.com/vestahq/vesta/cmd/vesta@latest` resolves to the newest tag and reports it.

`site/install.sh` is what getvesta.app/install.sh serves (published with the landing page, see below): it picks the
archive for the OS and architecture, takes the latest release (`VESTA_VERSION=v0.1.0` for another), refuses a download
that does not match `checksums.txt`, and installs to `~/.local/bin` (`VESTA_BIN_DIR`). Upgrading is running it again.
`scripts/release.sh v0.0.0-snapshot /tmp/out` is a release without a tag; `scripts/installtest.sh` runs the installer
against one in a container (checksum mismatch, unsupported architecture, upgrade; about a minute, needs docker). It
also runs in CI when a pull request changes the release or the installer.

`scripts/onboarding-smoke.sh` is the Quick start as a test: in a fresh `ubuntu:24.04` container with Docker and no GPU it
runs `install.sh` (over a snapshot release of the tree, or the published one with `VESTA_VERSION`), `vesta init --yes
--cpu`, `vesta serve`, `vesta try`, `vesta connect other` and the `curl` it prints, and prints each step's time against
its budget (30 s, 90 s, 10 min, 30 s), failing over any. It pulls about 1.2 GiB and takes about five minutes; CI runs it
nightly, on demand and on a pull request that changes it (`onboarding-smoke` workflow), not on every pull request.

### Moving existing services in

One at a time: a service (`basalt.service`, `llama-server-docker`, HyperQwen, llama-swap…) is turned off only once its
recipe or launch runs under Vesta; until then the Executor sees it as a stray holder of card memory. `basalt.service`
goes first. Every Host's `vesta` endpoint listens on port 7700, never on the old 11434 or 8090, so old
and new never collide while they coexist.

### Move a Host from llamOS

Once per Host, the first time it gets a `vesta` build (kata pm3z). The new build reads only the new names: the
`vesta/` directory of the Cookbook, `/v1/vesta/*` from peers, `~/.config/vesta`. A Host still on `llos` shows as
outdated in `vesta host ls` until it moves; alpaca and vicuna move in one sitting, because they share omp's
`config.yml` through Syncthing.

1. Make sure nothing that should keep running is up: stopping the service drains every Deployment.
2. `systemctl --user disable --now llos.service`.
3. Put the new binary at `~/.local/bin/vesta`, then `vesta migrate --dry-run` and `vesta migrate`.
4. `cp deploy/vesta.service ~/.config/systemd/user/`, `systemctl --user daemon-reload`, `systemctl --user enable --now
   vesta.service`.
5. The Cookbook: on the first Host to move, commit `git mv llamos vesta` and push; on each later one, `git pull` its
   clone as it moves. Until a Host's clone has that commit, its `vesta serve` finds no aliases, dialects or Pools there;
   a Host still on `llos` finds none in the new commit and keeps its last good Catalog.
6. `vesta clients sync`, then `vesta clients check`. On the second of alpaca and vicuna, `vesta clients
   rename-roles` rewrites the shared `config.yml`.
7. Anything that starts a Harness by the old names needs the new ones: `claude --settings
   ~/.config/vesta/claude-code.settings.json`, `codex --profile vesta` (`vesta-<alias>`).

Back: `systemctl --user disable --now vesta.service`, `vesta migrate --reverse`, `systemctl --user enable --now
llos.service` (the `llos` binary stays in `~/.local/bin`), `llos clients sync`, and revert the Cookbook commit once no
Host runs `vesta`.

### Reload and retention

A running `vesta serve` reads `host.json` at start only, so a change there needs a restart; the Cookbook is reloaded on
its own (and `pace.json` with it).

Telemetry (`telemetry.db`) keeps a Host's hardware samples at one second for 24 hours, then folds them into one-minute
rows, and deletes one-minute rows older than 90 days, except for each Deployment's highest RAM and highest VRAM row,
which `vesta fit` reads as measured peaks. Events and requests stay for good: they are small and feed the measured
speeds. No window of the web UI (1 h, 24 h, 7 d) or of `vesta metrics --since` reaches past 90 days of samples:
`--since` reads requests only, so any window works. These values are fixed, not settings.

## Troubleshooting

`vesta doctor` prints findings in three groups: `fail` (blocking), `warn` (good to fix) and `ok`, each as
`LEVEL CHECK: message` and, when there is one, the command that fixes it. This page is keyed by `CHECK`, the word after the
level. Vesta never runs `sudo`: a fix that needs it is printed for you to run. `vesta doctor --deep` also starts a
container to prove Docker can use the card. `vesta host check` is the same command.

### gpu

`fail gpu`: no GPU can be read, or the card is not one Berth runs. On Linux Vesta runs on NVIDIA cards (install the
driver until `nvidia-smi` works) and on AMD RDNA3 and RDNA4; Intel, older AMD cards and CPU-only machines are not
supported, except as a CPU evaluation Host: `vesta init --cpu` (see `evaluation`). On a machine that is not the Host (a
laptop you only run `vesta` commands on), name the card in `host.json` and use `--host`.

### evaluation

`ok evaluation`: every card in `host.json` is the machine's CPU, so this is a CPU evaluation Host
([ADR 0019](docs/adr/0019-a-cpu-only-linux-host-is-an-evaluation-host.md)): the local executor starts the Registry's CPU
recipes in Docker with no GPU, `vesta try` answers with LFM3 1.7B (about 50 tok/s on an eight-thread desktop CPU), and
the web UI labels the Host "CPU evaluation". It is for trying Vesta; for daily use, run it on a machine with a supported
card. `warn executor` on a Mac: a container recipe cannot start there (Docker on a Mac has no Metal).

### card

`fail card`: `cards` in `host.json` names another card than the machine has, so every fit and model list answers for the
wrong one. Edit `cards` to the id `doctor` prints. `warn card`: the card is not in the Catalog; add a card file to your
Cookbook's `cards/`.

### nvidia driver

The driver's kernel module and its libraries have different versions (after an update, before a reboot), or `nvidia-smi`
fails. Reboot, or reload the module; `nvidia-smi` must work before anything else here does.

### docker and docker gpu

`docker` fails when the daemon does not answer or your user may not use it (`sudo usermod -aG docker $USER`, then log in
again), or when Docker has no NVIDIA runtime: install the NVIDIA container toolkit and run `sudo nvidia-ctk runtime
configure --runtime=docker && sudo systemctl restart docker`. `docker gpu` fails when a container started with `--gpus
all` cannot see the card; that finding comes from `vesta doctor --deep`.

### berth binary and berth socket

`berth binary`: Berth is not installed or not on the path `host.json` names: `vesta berth install`. `berth socket`: nothing
answers at Berth's socket: `systemctl --user start berthd`, and `vesta berth install` if the unit is not there.
`berth gpu` is Berth's own inventory failing: it names the same causes as `gpu`. A Host with `"executor": "local"` has no
Berth and skips these.

### user session and linger

`user session` fails when `systemctl --user` does not answer (a bare `su`, a container, a session without a bus): log in
properly, or over SSH run `export XDG_RUNTIME_DIR=/run/user/$(id -u)`. `warn linger`: `vesta` and `berthd` stop at logout;
`loginctl enable-linger $USER` keeps them running.

### port

`fail port`: another program holds a port in `listen` (7700 by default; the web UI is on it too). Stop it or change
`listen` in `host.json`. The same program being `vesta serve` is fine and reported as `ok`.

### PATH

`vesta` is installed in a directory your shell does not search, `~/.local/bin` usually. Add it in your shell profile:
`export PATH="$HOME/.local/bin:$PATH"`. The service uses its own path and is not affected.

### cards, registry and host.json

`fail cards`: a card id in `host.json` is not in the Catalog. `fail registry`: the directory has no `cards/`: `registry`
must be the clone's `registry/` subdirectory (`~/.local/share/vesta/registry` by default). `fail host.json` says which
line of the file does not parse or which key is unknown (see [host.json](#hostjson)). `vesta cookbook check` does the
same for the Cookbook.

### store and adopted

`fail store`: the weights directory cannot be created or written. `warn store` is low disk space: a model takes 20 to
140 GiB. Set `store` in `host.json` to a bigger disk. `fail adopted`: a path in `adopted` is not a directory.

### images

`warn images`: Registry recipes of your card use a container image outside `images.allow`. Start one recipe with
`vesta up --allow-image`, or add the repository to `images.allow` if you trust it.

### lab, nix and weights source

`warn lab`: no `python3` or no `lab/lab.py` beside the Registry; only `vesta prove` needs them. `nix`: a recipe built
from a Nix package needs Nix. `weights source torrent` and `weights source peers`: the source is on in `host.json` but
`aria2c` is missing or the lock has no entry; the next source is used.

### apple card and yield

On a Mac, `apple card`: `cards` in `host.json` lacks the card id this Mac maps to (`doctor` prints it); `vesta cookbook init` on a
Mac writes the Apple cards into a new Cookbook. `yield`: a launchd job you listed in `yield` has `KeepAlive` and would take the card back.

If a finding is missing here or its fix did not work, `vesta doctor --json` prints the same findings for an issue at
[github.com/vestahq/vesta](https://github.com/vestahq/vesta/issues).

## Landing page

`site/index.html` is the public landing page, served at https://getvesta.app/ (Cloudflare Pages, project `getvesta`; the
old https://llamos.pages.dev/, project `llamos`, redirects there),
with its images in `site/assets/`: the hero art and real screenshots of the web UI, captured from the isolated dev
server (`internal/ui/devserver`) with fixture data, which the page says next to each one. It never names the real
Hosts: they appear as `alpaca` and `vicuna`. It links this repo (nav, footer) and gives the `install.sh` line and the
`go install` line under "Good to know"; it has no install button. `site/install.sh` is published with it, at
`/install.sh` ([Releases](#releases)). Two terminal blocks (`vesta clients check`, `vesta fit inkling`) and the
figures of the games schematic are real `vesta` output, rewritten by a script; its text and layout are changed through
OpenDesign on vicuna. From the repo root:

```
node scripts/landing/landing.mjs refresh          # rewrite the vesta blocks from alpaca, only when presentable
node scripts/landing/landing.mjs od --brief FILE  # one OpenDesign iteration over the page with this brief
node scripts/landing/landing.mjs check            # no private names, data consistent, links alive, no overflow
node scripts/landing/landing.mjs deploy           # check, then publish the committed site/
```

`refresh` keeps the previous capture of a block when the live state would look broken (no Deployment ready, `fits:
no`, a failed client check) and says so. The blocks and the publishing target live in
`scripts/landing/config.json`; the real Host names, their addresses and aliases and the OpenDesign Host and project
live in the gitignored `scripts/landing/config.local.json`, which only the owner's clone has; `scripts/landing/od-constraints.md` is appended to every brief. `deploy` needs a
logged-in `wrangler` (`npx wrangler login`). `check` also fails when the page names a local file that is not under
`site/`, except under `docs/`, which is the documentation site.

The pipeline runs from a clone at `~/src/vesta` on either Host (`vestahq/vesta`): on vicuna,
`refresh` reads `vesta` on alpaca over SSH and `od` talks to OpenDesign directly; on alpaca it is the other way
round. Each Host needs Node 22 or later, Chrome or Chromium, and its own `wrangler login` to deploy.

## Documentation site

`docs-site/` is the documentation, a [Starlight](https://starlight.astro.build) (Astro) site built to static files and served
at https://getvesta.app/docs next to the landing page. Most of it is generated at build time from files kept here: the
guides and settings from this README, the glossary from `CONTEXT.md`, the decisions from `docs/adr`, and the agent skill
page from `skills/vesta/SKILL.md`. Written by hand are `docs-site/src/content/docs/index.mdx`, `reference/cli.md` (every
command, checked by `cmd/vesta/docs_test.go`), `reference/control-api.md` and `agents/skill.md`. The generator applies the
landing page's privacy rules (`scripts/landing/config.json`): Host names become the landing's aliases, and no page links
the owner's private repositories (the Cookbook).

The site wears the landing page's design: its fonts, colours and terminal come from the tokens of `site/index.html`,
read at build time (`src/styles/landing.css` is generated from them, `src/styles/vesta.css` builds on it), and the
header links back to the landing, which links to `/docs` from its own. The screenshots in this README
(`docs-site/public/shots/`) are the web UI in demo data, captured from the isolated dev server
(`internal/ui/devserver`) by `docs-site/scripts/shots.mjs`, light, at twice the pixel density. A README image that is
missing, or not under `docs-site/public/shots/`, fails the build, and so does a built page showing an image the site
lacks. From the repo root:

```
scripts/docscheck.sh                           # install, test the generator, build, link, image and privacy checks
cd docs-site && npm run dev                    # live preview at http://localhost:4321/docs/
node docs-site/scripts/assemble.mjs OUT        # the landing page and /docs together, as deployed
node docs-site/scripts/shots.mjs [NAME...]     # recapture the web UI screenshots (Go, playwright-core, Chromium)
```

`landing.mjs deploy` publishes the assembled directory, the landing page and `/docs` in one Pages deployment, so a
landing deploy never drops `/docs`. Nothing deploys without that command; `docscheck.sh` only builds.

## Reference

### Commands

`vesta help [command]`, `-h` and `--help` print usage on stdout and exit 0, and for a command with flags each flag with its
unit and default; a mistake prints the reason, then only the usage and flags of its command, on stderr and exits 2. `--json` can stand anywhere on the line; `serve`, `berth`, `guard`, `migrate`, `peer` and `audition run` refuse it.
`--host NAME` can stand anywhere too; `up`, `down`, `ps`, `fit`, `free`, `keep`, `install` and `metrics` then run on that
Fleet Host: this Host's daemon sends the call to NAME's endpoint with its key for NAME (the route the web UI's Host switcher uses), so
`vesta ps --host vicuna` needs no ssh. A Host that does not answer, runs an older vesta or refuses the key is named in
the error. `up` and `install` keep waiting and following through it; Ctrl-C ends the call as it does locally. Other
commands refuse `--host`; `models` is Fleet-wide already, so `vesta models vicuna` lists one Host's rows.

- `serve`: run the daemon: the endpoint on port 7700, the control socket, the web UI at `/ui/`.
- `up [--force] [--allow-image] MODEL`: start a recipe or alias on this Host and wait until ready; `--force` skips the RAM and disk check; `--allow-image` starts a Registry recipe whose image is not in `images.allow`, this once. On a terminal it redraws one line every ~2 s (the state, the time waited, the Deployment it stops to make room, the claim holding the cards); Ctrl-C stops waiting, not the load, and says so. A failed start prints the engine's own line, its log path and the next step for that cause.
- `down [MODEL]`: stop MODEL, or every Deployment without one, and say which were stopped (and that MODEL was not running).
- `ps`: list the Deployments; the line under a failed one gives the reason and the engine log.
- `free [--release]`: stop everything and hold the cards (it says what it stopped, and that clients get 409 until `--release`); `--release` gives them back, or says nothing was held.
- `keep [--for DURATION] [--note TEXT] UNIT`, `keep --release UNIT...`, `keep`: keep the card for a unit `yield` lists, so vesta neither stops it nor starts a model (a start gets a 409 naming the unit); `--for` ends the Keep by itself, `--note` goes into the refusal; `--release` ends it; with no argument it lists the units, whether they run and their Keeps.
- `fit MODEL`: whether MODEL fits this Host's card, from measured data.
- `install [--force|--cancel] [--source hf|http|peers|torrent] MODEL`: make a recipe ready to start (engine, weights) and follow the log; `--source` fetches the weights from that source alone.
- `prove [--keep-running] MODEL`: prove a recipe on this Host with the Registry's lab: the lab checks it, the Deployment starts as `up` starts it, the lab's gates (load, chat, reasoning, tools, context, speed) run against it, and it stops again unless `--keep-running`. The peak card memory the run reached becomes a `measured` event `fit` reads; a passing proof goes first in the Cookbook recipe's `proof` list, committed and pushed; the lab's run record is kept in `~/.local/share/vesta/proofs`. Prints the verdict, the decode and prefill speed and the peak; exits 1 when a gate fails. Needs `python3` and the whole Registry clone (its `lab/`), which nothing else in Vesta needs; without either it fails before loading anything and names both. The lab runs in a scratch worktree of it.
- `publish [--dry-run] [--to NAME] MODEL`: send a proved Cookbook recipe (a Draft `prove` passed counts) to the Registry ([ADR 0001](docs/adr/0001-registry-format-personal-tool.md)): in a scratch worktree of the Registry clone, its launch becomes a frozen launch of the Registry's format, the recipe names it with no settings and its newest proof, the card goes along when the Registry lacks it, and `lab.py check` must accept them; then they are pushed to your fork (`gh repo fork`, reused when it exists) and a pull request opens on the Registry. A launch that runs only here is refused with the reason: an engine installed from a file or Nix, an image in this Host's own registry, a path in your home, a LoRA adapter. `--dry-run` stops after the check. `--to NAME` picks the Registry of `host.json`'s `registry` list to send it to (needed when it lists more than one); one with `"role": "own"` gets a branch of its own repository and the pull request opens there, with no fork ([Several Registries](#several-registries)). Runs without the daemon and needs `gh` signed in.
- `models [--here] [PATTERN]`: the recipes of the Fleet, one row per Host, with whether each is installed and running.
- `metrics [--since 24h]`: the Host's state in one document; `--host NAME` reads another Host's.
- `plans`: each Plan's quota and what its Pace does to its models.
- `pools [--since 30d]`: each Pool across the Fleet: members, speed, who answered, and per member the steps, overrides, cancels, retries and errors Harnesses reported, with each Role's share kept and each member's Exam status.
- `exam probe --candidate MODEL [--client exam] [--url URL] [--timeout 120]`: the one-minute tool-call check that gates an Exam ([Exams](#exams)).
- `exam attempt --candidate MODEL [--exam main] [--exercise ID...] [--attempts 3] [--mode both] [--wall 1200] [--turns 60] [--network] [--client exam] [--url URL] [--omp omp]`: run the Attempts of an Exam's Exercises through omp headless in isolated clones ([Exams](#exams)).
- `exam grade [--exam main] [--attempts FILE] [--judge MODEL] [--confirm-quota] [--force] [--check-timeout 600] [--judge-timeout 600] [--seed N]`: grade the Attempts by each Exercise's check or a judge of another family, and list the ones a human should check ([Exams](#exams)).
- `exam report --role ROLE --candidate MODEL --attempts FILE --grades FILE [--exam main] [--probe FILE] [--reference MODEL] [--harness VERSION] [--remote] [--save]`, `exam reports [EXAM]`: make the Exam report (metrics, cost per solved task with GPU time), save it to the Cookbook, list saved reports with their stale state ([Exams](#exams)).
- `exam calibrate [--exam main] [--since 7d] [--pass 0.5] [--min-steps 20] [--kept 0.6]`, `exam propose [--exam main] [--since 7d]`: set each saved report beside the share of Steps the owner kept (`contested` when it passed but does poorly online), and list the failed sessions of the Exam's repos that could become Exercises ([Online signals close the loop](#online-signals-close-the-loop)).
- `exam build --repo PATH [--name main] [--since 90d] [--n 20] [--build CMD] [--test CMD] [--replace]`, `exam ls [EXAM]`: build a frozen, hashed Exam of verified Exercises from merged commits into the Cookbook, list the Exams or the Exercises of one ([Exams](#exams)).
- `exam add EXAM (--commit SHA | --pr N | --session ID | --base SHA --task TEXT) [--repo PATH] [--reference SHA] [--check CMD] [--build CMD] [--kind KIND]`, `exam rm EXAM ID...`: add your own Exercise to an Exam, verified like a built one, as its next version, or take Exercises out ([Write your own Exercises](#write-your-own-exercises)).
- `roles`: each Harness's claimed Roles, the model now and the one its Pool recommends, and for a Role an Exam covers each Pool member's Exam status and advice.
- `clients add NAME --harness H`, `clients rm NAME`: register or remove a Client and its key. `rm` leaves the Harness files as they are and lists those that still name the removed key; `--json` carries them as `named_in`.
- `clients sync`, `clients check`: write the Harness configs (omp, Claude Code, OpenCode, Pi, Codex, Hermes), or report where they differ and whether the default alias and each Harness's Vesta model is served. `check` groups its findings by Client, prints the endpoint once per Host and ends with `N ok, N warn, N error`; `--json` prints `{ok, findings}`, each finding with `level`, `harness`, `message` and, when set, `client` and `host`. `sync` also removes what was written under the old name, llamOS: `llamos` providers, `llamos*.config.toml` Codex profiles and omp's `extensions/llamos.ts`.
- `connect [HARNESS...|--all] [--test] [--force]`: for each Harness (those named, all six with `--all`, else the ones found on `PATH`; `claude` means `claude-code`) add its Client when it has none, run `clients sync` and `clients check`, and print the command that starts it with Vesta (`claude --settings FILE`, `codex --profile vesta`, `omp|opencode|pi --model vesta/ALIAS`, `hermes` then `/model custom:vesta:ALIAS`), with what `check` warns or fails on under it. A Harness not on `PATH` is skipped with its install link unless `--force`. `--test` sends one request with the Harness's own key to the default alias and prints the answer. `connect other` adds a key-only Client `other` and prints the base URL, the key file and a `curl`. It needs one alias in the Cookbook; without one it fails and names `vesta try` and `vesta alias add`. It fails when a Harness's `check` has an error or its `--test` request does not answer; `--json` prints a list of `{harness, status, client, added, start, then, install, base_url, key_path, curl, findings, test}`.
- `clients rename-roles`: rewrite the model references in this user's omp `config.yml` that name the old provider (`llamos/auto` becomes `vesta/auto`), with a `.bak` copy beside it; `clients check` warns about each one. Runs without the daemon; `--json` prints `{renamed}`.
- `suggest [--n N] [--max-download SIZE] [--all]`: the recipes to try first on this Host, read from host.json, the Cookbook and the Registry (no daemon). A recipe is a candidate when this Host can install it (a container image with Docker, an archive, a Nix package with Nix; a pip or shell install is not), it fits its card with 15 % kept free and 5 GiB of disk beyond the download, one of its proofs on this card passed the `chat` and `tools` gates at 20 tok/s or more, and it downloads at most `--max-download` (default 8GiB). Order: Artificial Analysis index, then size; one recipe per model. The Cookbook's `vesta/starter.json` (a list of model names) puts those models first. With no candidate it says why and names the closest recipe; `--all` lists the rest with their reasons; `--json` prints `{card, picks, rejected, why, closest}`.
- `try [RECIPE]`: installs RECIPE (default: the first `suggest` gives), gives it an alias, starts it, sends one request through the endpoint with the Client `try` and prints the answer and its speed. Needs the daemon; `--json` prints `{recipe, alias, answer, tokens, seconds, tps}`.
- `alias add [NAME] RECIPE`, `alias rm NAME`, `alias ls`: keep the Cookbook's `vesta/aliases.json`. `add` writes it atomically and, when the Cookbook is a git repo, commits just that file (never pushes); RECIPE is a recipe id or a name that resolves on this Host's cards, and a recipe that could not be offered (no launch, an unknown dialect) is refused; NAME defaults to the recipe's model name when no other alias has it, and an existing NAME is never rebound (`rm` it first). The first alias also sets `vesta/default.json`. `rm` empties `default.json` when it was the default and refuses an alias a Pool lists. Runs without the daemon; `--json` prints `{alias, recipe, default, changed, files, committed, note}` (`ls`: a list of `{alias, recipe, default, card, model}`).
- `host add SSH-TARGET`, `host rm NAME`, `host ls`: join or leave the Fleet, list it with each Host's state.
- `doctor [--deep]`: check this Host and the machine under it without the daemon; `host check` is the same command under its old name. The findings come in three groups, what blocks first (`blocking`, printed `fail`; `good to fix`, `warn`; then `ok`), each with its fix, and the last line is `N blocking, N to fix, N ok`; exit 1 only when something blocks. It checks the files: the cards are in the Catalog, the Registry holds `cards/`, the lab `prove` runs (`lab/lab.py` beside it and `python3`; a warning), the berth binary and socket, docker and Nix when recipes of its cards need them (docker's permission error says to join the `docker` group), the image allowlist (`images.allow`) and the Registry recipes it refuses, a writable store with free space, the `adopted` paths, on a Mac each `yield` launchd job that has `KeepAlive` (a warning), and `nvidia-smi` (an error when it cannot start NVML, naming the loaded kernel module's version from `/proc/driver/nvidia/version` and the libraries' from `nvidia-smi`; a warning when it is not on the PATH), and on a Mac the card id of this machine from `machdep.cpu.brand_string` and `hw.memsize` (`apple-m2-pro-16gb`; a warning when `cards` does not list it). It checks the machine: the directories of `vesta` and of an absolute `berth.bin` are on `PATH` (a warning); a GPU Berth can use (a machine with no NVIDIA card `nvidia-smi` reads and no AMD card is "not supported by Berth", an error, and so is a GPU Berth's own inventory refused, read from `journalctl --user -u berthd`); the card `cards` names against the card in the machine (`nvidia-smi`'s name and memory against the Catalog's card names and `match.names`; an error that names the right card id); docker's GPU runtime, the NVIDIA container toolkit or a CDI device (an error when recipes run in a container), which `--deep` proves by running `ubuntu:24.04` with `--gpus all` (it pulls the image the first time); the systemd user session (`systemctl --user`, an error on a Host that runs Berth) and linger (a warning); the ports of `listen` (7700 by default) free, or held by this Host's own `vesta serve`; and, on a Host whose `executor` is `local`, the container recipes of its cards, which it cannot start on a Mac (on
Linux docker starts them). On a CPU evaluation Host an `evaluation` finding says so. Without a `host.json` it still runs the checks that need none. `--json` prints `{ok, blocking, to_fix, passed}`, three lists of findings, each with `level`, `check`, `message` and `fix`. `vesta serve` runs the file checks at start and logs the warnings and errors; it starts anyway.
- `peer join`, `peer leave --name NAME`: the other half of `host add` and `host rm`, run over SSH; not by hand.
- `cookbook init [DIR]`: create your own Cookbook ([ADR 0016](docs/adr/0016-registry-is-shared-cookbook-is-yours.md)) in DIR (default: the current directory; created when missing, refused when it holds anything): a git repo in the Registry's layout (`cards/`, `engines/`, `launches/`, `recipes/`, `vesta/aliases.json`), a README that says what goes in it and a first commit (a note says so when git has no identity to commit as). `cookbook` in `host.json` is set when the file exists without one; with no file, or one that names a Cookbook, the line to put there is printed. Works offline and without the daemon; `--json` prints `{dir, files, committed, host, line, note}`.
- `cookbook lock [--all|MODEL]`: write the Cookbook's weights lock (`vesta/weights.lock.json`) for the pins of MODEL's recipe (adapter included) or of every recipe of the Cookbook: each file of the pinned revision with its sha256 from the hub, and the torrents of Pirate Face and OpenFace whose file hashes agree (an existing entry keeps its files and looks the torrents up again; `--json` prints one result per pin). Needs the hub; it never starts a download of weights.
- `cookbook check`, `cookbook render NAME`, `cookbook pin ID`: validate the Cookbook (it ends with the same `N ok, N warn, N error` line, problems count as errors; every finding is a row `ok|warn|error CHECK: message`; `--json` prints `{ok, recipes, findings}` with findings `[{level, check, message}]` like `doctor`'s), print a recipe's launch, print an engine's pin.
- `audition sample`, `run`, `ls`, `save`, `import`: the Audition pipeline (see [Auditions](#auditions)).
- `init [--yes] [--dry-run] [--card ID] [--name NAME] [--cookbook DIR] [--executor berth|local] [--cpu] [--no-service]`: set this machine up as a Host in one run: detect the card, check the prerequisites (a blocking one stops it before it writes anything; the distro command is printed, never run), clone the Registry into `$XDG_DATA_HOME/vesta/registry-repo` (the GitHub tarball without `git`), create the Cookbook in `~/vesta-cookbook`, install Berth (Linux), write `host.json`, install and start the user service, run `vesta doctor` and print the pairing URL and QR code. At most three questions, each with a default; `--yes` asks none; `--dry-run` prints every file and command and changes nothing; `--cpu` makes a CPU evaluation Host (executor `local`, card `x86-64-avx2-cpu`, and a Cookbook whose `vesta/starter.json` puts LFM3 1.7B first, so `vesta try` answers with it; [ADR 0019](docs/adr/0019-a-cpu-only-linux-host-is-an-evaluation-host.md)). A second run repairs what is missing and changes nothing else; an existing `host.json` keeps what it says and is copied to `host.json.bak` before any change. It never uses `sudo` and never listens on `0.0.0.0`.
- `service install [--dry-run] [--no-start]`, `service uninstall [--dry-run]`, `service status`: the user service that runs `vesta serve` (systemd user unit, or LaunchAgent on a Mac), written from the unit and plist embedded in the binary (`deploy/`). `install` also tries `loginctl enable-linger` without `sudo`.
- `registry update`: `git pull --ff-only` in each Registry that is a git clone, a fresh tarball for the one `init` unpacked without `git`. Never automatic.
- `berth install [--bin PATH] [--config PATH]`: install Berth and its user service. A Host whose `executor` is `local` has none.
- `guard --parent PID [--grace DURATION] -- COMMAND [ARG...]`: internal; the local executor starts every engine behind it so the engine stops when `vesta serve` exits (the parent death signal on Linux, kqueue on macOS).
- `migrate [--dry-run] [--reverse]`: move this Host from llamOS's names once (see [Move a Host from llamOS](#move-a-host-from-llamos)). With the daemon stopped, it moves `~/.config/llamos`, `~/.local/share/llamos` and `~/.local/state/llamos` to `…/vesta` and leaves a symlink at each old path, rewrites the old paths in their top-level JSON files (each kept as `NAME.pre-vesta`) and in symlinks, renames the `.llamos-install.json` and `.llamos-weights.json` markers, and renames the provider in saved Audition answers and verdicts. Each step goes to `~/.local/state/vesta/migrated.json` as it is done; `--reverse` undoes them from it; `--dry-run` prints them and changes nothing.
- `ui pair NAME`: print a pairing URL and QR code for a browser.
- `version` (also `--version` and `-v`): a release's tag and its commit, `vesta v0.1.0 (commit 0123456789ab)`; a build from a commit, just that commit (12 hex digits, `+dirty` with uncommitted changes); `go install` of a tag, the tag.

Most commands call `vesta serve` on its control socket; `serve`, `berth`, `init`, `service`, `registry`, `guard`, `cookbook`, `alias`, `suggest`, `doctor`, `host check`, `migrate`, `publish`,
`clients rename-roles`, `version` and `audition sample` do not. The ALIASES and RECIPE columns of `vesta models` are the
names `up`, `fit` and `install` take; a name those do not know gets "did you mean" with at most three of this Host's
aliases and recipe names, and a recipe on a card this Host lacks names the Hosts that have it (`add --host NAME`). With
`--host`, the commands an error tells you to run carry it too (`vesta install --host vicuna X`), as does the NOTE of a
peer's row in `vesta models`.

### Settings

Everything here is optional unless marked required; unset keeps the default, so a file that does not mention a knob
changes nothing. Durations are Go duration strings (`"90s"`, `"15m"`, `"24h"`).

#### host.json

`~/.config/vesta/host.json`. `vesta` refuses to start on a value outside its range, naming the key, and on a key it does
not know.

| Key | Default | Range | What it sets |
| --- | --- | --- | --- |
| `name` | required | | the Host's name in the Fleet (`fleet` is taken) |
| `cards` | required | | card ids (`cards/nvidia/*.json` in the Registry) |
| `cookbook` | required | | path of the Cookbook clone |
| `listen` | required | | addresses the endpoint listens on; add the tailnet address (`"100.x.y.z:7700"`) to join a Fleet |
| `registry` | `~/.local/share/vesta/registry` | a directory, or a list of `{name, path, role}` | the `registry/` subdirectory of the Registry clone, or the clones to merge, in order ([Several Registries](#several-registries)) |
| `store` | `~/.local/share/vesta/store` | | where fetched weights go |
| `adopted` | none | | `org/repo@<40 hex>` to a directory of weights already on disk |
| `executor` | `berth` on Linux, `local` elsewhere | `berth`, `local` | what starts the engines: Berth, or `vesta guard` per engine on a Host without Berth (ADR 0018); `berth.*` is ignored by `local`, and `doctor` skips the Berth findings |
| `berth.bin` | `berth` on PATH | | the Berth binary (`~/.local/bin/berth` after `vesta berth install`) |
| `berth.socket` | `$BERTH_SOCKET`, else `$XDG_RUNTIME_DIR/berth.sock` | | Berth's socket |
| `timings.ready_timeout` | `"15m"` | over 0 | how long a Deployment may take to report a loaded model |
| `timings.switch_wait` | `"10m"` | over 0 | how long a switch waits for the requests using the Deployment it stops |
| `timings.body_timeout` | `"60s"` | over 0 | how long the endpoint waits for a request's body |
| `timings.card_wait` | `"3m"` | over 0 | how long a start may wait for the card, with no other Deployment, claim or hold ahead of it, before `vesta ps` says so under its row |
| `container_port` | `18200` | 1 to 65535 | the host port container launches publish on 127.0.0.1 |
| `sources` | `["hf"]` | `hf`, `http`, `peers`, `torrent`, each once | the order weights are fetched from (see [Install a recipe](#install-a-recipe)) |
| `torrent.aria2c` | `aria2c` on PATH | | the aria2c the `torrent` source runs |
| `torrent.max_upload` | `"256K"` | bytes per second, optionally with `K` or `M` | aria2c's upload limit during a torrent download |
| `serve_weights` | `false` | | let the Fleet's peers fetch this Host's verified weights (their `peers` source) |
| `images.allow` | `ghcr.io/sybil-solutions`, `ghcr.io/0xsero`, `vllm/vllm-openai`, `lmsysorg/sglang`, `ghcr.io/ggml-org` | repository prefixes (an empty list allows none) | the container images a Registry recipe may start; another one is refused at `up`, the Models view and `vesta doctor` until its repository is listed or `up --allow-image` allows it once. The Cookbook's own recipes are trusted ([ADR 0016](docs/adr/0016-registry-is-shared-cookbook-is-yours.md)) |
| `gpu.memory_limit` | the `iogpu.wired_limit_mb` sysctl when not 0, else two thirds of the RAM up to 32 GB and three quarters above | a size (`"48GiB"`, `"49152MiB"`) | on a Mac (a card with `match.unifiedMemory`, vendor `apple`), the GPU memory limit, for a Mac whose limit the sysctl and the rule get wrong; it is the total of the meter and of Fit |
| `gpu.reserve` | 4 GiB up to 24 GiB of RAM, 8 GiB above | a size | on a Mac, the RAM kept for macOS and your apps: a recipe's GPU memory and host RAM needs together must fit in the RAM less this, or Fit says no |
| `yield` | none | service unit names, not `vesta.service`; on a Mac launchd labels, not `app.getvesta.vesta` | systemd user units (`"idol-demo.service"`), on a Mac launchd jobs (`"com.example.idol-demo"`), that a start with a contested card stops first |

```json
{"timings": {"ready_timeout": "30m"}, "container_port": 18250}
```

How long the endpoint skips a peer that did not answer (30 s) is not a setting.

#### Several Registries

`registry` is one directory (`"registry": "/home/me/src/local-ai-registry/registry"`, a Registry named `registry`), or
a list that merges several, in order:

```json
{"registry": [
  {"name": "mine", "path": "/home/me/src/my-registry/registry", "role": "own"},
  {"name": "sybil", "path": "/home/me/src/local-ai-registry/registry"}
]}
```

- `name` is what a recipe's `source` says in `vesta models`, the web UI and `vesta fit`, and what `publish --to` takes: lower-case
  letters, digits, `.`, `_` and `-`, not `cookbook`, each once. `path` is required.
- `role` is `upstream` (unset) for a catalogue someone else keeps, or `own` for one that is yours. Only `images.allow`
  and `publish` tell them apart: an `upstream` Registry's recipes are third-party, so their container images must match
  `images.allow`, and `vesta publish` sends a recipe to it by fork and pull request. An `own` Registry's recipes are
  trusted like the Cookbook's, and `vesta publish` pushes a branch to its own repository and opens the pull request
  there, with no fork.
- Precedence is the order: the Cookbook first, then the Registries top to bottom. The first that has a card, launch,
  profile or recipe id keeps it (a launch replaces a profile of the same id, as it does between the Cookbook and one
  Registry), and a model's `models.json` entry merges field by field with the earlier fields winning. Aliases, Pools,
  Plans, Pace, dialects and roles still come from the Cookbook alone.
- `vesta prove` runs the lab of the first Registry whose clone has a `lab/lab.py` beside its `registry/` directory.
  `vesta serve` reloads and falls back to the last good commits for every directory, and a refusal lists each directory's commit by name.

#### Pace (`pace.json`)

In the Cookbook's `vesta/pace.json`; every Host of the Fleet should read the same file. `vesta cookbook check` rejects
a value outside its range, and a running vesta ignores a file with one, keeping the defaults, and logs why.

| Key | Default | Range | What it sets |
| --- | --- | --- | --- |
| `margin` | `10` | 0 to 50 | points either side of the share of the window passed that count as on Pace |
| `stale_after` | `"10m"` | over 0 | a reading older than this moves nothing |
| `ceiling` | `0.95` | 0.5 to 1 | used share at which a ceiling window takes the Plan's models out |
| `reserve` | `0.1` | 0 to 0.5 | share of the quota kept for the main session, outside the Surplus |
| `reserve_release` | `"24h"` | over 0 | the reserve counts as Surplus this close to the reset |

```json
{"margin": 15, "reserve": 0.05}
```

### Cookbook files

The Cookbook (a git repo in the Registry's layout) holds `cards/`, `engines/` (engine profiles and frozen launches),
`launches/`, `recipes/`, `drafts/`, `models.json` and `nix/flake.nix`; Vesta's own files are in `vesta/`. Every file
is optional (a missing one is empty) and `vesta cookbook check` validates what it loads. Shapes below are what
`internal/cookbook` reads:

| File | Shape | What it sets |
| --- | --- | --- |
| `aliases.json` | `{"<alias>": "<recipe id>"}` | each Alias and the recipe it means, `<card>/<stem>`; the recipe must exist |
| `weights.lock.json` | `{"<org/repo@rev>": {"files": [{"path", "size", "sha256"}], "sources": [{"type": "torrent", "magnet", "infohash_v1", "infohash_v2", "via"} or {"type": "http", "url"}]}}` | the hashes of every file of a pinned revision and the places other than the hub it can be had from; written by `vesta cookbook lock`, see [Install a recipe](#install-a-recipe) |
| `dialects.json` | `{"<launch or engine profile id>": "<dialect>"}` | the Dialect each engine is spoken to in, keyed by the recipe's `engine` before the `@` |
| `default.json` | `{"alias": "<alias>"}` | the Default alias; must be an Alias |
| `pools.json` | `{"<pool>": [<member>, ...]}` or `{"<pool>": {"members": [...], "reserve": true}}` | each Pool's members in order: an Alias as a string, a Provider's model as `{"plan", "model", "surplus"}` (see [Pools](#pools)) |
| `plans.json` | `{"<plan>": {"provider", "kind", "models", "harnesses", "quota": {"limit", "days"}, "ceiling": {"limit"}}}` | each Plan (see [Plans](#plans)); no keys |
| `roles.json` | `{"<harness>": {"<role>": "<pool>"}}` | the Roles claimed per Harness (omp, claude-code, codex), each pointing at a Pool (see [Roles](#roles)) |
| `pace.json` | `{"margin", "stale_after", "ceiling", "reserve", "reserve_release"}`, all optional | the Pace thresholds (see [Pace](#pace-pacejson)) |
| `exams/<name>/bars.json` | `{"roles": {"<role>": {"completion", "silent_stops"}}}`, both optional | the Roles an Exam is the evidence for and the bar of each (see [Bars](#bars-what-a-pool-member-must-show)) |
| `auditions/<role>/<provider>_<model>.json` | `{"role", "candidate", "reference", "n", "win", "tie", "loss", "groups", "median_s", "cost_usd", "unpriced", "stale"}` | written by `vesta audition save`; the saved summary of one Audition (see [Auditions](#auditions)) |

`aliases.json` maps each name to a recipe id (`<card>/<stem>`: the recipe's file under `recipes/` or `drafts/`, or a
Registry recipe), so an Alias means the same on every Host; a Host serves only the Aliases whose recipe targets one of
its cards:

```json
{
  "inkling": "rtx-5090-32gb/inkling-2-mini.basalt.256k",
  "qwen": "rtx-3090-24gb/qwen3.8-27b.vllm.150k"
}
```

`dialects.json` names, for each engine profile or frozen launch (the `engine` of a recipe up to its `@<pin>`), how that
engine takes reasoning effort and token limits: `basalt`, `llamacpp-inkling`, `llamacpp-qwen4`, `tabbyapi` (an
`enable_thinking` switch in `chat_template_kwargs`, which `mlx_lm server` reads per request for a Qwen3 template),
`vllm-qwen3`, `none` (the engine has no chat template, a classifier) or `passthrough` (the request goes to the engine as
the client sent it); a name Vesta does not have fails `vesta cookbook check`. A launch with no entry needs none to run:
it gets the built-in default of its engine (`tabbyapi` and `basalt` launches; engines that serve models with different
chat templates, such as llama.cpp and vLLM, have none), else `passthrough`, so a Registry recipe answers with no
Cookbook edit. `vesta cookbook check` warns (check `dialect`, not an error) for each launch of the Cookbook's own recipes
and of the recipes an alias names that ends up `passthrough`, because reasoning effort is then not translated; an entry
in the Cookbook always wins over the built-in default:

```json
{
  "basalt-inkling-2-mini-nvfp4-q8-rtx-5090-32gb": "basalt",
  "llama.cpp-b12977-qwen4": "llamacpp-qwen4",
  "oculus-0.1.0-oculus-v2.0-multilingual-rtx-3090-24gb": "none"
}
```

A container launch may name a `cache` path; Vesta mounts `~/.local/state/vesta/cache/<launch id>` there read-write and
keeps it across starts. The vLLM launch of `qwen` needs it: a cold start compiles for about 11 minutes, a warm one
takes about a minute.

### Registry format drift

Vesta renders and pins the Registry's launches in Go, so a change upstream can silently diverge
([ADR 0016](docs/adr/0016-registry-is-shared-cookbook-is-yours.md)). `scripts/registrydrift.sh` clones the Registry's
HEAD (`REGISTRY=DIR` uses a checkout), loads it, regenerates the `lab.py render` golden for every recipe and fails on a
load error, a render mismatch, or a top-level key of a launch, recipe or card that Vesta neither reads nor lists in
`internal/cookbook/testdata/registry-ignored-keys.json`. The `registry-drift` GitHub Actions workflow runs it daily.
A launch with `resources`, `prepare` or `companion` is refused (`vesta cookbook check` says so, and it does not start):
Vesta applies none of them.

### Engine profiles

The Cookbook's engine profiles are in `engines/`: the Registry's format, with `defaults` that a recipe's `set`
overrides. Basalt runs natively, so its profiles are native engine profiles (`kind: host` with `${setting}` in
`command`), Vesta's own extension; their Drafts cannot be published until the Registry's `lab.py` renders native
engine profiles. `vesta cookbook render NAME` prints the launch a recipe runs, and `vesta cookbook pin ID` the pin a
recipe's `engine` names. A profile's cache directory is `~/.local/state/vesta/cache/<profile id>`. A container engine
profile takes a LoRA adapter when it names `adapter_at`, where the adapter's weights are mounted, and `adapter_args`,
appended when a recipe has an `adapter` (`{"weights": "org/repo@<revision>", "path": "<file>"}`), with `${adapter}` the
adapter's path in the container. Both are Vesta's own extensions, as is the recipe's `adapter`; native engine profiles
and frozen launches take no adapter.

A profile or frozen launch that names an `api_key` makes Vesta start its engine with a key of its own. Without one the
engine listens on loopback with no key, so any local process, or a web page in the Host's browser, can talk to it
directly and skip the Clients' keys and the telemetry. Vesta makes a new random key (256 bits, hex) at every start, tells
the engine to require it the way the profile says, and sends it as `Authorization: Bearer` in the readiness probe and in
every request the endpoint forwards; the key lives in the process and in 0600 files, never in the control API or on a
command line. The field is Vesta's own and is not part of a launch's pin:

- `args` are appended to the engine's arguments (a container's `args`, a native profile's `command`); `${key_file}` in
  them is the path of the key file, a line holding the key: in the run directory for a native engine, and for a
  container `file_at`, where Vesta mounts the file read-only (an absolute path, required with `${key_file}`).
- `env` lists the environment variables that get the key: a native engine inherits them, a container gets them from a
  0600 env file (`docker run --env-file`).

What each engine takes, as the profiles in the Cookbook would name it:

| Engine | Profile `api_key` | Notes |
|---|---|---|
| Basalt (native) | `{"args": ["--api-key-file", "${key_file}"]}` | Requires the key on `/v1/*` (first line of the file). Since Basalt 0.5.5. |
| llama.cpp (container) | `{"args": ["--api-key-file", "${key_file}"], "file_at": "/run/vesta/api.key"}`, or `{"env": ["LLAMA_API_KEY"]}` | The inference routes need the key (`/health` stays open). The image runs as root, so it reads the 0600 file; `env` is the alternative. |
| vLLM (container) | `{"env": ["VLLM_API_KEY"]}` | `--api-key` takes the key itself, so use the variable. vLLM gates only `/v1`, `/v2`, `/inference` and `/cohere`: `/invocations`, `/score`, `/pooling`, `/classify`, `/tokenize` and `/metrics` stay open. |
| Strata (native) | `{"env": ["STRATA_API_KEY"]}` | Requires the key on `/v1/*`, on the status endpoints and on every POST. |
| SGLang | none | `--api-key` takes the key as an argument, which would put it on the command line, so Vesta does not support it yet. |
| Oculus | none | Unknown: its image has no documentation to read. |
