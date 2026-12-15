# Hardware pages: a public page per GPU and per model (kata tdev)

Status: first batch built. Genar's decisions of 2026-12-15 are in [Decisions](#decisions).

## Problem

Someone choosing a GPU or a model wants to see what runs on which card, how fast, and where each number comes from.
Vesta already has the data: the Registry's recipes carry the lab's proofs (decode and prefill tok/s, gates), and `vesta
fit` separates measured, proven and estimated. Nothing publishes it. local.sybilsolutions.ai shows the shape: a page per
GPU, a row per model with engine, format, speeds, context, the command, and a label for each figure's origin.

## Decisions

1. Publish only recipes that have a Registry proof. Measurements from Genar's own machines (peak VRAM, speeds in
   telemetry) are not published.
2. Pages live at `getvesta.app/gpu/` and `getvesta.app/models/`, not under `/docs`.
3. Never published: Host names, machine names, the proof's `on`, `log` and `served` fields, requests, telemetry.

## Design

`internal/pages` turns a Registry checkout into static HTML; `cmd/sitegen` is its entry point
(`go run ./cmd/sitegen -registry DIR -out OUT`). `docs-site/scripts/assemble.mjs` runs it after the docs build, reading
`$VESTA_REGISTRY_DIR` or a shallow clone of the public Registry, so `scripts/landing/landing.mjs deploy` publishes the
pages with the landing and the docs. `site/` may not contain `gpu/` or `models/`.

- `/gpu/` lists the cards, `/gpu/CARD/` has one row per published recipe: model, engine, weights format, decode, prefill,
  context, evidence label and the command (`vesta up RECIPE`).
- `/models/` and `/models/MODEL/` are the same rows grouped by model, with the card in the first column.
- Published cards are the list in `cmd/sitegen` (first batch: `rtx-5090-32gb`); a model is published when one of its
  recipes is on a published card.
- Design: the landing's tokens (ink, persimmon, ivory; Zilla Slab, Big Shoulders Display, DM Sans).

### Evidence label

A recipe is published when it is not a Draft and has a proof that is not withdrawn. Its label comes from its best proof:

| Label | Proof | Figures |
| --- | --- | --- |
| Tested on this card | dated, run by the Registry's lab (not `reported`) | decode, prefill |
| Reported by its author | `reported` | what the author recorded, `—` when none |
| Earlier check | no date (the Registry's legacy mark) | `—` |
| — | not measured | `—` |

A recipe with no usable proof is not published. A number the proof does not hold is a dash, never an estimate.

## Not in this batch

Cards other than the RTX 5090 32 GB (add the id to `gpus` in `cmd/sitegen`), VRAM peaks, and measurements from Hosts.
