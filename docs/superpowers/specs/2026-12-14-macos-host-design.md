# macOS Hosts: Apple Silicon Macs under Vesta

Status: design, not built. Genar's decisions are in [Decisions](#decisions). ADR:
[0018](../../adr/0018-hosts-without-berth-run-a-local-executor.md).

## Problem

Vesta runs on Linux with NVIDIA cards. An Apple Silicon Mac is a legitimate Host (a lot of people own one, it runs
Metal engines well, it has 16 to 192 GB of memory the GPU can use), but today `vesta` does not even compile for it, and
what it would do if it did is wrong in three ways: it asks `nvidia-smi` and `/proc/meminfo` for its measurements, it
needs Berth (Linux, NVIDIA) to start an engine, and it treats the card's memory as a separate pool from RAM.

Genar's scope is deliberately small: no permanent Mac Host. A Mac is built and unit-tested in CI on every push, and run
for real only now and then on a borrowed MacBook, installed in its own folder and removed afterwards. So the design
makes the Mac code testable with fakes, and the real behaviour verifiable in one short session with a protocol that
leaves the machine as it was.

## What exists

Checked on 2026-12-14 with `GOOS=darwin GOARCH=arm64 go vet ./...` (and `-tags uidev ./internal/ui/devserver/...`,
which is clean).

**Does not compile on darwin: three places, all `Pdeathsig`.**

- `internal/executor/berth/berth.go:257` `wrapperCmd` sets `SysProcAttr{Pdeathsig: SIGTERM}`.
- `internal/install/installer.go:351` `runCmd` sets `{Setpgid: true, Pdeathsig: SIGTERM}` for `nix build` and the
  preparation steps.
- `internal/executor/berth/start_test.go:290` asserts the `Pdeathsig` of the wrapper.

Everything else (`syscall.Flock`, `Umask`, `Statfs`, `Access`, `Kill`, `Getpgid` in `killGroup`) exists on darwin;
`modernc.org/sqlite` is pure Go, so there is no cgo anywhere and `GOOS=darwin go build` works from Linux.

**Compiles, but is Linux-only at run time.**

| Where | What it assumes |
|---|---|
| `internal/telemetry/gpu.go`, `sampler.go`, `smistream.go` | `nvidia-smi` for card memory, load, power, temperature, bus id; `/proc/meminfo` for RAM (`HostRAM` is also what `fit.Real.Room` calls) |
| `internal/telemetry/sampler.go` (`observeGPU`, `Lost`) | cards that fall off the PCI bus (`gpu_lost` events) |
| `internal/executor/berth/*` | Berth v0.6.1 (Linux amd64 binary, `berthd` as a systemd user service, `$XDG_RUNTIME_DIR/berth.sock`), `/proc/<pid>/task/*/children` in `childrenOf`, process-group kill |
| `internal/executor/berth/install.go`, `cmd/vesta/berth.go` | `vesta berth install` writes `~/.config/systemd/user` and runs `systemctl --user` |
| `internal/preflight/preflight.go` | Berth binary and socket findings, `systemctl --user start berthd` as the fix |
| `internal/yield/yield.go`, `config.go` (`Yield`) | systemd user units, `systemctl --user is-active/stop` |
| `deploy/vesta.service`, `scripts/deploy.sh`, README "Set up a Host" | a systemd user unit with `KillMode=mixed`, `loginctl enable-linger`, `systemctl --user restart` over ssh |
| `internal/install` Nix runner, `internal/fit` `engine()` | native engines come from the Cookbook's Nix flake (ADR 0009); Nix needs root and a `/nix` volume on a Mac |
| `internal/install/docker.go`, `fit` `image()` | container engines; Docker on a Mac has no Metal, so a container launch cannot use the GPU |
| `scripts/check.sh` | GNU `stat -c`; fine on Linux, not on BSD `stat` |
| `internal/fit/fit.go`, `verdict.go` | a card has its own VRAM; RAM is a separate budget (`needs.host_ram_gb`) |
| web UI, CLI text | the word "VRAM" and a chart of card memory next to a chart of host RAM |

**Already there and reusable.**

- `executor.Executor` is the seam (ADR 0002) and `executortest.Run` is the contract any adapter's tests run.
- `cookbook.CardMatch.UnifiedMemory` and `Card.Backend`/`Vendor` already exist (for NVIDIA GB10-class machines); a Mac
  card is `{"vendor": "apple", "backend": "metal", "match": {"unifiedMemory": true}}`.
