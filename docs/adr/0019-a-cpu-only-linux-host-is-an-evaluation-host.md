# A CPU-only Linux Host is an evaluation Host

Status: accepted (2026-12-14, the maintainer: decision 5 of the
[install and first-run design](../superpowers/specs/2026-12-14-install-onboarding-design.md)). Amends
[0018](0018-hosts-without-berth-run-a-local-executor.md), which kept containers off the local executor.

A stranger without an NVIDIA card, an RDNA3/RDNA4 card or an Apple Silicon Mac could not get a single answer from Vesta:
Berth refuses a machine without a card it supports, and the local executor refused containers, while the Registry's
only CPU recipes run in containers ([onboarding audit](../research/onboarding-audit.md), friction S1 #2). CI could not run
the product end to end for the same reason. Decided:

- **A Linux Host whose cards are all CPUs is a CPU evaluation Host.** It is for trying Vesta, not for daily use, and
  says so: `vesta doctor` has an `evaluation` finding, the web UI labels the Host "CPU evaluation", and the
  requirements table lists it as evaluation. `vesta init --cpu` sets it up: executor `local`, the Registry's
  `x86-64-avx2-cpu` card, and a Cookbook whose `vesta/starter.json` puts LFM3 1.7B first (the Registry's fastest CPU
  proof, 32K context), so `vesta try` answers with it.
- **The local executor runs container launches on Linux.** A container launch's engine is the docker client behind
  `vesta guard`; a stop removes the Deployment's labelled container (`vesta.deployment`), and one a killed client left
  is an unleased engine, as under Berth. On a Mac containers stay refused: Docker there has no Metal.
- **A container launch on a CPU card gets no `--gpus all`**: there is no GPU to give, and docker without the NVIDIA
  container toolkit refuses the flag.
- **A CPU card has no card memory.** A start and `vesta fit` judge its recipes by RAM and disk, never by a GPU sample,
  so they do not say "no readable GPU sample" or "card contested" there.
- **The guard watches its parent on Linux through the parent death signal** (`prctl(PR_SET_PDEATHSIG)`, asked for by the
  guard itself), as Berth's wrapper does with `Pdeathsig`; kqueue stays on macOS, and a parent that is not the guard's
  own (a restarted serve that adopted it) is polled.

## Considered options

- No CPU Host at all, a doctor message only (the requirements table's "not yet"): a stranger without a supported card
  still never sees an answer, and CI cannot walk the Quick start.
- Berth on the CPU: Berth is an arbiter of cards, and a CPU has nothing for it to arbitrate.
- Host launches only (a llama.cpp binary instead of the Registry's container): the Registry's CPU recipes are
  containers and it is read-only to Vesta ([0016](0016-registry-is-shared-cookbook-is-yours.md)).
- A curated first model per card class in Vesta: decision 6 of the design rejected curated lists; the Cookbook's
  `starter.json`, which `init` writes, is the owner's override that already exists.

## Consequences

`scripts/onboarding-smoke.sh` walks the Quick start on a CPU evaluation Host in a fresh `ubuntu:24.04` container and
runs nightly in CI: the one place the whole path, from `install.sh` to a client's request, is proven every night. AMD cards Berth does not support and Intel GPUs stay unsupported: such a machine can be a CPU evaluation
Host, which does not use its GPU.
