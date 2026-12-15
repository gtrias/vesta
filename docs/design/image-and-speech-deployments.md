# Image and speech Deployments

Status: proposal, for Genar's review. Design only; no code. Closes README roadmap item 4 once approved and built.

## Problem

Vesta runs LLM Deployments: one model in one engine process on one card, started by the Executor, fitted by `fit`,
fronted by the endpoint, measured by telemetry. An image generator or a speech recognizer is the same kind of thing (a
process that holds weights on a card) but speaks a different API, takes different memory, and is used in bursts. Today
the only way to run one is a launch with no recipe behind it (see **Deployment** in CONTEXT.md), which the endpoint does
not route and Fit cannot reason about.

## Decisions

1. **One engine per modality, to start.** Image: `stable-diffusion.cpp`'s server. Speech: `whisper.cpp`'s server
   (speech to text). Both are single-binary C++ engines like Basalt, so they fit the native engine profile path
   ([ADR 0009](../adr/0009-llos-installs-native-engines-from-nix.md)) and weights come through the Store
   ([ADR 0010](../adr/0010-llos-fetches-pinned-weights-into-its-store.md)). Speech is transcription only; text to speech is out of scope. A second image engine
   (ComfyUI, diffusers) is out of scope until these two have shipped; the engine profile is the extension point.
   [INFERENCE] The OpenAI-compatible routes of both servers must be confirmed against the pinned builds before
   implementation; if one lacks them, the profile pins a thin adapter instead.
2. **One model per Deployment** ([ADR 0006](../adr/0006-one-model-per-deployment.md)) applies unchanged. A diffusion
   Deployment is one checkpoint (with its VAE and text encoder as pinned parts of the same recipe); a speech Deployment is
   one Whisper model. No server-side model switching.
3. **They share cards the way LLM Deployments do: through the Executor, with no special case.** A card is held by
   Deployments; image and speech Deployments are Deployments. Fit sums their memory like any recipe's.
4. **Capability decides the route.** Each recipe/launch declares a Capability (`chat`, `embed`, `image`, `transcribe`);
   Pools are already per Capability. The endpoint maps `/v1/images/generations` to `image` and
   `/v1/audio/transcriptions` to `transcribe`, resolves the model name with `fleet.Route`, and forwards to the Host that
   runs it ([ADR 0008](../adr/0008-endpoints-forward-to-the-host-that-runs-the-model.md)). Dialects stay for chat only:
   both engines get `passthrough`.

## Sharing cards

LLM Deployments are long-lived and large; image and speech ones are bursty and mostly idle. Three options:

| Option | Behavior | Verdict |
| --- | --- | --- |
| A. Treat as any Deployment | Holds its memory until stopped; Fit refuses if the card is full | Chosen first: no new mechanism, correct, wasteful |
| B. Park when idle | Executor parks it (Berth park / `cuda-checkpoint`) after an idle period and restores on request | Next step; needs the Executor's park, not the engine's own sleep (ADR 0006) |
| C. Evict LLMs for it | Endpoint stops an LLM to serve an image request | Rejected: surprising, violates "Executor decides what holds a card" |

Ship A, then B. Under B the endpoint's first request to a parked Deployment waits for the restore and the reply carries
the wait in telemetry. Fit's verdict for these recipes states the peak (diffusion activation memory grows with
resolution and batch) as a measured value after the first proof, an estimate before it.

## Recipes and proofs

- Engine profiles `sd-cpp` and `whisper-cpp` (native, pinned by launch digest like Basalt).
- Recipe fields stay the registry's; the Capability and its default request shape (image size and steps; audio format)
  are Vesta extensions in the Cookbook, as adapters already are.
- Proof gates replace the chat ones: the process answers `/health`; one fixed prompt produces a non-empty PNG of the
  requested size (image); one fixed WAV clip transcribes to text within a word-error bound (speech). Measured speed is
  seconds per image at a stated size and steps, and real-time factor. Published only when proven, as for chat recipes.
- Exams ([ADR 0017](../adr/0017-exams-decide-pool-membership.md)) apply to chat Roles only.

## Surfaces

- CLI: `vesta up` / `down` / `ps` / `fit` work unchanged on these recipes. `ps` and the Models view show the Capability.
  No new commands; `docs-site` reference gains only the Capability column and the two endpoint routes.
- Endpoint: two new routes, request ids, telemetry and peer forwarding as for chat. Request bodies pass through
  unmodified (large multipart audio is streamed, not buffered whole).
- Web UI: Models cards show an image or speech badge; no playground in the first cut.
- Telemetry: per request, duration and bytes in and out; tokens do not apply, so those columns are empty.

## Work breakdown (one PR each)

1. Capability on recipes/launches and per-Capability routing in `fleet.Route` and the endpoint (no engines yet; tested
   with a fake engine).
2. `whisper-cpp` profile, proof gates, recipe.
3. `sd-cpp` profile, proof gates, recipe.
4. Idle park (option B).
5. Docs, README roadmap line and "Not built yet" note removed.

## Open decision for Genar: do image and speech Deployments wait for idle parking?

Each GPU card has a fixed amount of memory, and a running Deployment keeps its share until it is stopped. An image or
speech model is used a few times an hour but, once started, would hold its memory the whole time, even when idle.
That memory is then not available to a chat model.

- **Start them as plain Deployments (option A), add idle parking later.** Works at once and needs no new mechanism. The
  cost: while an image or speech model is up, the card has less room for chat models, and Fit refuses a start that
  does not fit. You stop one by hand to get the room back.
- **Build idle parking first (option B).** An idle image or speech model is moved out of the card by itself and brought
  back on its next request, which then waits a few seconds. Cards stay free, but the feature arrives later and needs more
  work first.

Recommendation: option A first, so the feature exists, then option B. On a card with enough spare memory next to its
chat model (check with `vesta fit` on alpaca and vicuna) A is fine as is; only if you expect to run image or speech
models next to a chat model that already fills the card is parking a prerequisite.