- `Sample.PowerW` is documented as 0 "when the driver reports none", and `fit.Fit` falls back from a measured peak to
  the card's catalog size when there is no recent sample. Both degrade the way a Mac without `macmon` needs.
- Host config is XDG-based (`config.ConfigDir`, `StateDir`, `DataDir`), so a folder per trial is one environment
  variable per directory.
- `internal/ui/devserver` runs the whole UI over fake engines with no GPU; it already vets on darwin.
- The inference endpoint, Cookbook, Pools, Fleet routing and telemetry store are OS-independent Go.

## Design

### Build tags and the seams

No `//go:build` on whole packages. Each OS difference is one small interface with a Linux file, a darwin file and a
fake, the way `telemetry` already takes `queryGPU` and `readMeminfo` as fields:

| Seam | Linux | darwin |
|---|---|---|
| child process attributes | `procattr_linux.go`: `Pdeathsig` (+ `Setpgid`) | `procattr_darwin.go`: `Setpgid` only; the guard (below) replaces `Pdeathsig` |
| host memory (`telemetry.HostRAM`) | `/proc/meminfo` | `sysctl hw.memsize`, `vm_stat` |
| GPU readings | `nvidia-smi` stream | Apple Silicon source (below) |
| Yield | `systemctl --user` | `launchctl` |
| Executor | Berth | local Executor |
| service install | systemd unit | LaunchAgent |

A test per seam runs on every OS against fakes; the files that are OS-specific hold only the thin call and the parser,
and the parser takes recorded text, so it is tested on Linux too (the fixtures come from the first real Mac session).
`go vet` on both `GOOS` values is part of the gate.

Which executor runs is a Host fact: `host.json` `executor` is `"berth"` or `"local"`, unset meaning Berth on Linux and
local on darwin. `Berth` settings are ignored by the local Executor; preflight reports only the findings that apply.

### Telemetry on Apple Silicon

Introduce `telemetry.GPUSource` (`Read(ctx) ([]Reading, error)`, `Close`) with two implementations: the existing
`nvidia-smi` stream, behaviour unchanged, and `metal`. A Mac has one GPU, integrated, so there is no bus id and no
lost-card tracking (`observeGPU` is skipped; the `gpu_lost` events never fire).

`metal` composes four readers, none needs root and none needs cgo:

| Field of `Sample` | Source | Notes |
|---|---|---|
| `UtilPct`, `PowerW`, `TempC` | `macmon pipe -i 1000`, one JSON object per line (`gpu_active_ratio`, `gpu_power`, `temp.gpu_temp_avg`), kept as a stream like `smistream.go` | [macmon](https://github.com/vladkens/macmon) (MIT, Rust) reads the IOReport and SMC/HID counters through private APIs, which is what `powermetrics` shows without `sudo`. It stays an external binary so private-API breakage is macmon's problem and Vesta stays pure Go. Without it, power and temperature are 0 and util comes from `ioreg` |
| `VRAMUsed` (GPU memory in use) | `ioreg -r -d 1 -w0 -c AGXAccelerator`, `PerformanceStatistics` | the allocated-memory keys (named `In use system memory`, `Alloc system memory` as far as we know); [INFERENCE] the exact keys and whether they include other processes' allocations are the first thing the borrowed-MacBook session checks. `Device Utilization %` there is the fallback for `UtilPct` |
| `VRAMTotal` | the GPU memory limit, see [Unified memory](#unified-memory-fit-and-what-the-ui-calls-it) | not a hardware number on a Mac |
| `RAMUsed`, `RAMTotal` | `sysctl -n hw.memsize`; used = total less (free + inactive + speculative + purgeable) pages from `vm_stat` | the same "available" idea as `MemAvailable`; cross-checked against macmon's `memory.ram_usage` in the session |

`ioreg`, `sysctl` and `vm_stat` are spawned per tick (one second while a Deployment is active, `idleEvery` otherwise),
a few milliseconds each; the session measures it. If it matters, one darwin-only cgo file (IOKit, libproc) replaces the
spawns without changing the interface (decision 9).

`Executor.Usage` (card bytes per Deployment, read every second) has no per-process GPU counter to read on a Mac. First
version: the Deployment's share is the GPU memory in use now less what was in use just before it started (taken when
the local Executor grants it), which is exact on an idle Mac and drifts when another app allocates. The better number
is the engine's `phys_footprint` (`proc_pid_rusage`, no root for one's own processes), which needs cgo or the slow
`footprint` tool; the session compares the three against llama.cpp's own report of its Metal buffers before one is
picked (decision 8).

