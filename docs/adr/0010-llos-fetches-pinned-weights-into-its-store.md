# llos fetches pinned weights into its store

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

`llos install MODEL` fetches the weights a recipe's launch pins (`repo` at a 40-hex `revision`, `files` as fnmatch
patterns) from Hugging Face into llos's store, `<store>/<org>/<repo>@<revision>/`, for every launch, container or
native. Each file is verified as it arrives against the hashes the hub lists for that commit (LFS sha256, git blob
sha1), and a manifest written last says which pattern sets are complete. Starting refuses a recipe whose weights of the
store are not installed, before anything running stops. Engines read their weights from the store, linked into their
run directory; what they derive from them stays in that run directory.

## Considered options

- A separate `llos pull`: two verbs and two "not ready" states for one question, can this recipe start here; and a
  native engine's preparation needs the weights first anyway.
- Downloading on start: a client's request would wait for, and fill the disk with, tens of GB.
- Per-file hashes in the Cookbook: the commit already pins the files, and the Registry's format has no such field.
- Checking sizes only: a damaged file of the right size would pass.

## Consequences

Every weights directory a Host had filled by hand counts as not installed until `llos install` hashes it in place (a
file at its repo path and size is verified, not downloaded); weights that are not files of a Hugging Face commit, such
as a Basalt conversion, stay adopted in `host.json`, which llos uses without checking. Engines stop fetching model
weights themselves: Strata reads its GGUFs from the store (`--gguf-dir`) and keeps its packs in the run directory.
The manifests and per-launch run directories are what `llos gc` will read. This makes the weights half of ADR 0009's
"later project" real; mirrors, parallel downloads and sharing files across revisions are left out.
