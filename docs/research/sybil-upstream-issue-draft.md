# Draft: upstream issue for sybil-solutions/local-ai-registry

Kata vesta#nhp3. For Genar's review. Nothing has been posted. Post it as a plain issue (no template: proposals such as
#722 are filed that way), to 0xSero, after Genar approves.

What the upstream repo shows (checked 2026-12-15): `CONTRIBUTING.md` does not exist; the PR template asks for one change per PR,
evidence (lab or kit output, measured numbers), `make check` / `tools/validate.py` passing, a run on real hardware, and no
unpinned weights or images. A recipe is a small JSON file with a `proof` array; a proof is
`{at, on, gpu, gates, tps, prefill, served, log}` (plus `proxy`, `legacy`, `withdrawn`). `lab.py check` validates it.
No open or closed issue asks for tool attribution. `vesta publish` already opens its pull requests from `lab.py check`-clean
files, so every one follows that template.

---

**Title:** Vesta offers its proofs and recipes; could a proof name the tool that produced it?

Hi 0xSero, and thanks for the registry. It is what [Vesta](https://getvesta.app) reads: Vesta is an open-source tool
that runs these recipes on a Host (`vesta install`, `vesta up`) and re-proves them with your lab (`vesta prove`).

Two things, both optional and yours to decide.

**1. Contributing.** When someone proves a recipe with Vesta on a card, they can send it with `vesta publish`. It forks the
registry, adds the recipe, its frozen launch and its card, runs `lab.py check`, and opens a pull request that fills in your
template (evidence, real hardware, pinned weights and images). Nothing is sent unless the person asks. We would
like to keep contributing this way, one recipe per PR, and are happy to follow whatever you prefer: batch size, which cards
or models are wanted, bounty rules.

**2. A field naming the tool.** A proof today says where and on what it ran (`on`, `gpu`) but not which tool ran it. Could
a proof carry an optional field, for example:

```json
"proof":[{"at":"2026-12-15","on":"own","gpu":"RTX 3090", ..., "tool":"vesta"}]
```

or a link (`"tool":"https://getvesta.app"`), whichever fits your schema. It would let a reader see how a proof was made,
and it would credit the tools that feed the registry. Old proofs stay valid without it; `lab.py check` would only need to
accept the key. If you like the idea, we can send the schema and validator change as a PR (a few lines plus a test), or
you can make it. If you would rather not, that is fine too, and we keep publishing as now.

Does either of these work for you? Thanks!
