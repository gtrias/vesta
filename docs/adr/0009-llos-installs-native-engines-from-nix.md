# llos installs native engines from Nix packages in the Cookbook

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

A launch whose engine runs natively on the Host names a Nix package of the Cookbook's flake (`nix/flake.nix`) and pins
its store path in `install` (`"nix:/nix/store/<hash>-<name>"`). `llos install MODEL` builds that package on the Host
(`nix build`, its out-link a gcroot), refuses it when the store path is not the one pinned, runs the launch's
preparation (`nix.prepare`, with `${nix}` the store path) in the run directory, and writes a mark last. Starting a
recipe whose launch has `nix` and no matching mark is refused before anything running stops, `llos up --force`
included. Each Host builds its own engines; the install runs in `llos serve`, one at a time per Host, and the CLI
follows its log.

## Considered options

- Keep the free-text `install` of the Registry's host launches, a script someone runs by hand: unreviewed, run with
  the user's network and home directory, and nothing tells whether the binary on disk is the one proven.
- Release archives with a sha256 (an `archive` install kind): no build, but someone has to build and host them per
  CUDA arch; it stays possible later, for Hosts without Nix (Windows and macOS releases).
- Containers for every engine: the native engines (Basalt, Strata) exist to avoid their overhead, and some need the
  host's driver stack as is.

## Consequences

This replaces ADR 0002's "Native engines are not installed by `llos`; their binaries are built by us": for a launch
with `nix` they are, from a reviewed `.nix` file built in Nix's sandbox. `install` is one of the host-pin fields, so a
changed package changes the launch's pin, and proofs and telemetry of the old engine stop counting for it, which is
what ADR 0002's hash in the launch digest was for. `llos cookbook pin ID` re-evaluates the package and rewrites the
launch's `install`; `llos cookbook check` reports a launch whose package no longer evaluates to its pin.

A Host that installs needs Nix with flakes and its daemon, the build user `trusted-users` entry when store paths are
copied in from another Host, and, for CUDA engines, the driver's libraries linked into `/run/opengl-driver/lib`. The
engine's preparation still runs with the user's network (Strata's downloads its weights); confining it is a later
project, as are weights in llos's store and `llos gc`. Linux only, like `llos`.

## Note: the archive kind

[ADR 0018](0018-hosts-without-berth-run-a-local-executor.md) takes the "release archives with a sha256" option for Hosts
without Nix, starting with macOS. A host launch may pin `install: "archive:<url>#sha256=<hex>"` with an `archive` object
(in place of `nix`): `vesta install` downloads the archive, checks the hash, unpacks it under
`$XDG_DATA_HOME/vesta/engines/<launch>/<sha prefix>/`, runs `archive.prepare` with `${engine}` for that directory and
writes the mark last. Fit reads that mark as it reads the Nix one. Nix stays the choice where it is available.

The same note covers the Python kind: a host launch may carry a `python` object (a version and a hash-locked
requirements list) in place of `nix` or `archive`, and `vesta install` builds that environment under the same engines
directory (the Engines and weights guide).
