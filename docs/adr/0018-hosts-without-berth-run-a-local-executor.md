# Hosts without Berth run a local Executor; an Apple Silicon Mac is the first

Status: accepted

Vesta has assumed a Linux Host with NVIDIA cards, with [Berth](0002-executor-interface-berth-first.md) arbitrating them.
An Apple Silicon Mac is a useful Host for running Metal engines, but Berth does not run there, and a Mac differs from a
Host with discrete cards in ways the single Executor and the card model do not allow for. Decided (what the design
leaves to a trial on real hardware, such as the GPU memory limit rule, is checked there and may change a detail, not these choices):

- **A second Executor, `local`**, implements the same interface as Berth (ADR 0002 kept it so that it could be replaced)
  for a Host whose GPU needs no arbiter. It starts each engine behind a small guard process of the same binary that
  watches its parent with kqueue and stops the engine's process group when Vesta dies, which is what `Pdeathsig` and
  Berth's wrapper do on Linux. `host.json` `executor` chooses; unset means Berth on Linux and `local` on macOS. Containers
  are not run there: Docker has no Metal. (On Linux they are, since [0019](0019-a-cpu-only-linux-host-is-an-evaluation-host.md):
  a CPU evaluation Host.)
- **Unified memory is a property of the Host, not a size of the card.** A Mac's "card memory" is the part of RAM the GPU
  may wire (about two thirds up to 32 GB, three quarters above, or what `iogpu.wired_limit_mb` says), shared with the
  system and with every other process. Fit adds GPU and RAM needs into one budget on such a Host and keeps a reserve for
  macOS. The words in the web UI and the CLI are "GPU memory" there and "VRAM" elsewhere; names in storage and on the wire
  do not change.
- **Telemetry reads a Mac without root and without cgo**: `macmon` (an external, pinned binary) for utilisation, power and
  temperature, `ioreg` for GPU memory in use, `sysctl` and `vm_stat` for RAM. A missing reading is 0, as for a driver that
  reports none.
- **Native engines on a Host without Nix install from a pinned archive.** [ADR 0009](0009-llos-installs-native-engines-from-nix.md)
  left this open ("an `archive` install kind ... for Hosts without Nix (Windows and macOS releases)"); it is now the first
  non-Nix kind: a release tarball pinned by sha256, unpacked into the engines directory of the data directory, marked
  last, with the launch's digest changing when the archive does. Nix stays the choice on a Host that has it.
  An engine that is a Python program (mlx-lm) is the second: a hash-locked environment, the whole of it pinned in the
  profile as a requirements list in which every file carries its sha256, built by `uv` (or `pip`) under the engines
  directory with nothing resolved or built at install time, marked last, with the launch's digest changing when the lock
  does. Homebrew and an unpinned `pip install` are not used, since a digest cannot pin them.
- **`vesta serve` on a Mac runs as a LaunchAgent**, in the user's session, and Yield names launchd labels where it names
  systemd user units on Linux.

## Considered options

- Port Berth to macOS: Berth is Linux and NVIDIA by design (NVML, `/proc`, PCI games detection), one maintainer and
  alpha; a port is a project of its own and a Mac has nothing for it to arbitrate. The Executor interface is the reason
  not to.
- A Mac as a remote engine only, with `vesta serve` on a Linux Host driving it over ssh: the Mac's telemetry, Fit and
  lifetime are the Mac's to answer, and every one of them would need a protocol that Vesta does not have.
- Treat a Mac's GPU memory as VRAM like any other card: it overstates what fits by the amount macOS and the user's
  apps keep, and the word "VRAM" is wrong for the one machine where it is not a separate memory.
- cgo for Metal, IOKit and libproc: exact readings, but it ends `GOOS=darwin go build` from Linux and puts private APIs
  in Vesta. Kept as a later option if shelling out proves too slow or too coarse.
- Homebrew or `pip install` for engines: moving targets that a Launch's digest cannot pin.

## Consequences

ADR 0002's "Berth first" stays true on Linux; what changes is that nothing outside an Executor package may assume Berth
exists, which the interface already says and the Mac makes testable: `executortest.Run` runs against both. The first
non-NVIDIA Cards enter the Cookbook (`vendor: apple`, `backend: metal`, `unifiedMemory`) and have no Registry recipes, so
every Mac recipe is the Cookbook's and is proven on a Mac. Mac support is experimental and has no permanent Host: it is
built and unit-tested in CI on every change, with fakes for what a virtual runner cannot expose, and run on real hardware
by hand before a release that touches it. The documentation says so (Set up a Host by hand).

The `local` Executor runs one Deployment at a time unless it is given a room rule; a Group ([0021](0021-groups-let-deployments-share-a-card.md))
is what gives it one, from the memory each member needs, so a Mac shares only what the Cookbook groups.