CI cannot test the real sources: GitHub's hosted arm64 macOS runners are virtual machines, and [INFERENCE] they do not
expose the GPU, so `AGXAccelerator` is absent there. CI runs the parsers on fixtures and the sampler on a fake
`GPUSource`.

### Unified memory: Fit, and what the UI calls it

On a Mac the GPU and the CPU share one pool. Three consequences for the model Vesta already has:

1. **The "card" total is a policy, not a size.** macOS lets the GPU wire about two thirds of the RAM up to 32 GB and
   three quarters above ([modelvram](https://modelvram.com/llm-vram-calculator/mac-unified-memory): 10.7 of 16 GB,
   21.3 of 32, 48 of 64, 96 of 128 GB). It is Metal's
   [`recommendedMaxWorkingSetSize`](https://developer.apple.com/documentation/metal/mtldevice/recommendedmaxworkingsetsize);
   llama.cpp prints it at start (`ggml_metal_device_init: recommendedMaxWorkingSetSize`) and MLX reports it. It is a
   recommendation, not a wall, and it is not exactly the rule (one M4 Max 128 GB logs 84 %). `sudo sysctl
   iogpu.wired_limit_mb=N` raises it until reboot (0 means the default; MiB; macOS 14 and later).
2. **GPU memory and RAM are one budget.** A Deployment's weights count once, not as VRAM plus host RAM. macOS and the
   user's apps need some of it (the rule of thumb is 4 GiB up to 24 GiB of RAM and 8 GiB above; a heuristic, not
   Apple's).
3. **Other processes always hold some.** WindowServer, browsers and the Mac's own apps allocate GPU memory all the
   time, so "other processes" is never 0 the way it is on a headless NVIDIA box.

Design:

- **Memory model of a Host.** `fit.Machine` gains `Memory(h) Memory{GPULimit, RAMTotal, Unified bool, Reserve}`. A Host
  is unified when its card says `unifiedMemory`. The limit is, in order: `host.json` `gpu.memory_limit` (a size, for a
  Mac whose limit the rule gets wrong), `sysctl iogpu.wired_limit_mb` when not 0, then the rule above applied to
  `hw.memsize`. The session records what llama.cpp logged next to what Vesta computed; the rule and the log must agree
  to 1 % or the rule is replaced (decision 7). The limit becomes `Sample.VRAMTotal`.
- **Fit.** For a unified Host, `cardVRAM` keeps today's logic (sample total, less what other processes hold, else the
  catalog) with the total being the limit; the catalog fallback uses the limit rule on the card's memory size instead of
  `vram_gb` itself. A second check adds the recipe's GPU need and its host-RAM need and compares the sum with RAM less
  the reserve, so a model that fits the GPU limit but leaves macOS to swap is "no" with that reason. `fit.Answer`'s
  `VRAM` stays the field name on the wire (the control API, peers and the store keep `vram_*`); only words change.
- **Cards.** A Mac card is a chip and a memory size, since the same M2 ships with 8, 16 and 24 GB: `apple-m2-16gb`,
  `vram_gb` = the unified memory, `match.unifiedMemory` true. The Registry has none, so every Mac recipe is the
  Cookbook's and its Proofs are measured on a Mac; `provenOnCard` never matches a Registry proof for one. `vesta host
  check` reads `machdep.cpu.brand_string` and `hw.memsize` and says which card id to put in `host.json`.
- **What the UI and CLI say.** `/status` (and `/ui/api` status) gains `memory: {kind: "unified", label: "GPU memory",
  limit, ram}` for a unified Host and `{kind: "dedicated", label: "VRAM"}` otherwise; the web UI, `vesta ps`, `vesta
  fit`, `vesta metrics` and Fit's `Detail` take their word from it. The Fleet view labels each Host's block with its
  own word and its sum header says "GPU memory". The meter on a Mac has three segments: this Host's Deployments, other
  processes, and the room left under the limit; a hatched remainder up to RAM is "not GPU-addressable (macOS limit)",
  and its tooltip names the limit and, once, the sysctl that raises it (never run by Vesta). The chart's RAM series on a
  unified Host is drawn as the same pool ("RAM (shared)"), not as a second, independent number. Storage names
  (`vram_used`, the `peaks` table) do not change: renaming them is a migration and a peer-compatibility break for a
  label.

### Engine lifetime without `Pdeathsig`

On Linux the Berth wrapper dies with Vesta (`Pdeathsig`), Berth forwards the signal to the engine's group and releases
the lease. macOS has no such flag. The local Executor therefore starts every engine behind a **guard**, a tiny process
that is a child of `vesta serve` and outlives it:

```
vesta serve ── guard (pid G, own session) ── engine (pid E, process group E)
```

- The guard is the same binary (`vesta guard --parent PID --grace 30s -- ARGV...`, documented as internal in the
  README and `reference/cli.md`, which the tests that list every command require).
- It puts the engine in its own process group, forwards `SIGTERM` and `SIGINT` to that group, and exits with the
  engine's status.
- It watches the parent with kqueue: `EVFILT_PROC` with `NOTE_EXIT` on `--parent`, registered first and then checked
  with `getppid() == PID` so a parent that died before registration is not missed (`ESRCH` from `kevent` counts as
  dead). On parent exit it sends `SIGTERM` to the engine's group, waits `--grace`, then `SIGKILL`s it. `NOTE_EXIT` on the
  engine itself ends the guard without polling. `golang.org/x/sys/unix` has `Kqueue`/`Kevent` (it is already in the
  module graph).
- `Proc.PID()` is the guard's pid (signalling it reaches the engine, which is all `executor.Proc` promises).
  `Usage` walks the engine's process group (`ps -axo pid=,pgid=`), not `/proc`.
- If the guard itself is `SIGKILL`ed the engine is orphaned. That is accepted: the guard has no code path that exits
  without stopping the engine except its own death, and on Linux the equivalent is the same (kill the wrapper -9).
  The next `vesta serve` on the Mac, like Berth's `EvReattached`, has to find engines it did not start; how (a pidfile
  per Deployment in the state directory, checked against the process's start time) is part of slice 4.

The same code path, `stopGrace`'s ladder and `killGroup`, is already written in `executor/berth`; the local Executor
copies the ladder, not the Berth specifics. `internal/install`'s `runCmd` (nix build, preparation) uses `Setpgid` on
darwin and loses `Pdeathsig`: an orphaned build after a Vesta crash is harmless and is cleaned by its marker never
being written. Alternative to kqueue considered and not chosen: the guard holds the read end of a pipe whose write end
is `vesta serve`'s, EOF meaning the parent died (portable, no pid reuse question). It is simpler, and a good fallback
if kqueue misbehaves in the session; Genar asked for kqueue.

### The local Executor

`internal/executor/local` implements `executor.Executor` for a Host whose GPU needs no arbiter: one GPU, no PCIe
devices to hand between VMs, no game drain yet.

| Method | Behaviour |
|---|---|
| `Start` | refuse with the reason when the Deployment cannot hold (a container launch: "Docker has no Metal"; not enough room, by Fit's number); start behind the guard; `EvGranted` once the guard reports the engine started |
| `Stop` | `SIGTERM` the guard, the ladder above, `EvDraining` then `EvFreed`; nil when nothing runs |
| `Hold` | stop every Deployment, refuse `Start` until released (`vesta free`, Keep) |
| `Usage` | per Deployment, as in telemetry above |
| `Unleased` | always empty (no containers) |
| `Events` | `granted`, `draining`, `freed`, `reattached`; no `claim.*`, no `stray` yet |
| Deployments at once | more than one only when Fit says both fit under the limit; otherwise a start that needs the room stops the running one, the way Berth does for a contested card |

`executortest.Run` is the acceptance suite, run with a fake engine (`sh -c 'while :; do sleep 1; done'` behind a real
guard), so the contract is tested in CI on macOS, where the kqueue path is real.

### launchd: serving and Yield

**Serve.** A LaunchAgent, `~/Library/LaunchAgents/app.getvesta.vesta.plist` (label `app.getvesta.vesta`), loaded in the
user's GUI domain: `launchctl bootstrap gui/$(id -u) PATH`, removed with `launchctl bootout gui/$(id -u)/LABEL`. It
runs only while that user is logged in, which is what Genar chose; a LaunchDaemon would run at boot but is a
`sudo`-installed system job and not what a borrowed laptop should get.

```xml
<plist version="1.0"><dict>
  <key>Label</key><string>app.getvesta.vesta</string>
  <key>ProgramArguments</key><array><string>@HOME@/.local/bin/vesta</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>ExitTimeOut</key><integer>270</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>@HOME@/.local/state/vesta/serve.log</string>
  <key>StandardErrorPath</key><string>@HOME@/.local/state/vesta/serve.log</string>
  <key>EnvironmentVariables</key><dict>
    <key>PATH</key><string>@HOME@/.local/bin:/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
  </dict>
</dict></plist>
```

It maps the systemd unit key by key: `Restart=on-failure` and `RestartSec=5` are `KeepAlive.SuccessfulExit=false` and
`ThrottleInterval`; `TimeoutStopSec=270` is `ExitTimeOut` (serve drains up to 2 min, then stops engines for up to 2
more). `ProcessType Interactive` keeps launchd from throttling a GPU server as a background job. launchd has no `%h`
or `~` expansion, so `deploy/app.getvesta.vesta.plist.in` holds `@HOME@` and the README step is one `sed`. launchd does
not rotate `serve.log`; a size cap is a follow-up inside serve, not a newsyslog file. There is no `KillMode=mixed`:
launchd stops the job's main process and, after `ExitTimeOut`, kills what is left. Engines run in their own groups
behind guards, so the guard's parent watch is what ends them if serve is killed rather than drained. [INFERENCE] The
session restarts the agent with an engine running to confirm the engine is stopped by serve's drain and not by launchd.

**Yield.** `host.json` `yield` lists launchd labels on a Mac (the validation message stops saying "systemd user
service"). `yield.Units` is an interface with `Active` and `Stop`; the darwin one runs `launchctl print
gui/UID/LABEL` (active when its output has `state = running` or a `pid =` line) and `launchctl stop LABEL` (`bootout`
would unload the job, and Vesta "never starts it again", so the user's job stays loaded and without `KeepAlive`, which
the README says and `vesta host check` warns about). Tests parse recorded `launchctl print` text. The same label type
is what `Keep` pins.

### Engines, in order

All Mac engines are native launches (`kind: host`), since containers get no Metal. `backend: "metal"`.

1. **llama.cpp (Metal).** The first engine and the one the borrowed-MacBook session proves. llama.cpp builds on
   aarch64-darwin with Nix ([its flake](https://github.com/ggml-org/llama.cpp/blob/master/flake.nix)) and publishes
   `llama-bNNNNN-bin-macos-arm64.tar.gz` with every release. A borrowed Mac cannot have Nix put on it (root, a `/nix`
   volume), so the first install kind is the **archive** ADR 0009 left for "Hosts without Nix (Windows and macOS)": the
   launch pins `archive:<url>#sha256=<hex>`; `vesta install` downloads, verifies the hash, unpacks under
   `$XDG_DATA_HOME/vesta/engines/<launch id>/<sha256 prefix>/`, runs the launch's `prepare` with `${engine}` for that
   directory and writes the mark last, like the Nix path. A changed archive changes the pin, so proofs of the old build
   stop counting, as ADR 0009 intends. Nix stays the choice on a permanent Mac Host. Fit's `engine()` learns the
   archive mark. Files fetched by Go carry no quarantine attribute, so Gatekeeper does not block them; [INFERENCE] the
   release's dylibs load under their `@rpath` unchanged, which the session checks.
2. **MLX (`mlx-lm`).** `mlx_lm.server` speaks the OpenAI API and loads MLX-format weights (safetensors, from the
   `mlx-community` hub org or converted), so a recipe pins MLX weights, not a GGUF. It is Python: the install kind is a
   hash-locked environment (`uv`/`pip --require-hashes` from a lock file the engine profile pins) in the engines
   directory, same mark mechanism. Needs a Dialect check and a readiness probe check (whether it exposes a health
   route is to be confirmed). Install kind: decision 11.
3. **vllm-metal.** [vllm-project/vllm-metal](https://github.com/vllm-project/vllm-metal) (Apache 2.0; v0.34.0, November
   2026) is a vLLM plugin on MLX with paged attention and continuous batching; it needs macOS 15 or later on Apple
   Silicon and installs by Homebrew formula or a curl installer into a venv. It reuses the Python install kind of 2 and
   the `vllm` Dialect; the engine profile says `engine: "vllm"`, `backend: "metal"`. `profile.go`'s
   `--safetensors-load-strategy eager` special case is keyed on `backend == "nvidia"` and must not fire for it. Last,
   because the vLLM-shaped features (batching, speculative decoding, sleep mode) only pay off with several clients and
   a Mac Host is a trial machine for now.

Basalt (the Blackwell-only native engine) is not offered: a recipe whose launch is Basalt targets an NVIDIA card, so a
Mac Host never matches it.

### Games mode on a Mac

Berth's game detection (Steam, Lutris, gamescope) is the Linux Executor's; the local Executor has no claim rules, so
the claim banner, "GPU held by" and the drain-for-a-game flow do not exist on a Mac at first. What works: `vesta free`
and Keep (the local Executor's `Hold`) and Yield (launchd labels). A claim rule for a Mac would be a Host-level list of
process names the local Executor polls (`ps`, 2 s) and turns into `claim.started` / `claim.ended`, reusing the
existing banner and drain. Whether anyone wants that on a Mac is decision 13; it is a late slice and not built
before that is answered.

## The borrowed-MacBook protocol

Goal: prove what CI cannot (real sources, real Metal, real kill semantics, launchd, one joined request) in about an
hour, then leave nothing behind. Done by Genar, or by an agent with Genar on the machine. Nothing here needs `sudo`;
nothing in it runs `iogpu.wired_limit_mb`.

**Before.** The owner agrees to what runs (a ~1.5 GB GGUF and llama.cpp from GitHub; a `vesta` binary; optionally
Tailscale); power connected, Low Power Mode off, `sw_vers` and the chip noted. Files prepared elsewhere: the
`vesta-darwin-arm64` artifact of the macOS CI job, the pinned llama.cpp archive and its sha256, a pinned `macmon`
release binary with its sha256, the tiny Cookbook holding the Apple card, the engine profile and the recipe. Fetch with
`gh run download` or `curl` (a browser download is quarantined and Gatekeeper refuses an unsigned binary; Go signs the
arm64 binary ad hoc, so `xattr -d com.apple.quarantine` is the whole fix if it happens).

**The folder.** Everything lives under one directory, `T=~/vesta-trial`:

```sh
export T=$HOME/vesta-trial
export XDG_CONFIG_HOME=$T/config XDG_STATE_HOME=$T/state XDG_DATA_HOME=$T/data XDG_CACHE_HOME=$T/cache
export PATH=$T/bin:$PATH
touch /tmp/vesta-trial.stamp                       # for the leftovers check at the end
printf %s "$XDG_STATE_HOME/vesta/control.sock" | wc -c   # must be below 104 (sun_path on macOS)
```

**Steps.** Each records its output in the card's comment; the first three also become test fixtures.

1. *Ground truth, before Vesta.* `sw_vers`, `sysctl hw.memsize iogpu.wired_limit_mb machdep.cpu.brand_string`,
   `vm_stat`, `ioreg -r -d 1 -w0 -c AGXAccelerator`, `macmon pipe -s 5`, `system_profiler SPHardwareDataType`. Strip
   serial numbers, save as `testdata`.
2. *Host check.* `vesta host check` reports the Apple card id, the missing Berth as not applicable, the macmon finding,
   no Docker as expected.
3. *Run serve in the foreground* (loopback only) in one terminal: `vesta serve`. No LaunchAgent yet.
4. *Install and start.* `vesta install` the recipe (archive verified, weights fetched), `vesta up`, three requests.
   Pass when: the llama.cpp log's `recommendedMaxWorkingSetSize` equals Vesta's limit within 1 %; the sample's GPU
   memory in use is within 10 % of `ioreg` and rises by about the engine's reported Metal buffer size at load; util is
   above 0 during decode and power and temperature agree with macmon's own screen; RAM agrees with Activity Monitor
   within 5 %; `Usage` for the Deployment is within 15 % of llama.cpp's reported buffers (this checks decision 8).
5. *Fit.* `vesta fit` of the recipe says yes with the limit named; of a recipe whose weights exceed the limit says no
   and names the limit and the reserve.
6. *Lifetime.* `kill -9` the serve process: the engine is gone within 10 s (the guard). `kill -9` the engine: `vesta
   ps` shows it failed within 5 s with the exit cause. Ctrl-C on serve: engines drain. No orphan in `pgrep -fl 'llama|vesta'`.
7. *launchd.* Install the LaunchAgent with `@HOME@` replaced, start an engine, `launchctl kickstart -k` the agent: the
   engine is stopped by serve's drain, serve returns, the agent's log is written. Create a dummy agent
   `app.getvesta.trial.dummy` (`sleep 3600`, no `KeepAlive`), put it in `yield`, start a recipe whose room it holds
   against: it is stopped, and Vesta does not start it again.
8. *Join (optional, only if the owner agrees).* `vesta host add` is ssh in one direction: from the home Host to the
   Mac (needs Remote Login switched on, a system setting) or from the Mac to the home Host (needs an ssh key on the
   borrowed machine, authorised on the home Host for the trial only). Tailscale joins with an **ephemeral, tagged,
   single-use** auth key whose tag the Fleet's ACL lets reach only this Host's port 7700 and be reached by the home
   Hosts; `listen` gets the tailnet address; `host add` makes the peer keys, and one request for the Mac's alias is
   forwarded and answered. Keys and tokens on a borrowed machine are revoked, not forgotten: step 9 does it.
9. *Uninstall.* `launchctl bootout gui/$(id -u)/app.getvesta.vesta` and `.dummy`, remove the plists, stop serve and
   engines, `tailscale logout` and delete the node in the admin console, revoke the auth key and the ssh key, `vesta
   host rm` the Mac on the home Host (it drops the peer keys), `rm -rf $T`.
10. *Nothing left.* `find ~ -newer /tmp/vesta-trial.stamp -not -path "$T/*" -not -path "$HOME/Library/Caches/*"` is
    empty or explained; `ls ~/Library/LaunchAgents | grep -i getvesta` is empty; `lsof -nP -iTCP:7700` is empty;
    `pgrep -fl 'vesta|llama|macmon'` is empty. Metal's shader cache in the per-user cache directory
    (`getconf DARWIN_USER_CACHE_DIR`) is the known straggler; it belongs to the system and is harmless.

**After.** Sanitized fixtures committed, a comment on the card with each step's result, what the numbers say about
decisions 7 and 8 written on the cards, bugs filed as cards.

## Decisions

Genar's answers (2026-12-14). 1 to 6 are the brief; 7 to 16 accept the recommendations this design made.

1. **CI first.** GitHub Actions on macOS arm64 runners: build, unit tests, telemetry against fakes.
2. **Real tests occasionally, on a borrowed MacBook**: installed in a separate folder, llama.cpp, telemetry and fit
   verified, uninstalled, joined through Tailscale only during the test.
3. **No permanent Mac Host.** So no release, deploy script or auto-update for a Mac; the CI artifact is what the trial
   runs.
4. **Engines in this order**: llama.cpp (Metal), then MLX (`mlx-lm`), then vllm-metal.
5. **Serve under a LaunchAgent** (a user session), engine lifetime by a kqueue parent watch, Yield through launchd.
6. **The UI says "GPU memory" on a Mac.**
7. **GPU memory limit**: the rule (two thirds up to 32 GB, three quarters above), then `sysctl iogpu.wired_limit_mb` when
   not 0, with a `host.json` `gpu.memory_limit` override, checked against llama.cpp's `recommendedMaxWorkingSetSize` in
   the trial. Not Metal directly (that needs cgo), not the engine's log line.
8. **GPU memory per Deployment**: "in use now minus in use before the start" first; the trial compares it with
   `phys_footprint` and llama.cpp's reported buffers, and a later card changes it only if the numbers say so.
9. **No cgo on darwin for now**: `ioreg`, `sysctl`, `vm_stat` and `macmon` are spawned, so `GOOS=darwin go build` keeps
   working from Linux. Revisit if the trial shows the spawns cost too much.
10. **`macmon` is optional**, pinned by release and sha256 like Berth; without it `vesta host check` warns and power and
    temperature read 0.
11. **Engines without Nix**: the archive kind for llama.cpp (a release tarball pinned by sha256) and a hash-locked
    Python environment for MLX and vllm-metal. Nix stays the choice on a permanent Mac Host; Homebrew is not used, since
    a Launch's digest cannot pin it.
12. **`vesta guard`**: a new internal command, the engine's parent watch. launchd's group kill does not cover serve run
    from a terminal, as the trial does.
13. **No Games mode on a Mac until someone wants it.** `free`, Keep and Yield cover the case where the Mac is also
    someone's computer; process-name claim rules are the later design (kata nmv9, needs-triage until then).
14. **Joining from the borrowed MacBook**: an ephemeral, tagged, single-use Tailscale auth key and an ssh key made for
    the trial; `vesta host add` is run from the Mac, so Remote Login stays off; both keys, the node and the peer keys are
    revoked at uninstall (step 9). Whether Tailscale is the app or a userspace `tailscaled` in the trial folder is
    settled by the first trial: the app unless userspace accepts inbound connections without `tailscale serve`.
15. **Paths**: `~/.config`, `~/.local/state`, `~/.local/share` as `config.xdg` has them, not `~/Library/Application
    Support`.
16. **Support wording** in the README: "macOS on Apple Silicon is supported as an experimental Host: built and
    unit-tested in CI, verified by hand on real hardware before a release that touches it."

## Done when

- `GOOS=darwin GOARCH=arm64 go vet ./...` and `go test ./...` are green on a macOS arm64 GitHub runner on every push
  to a pull request, and the job uploads `vesta-darwin-arm64`.
- On that runner, with fakes, a Mac Host's telemetry produces Samples (GPU memory, limit, RAM, util, power, temperature),
  Fit answers for a unified Host with the limit and reserve in its detail, the local Executor passes `executortest.Run`,
  the guard stops a fake engine when its parent is killed, and the launchd Yield parses recorded `launchctl` output.
- The web UI, `vesta ps`, `vesta fit` and `vesta metrics` say "GPU memory" for a unified Host and "VRAM" for others;
  `scripts/uicheck.sh` green with the Mac fixture.
- The protocol ran once on a real MacBook: every pass criterion in steps 4 to 7 met or filed as a card; step 10
  empty; fixtures from step 1 committed.
- llama.cpp serves a recipe from the Cookbook on a Mac Host as a proven Deployment (a Proof measured on the Mac).
- README ("Set up a Host" for macOS, Settings for `executor`, `gpu.memory_limit`, `yield` labels), CONTEXT.md (Card on a
  unified Host, GPU memory, Executor's second adapter), docs-site `reference/cli.md` for `guard`, and `scripts/check.sh`
  green on Linux.

## Slices (kata cards)

1. macOS CI: darwin compile fixes (the three `Pdeathsig` sites behind `procattr_*`), a workflow that vets, tests and
   builds on a macOS arm64 runner, uploads the binary; triage the tests that fail there. (kata jsd3)
2. Telemetry on Apple Silicon: `GPUSource`, the `metal` source with parsers and fakes, `HostRAM` per OS. (kata p8ch)
3. Unified-memory Fit and the "GPU memory" words: memory model, limit, reserve, Apple cards, `/status`, UI, CLI. (kata g71a)
4. The local Executor and the guard. (kata p6hp)
5. launchd: LaunchAgent for serve and Yield through `launchctl`. (kata tpp4)
6. Engine install without Nix: the archive kind, llama.cpp Metal engine profile, Apple cards and a recipe in the
   Cookbook. (Decision 11.) (kata j9js)
7. The borrowed-MacBook trial script and its Tailscale and key policy. (Decision 14.) (kata 1873) Built as `scripts/mactrial.sh`, tested against fakes in `scripts/mactrial_test.go`; `scripts/testdata/mactrial` holds hand-written step 1 captures and their sanitized form until the first real run.
8. MLX engine. (Decision 11.) (kata vyny) Built: the `python` install kind (`internal/install/python.go`), the `mlx-lm-metal` engine profile and a recipe in `internal/cookbook/testdata/apple`, and a `ready` probe, since `mlx_lm.server` answers `/v1/models` before its model loads and takes a model name for a hub download; its Proof is measured in the first borrowed-MacBook session.
9. vllm-metal engine. (kata mfw8)
10. Games mode on a Mac. (Decision 13.) (kata nmv9, needs-triage until wanted)

Slices 2, 4 and 5 need only slice 1 (kata's blocked-by says so); 3 also needs 2; 6 and 10 need 4; 7 needs 4 and 5, and the fixtures of its first run replace slice 2's hand-written ones; 8 needs 6 and 9 needs 8.

## Not in scope

- A permanent Mac Host: releases, `scripts/deploy.sh` for a Mac, auto-update, Mac-hosted Cookbook or telemetry
  aggregation.
- Intel Macs, and Linux on Apple Silicon (Asahi).
- Running `sudo` anything for the user: no `iogpu.wired_limit_mb` from Vesta, no LaunchDaemon.
- Containers on a Mac (no Metal in Docker).
- Basalt and other NVIDIA-only engines.
- iPhone/iPad, and the Neural Engine (ANE power is not shown).
- Windows (a different Executor and another design).
- Renaming `vram_*` in storage, the control API or peers; only labels change.
- Linux Go CI (the repo has none yet; the macOS workflow is first by Genar's choice and the same workflow can take a
  Linux job later).
