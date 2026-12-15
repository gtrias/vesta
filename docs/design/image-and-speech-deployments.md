# Image and speech Deployments

Status: built (the endpoint, Cookbook and docs parts); the follow-ups at the end are not.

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
3. **They take the card the way LLM Deployments do: through the Executor, one Deployment at a time** (see Sharing
   cards).
4. **Capability decides the route.** A launch or profile declares `capability` (`image` or `transcribe`); a chat model
   is still told by its Dialect. The endpoint maps `/v1/images/generations` to `image` and
   `/v1/audio/transcriptions` to `transcribe`, resolves the model name with `fleet.Route`, and forwards to the Host that
   runs it ([ADR 0008](../adr/0008-endpoints-forward-to-the-host-that-runs-the-model.md)). Dialects stay for chat only.

## Sharing cards

A Host runs one Deployment ([ADR 0011](../adr/0011-pools-prefer-the-deployment-that-holds-the-card.md)): the Executor
gives the card to one at a time, and a request for another model switches. This design leaves that alone, and an image or
transcription model is one more Deployment. I first wrote that image and speech models would sit next to a chat model
on the card and that Fit would refuse a start that does not fit; the Manager does not work that way, and this section
is corrected.

Owner's decision: plain Deployments first, idle parking later. In practice:

- A request for an image or transcription model stops the model that holds the card (after the requests it serves
  finish: `Acquire` holds a Deployment while it answers) and loads this one. The next chat request switches back. Each
  switch costs a load and the chat Client's prompt cache.
- Nothing is lost to idle image models: they hold the card only while they are the Deployment that holds it.

Follow-up, not built: parking (Berth's park or `cuda-checkpoint`, not the engine's own sleep, ADR 0006) would let a
chat model stay loaded in RAM while the image model runs, so the switch back is a restore, not a load. Running both
models on the card at once is a different change to the Manager's one-Deployment rule and is not proposed here.

## Recipes and proofs

- Engine profiles are the Cookbook's, as for any engine ([ADR 0016](../adr/0016-registry-is-shared-cookbook-is-yours.md)):
  Vesta ships none for `sd.cpp` or `whisper.cpp`. A profile declares `capability` and a `ready` probe (neither engine
  has `/v1/models`); the documentation shows the shape.
- Proofs: the existing gates test chat, so image and transcription recipes are Drafts. Proof gates for them (a fixed
  prompt yields a PNG of the requested size; a fixed clip transcribes within a word-error bound) are a follow-up.
- Exams ([ADR 0017](../adr/0017-exams-decide-pool-membership.md)) apply to chat Roles only.

## Surfaces

- Endpoint: `POST /v1/images/generations` (JSON, forwarded as it is with the model renamed to the served one) and
  `POST /v1/audio/transcriptions` (`multipart/form-data`; the `model` field is renamed and every other part is copied
  unchanged, so the audio is read once under the body limit, 64 MiB by default, not streamed). A model that declares
  another Capability is refused with a 400 naming the right route, before any Deployment starts. Request ids, telemetry
  (API `images` or `transcriptions`; token columns stay empty) and forwarding to a peer work as for chat; the multipart
  Content-Type and boundary reach the peer and the engine as sent.
- Pools: members of one Pool share one Capability, so `vesta cookbook check` refuses a Pool that mixes chat, image,
  transcription and other models.
- Not changed: the CLI, the web UI and the Harness sections (an image or transcription model is not a chat model, so no
  Harness lists it).

## Work breakdown

1. Capability on launches and profiles, per-Capability routes and refusals in the endpoint, the Pool check: built.
2. Docs (reference, FAQ, glossary, README): built.
3. Follow-ups: proof gates for the two Capabilities, idle parking, a Capability column in `vesta ps` and the web UI,
   shipped engine profiles once an engine build is pinned and proven on our cards.
