# Roger Federated on a Vesta Host

Kata issue fhhf. Thijs (Roger Federated) asked what breaks when `roger` wraps an engine Vesta starts. Source read:
[roger-federated](https://github.com/roger-federated/roger-federated) at `main` on 2026-12-15 (7 stars, no `LICENSE` file,
created 2026-06). Experiment run on kelymaster (RTX 5090) on 2026-12-15, with the limits stated below.

## Verdict

**Experiment as an outside unit; do not build native integration yet.** Roger's wrapper fits Berth's stop signals better
than expected, but three things stay open: no licence, a training round that takes a card Vesta thinks is free, and
adapters that change daily, which Vesta's proofs and frozen launches cannot represent.

## What roger does

`roger <runtime command> --port N` moves the runtime to a random loopback port, serves `N` itself as a reverse proxy,
saves every `/v1/chat/completions` exchange as JSON under `~/.roger/messages/<runtime>/`, and has the model grade its own
chats after 5 idle minutes. After the runtime exits, with at least `train_every` (8) graded chats, it trains a QLoRA
REINFORCE++ round on the served model file and uploads a masked update. Once a day it pulls the federation's aggregate and
attaches it as a LoRA adapter (`--lora` for llama-server, `--lora-modules` for vLLM). The public federation trains only
Gemma 4 12B.

## What was run

On kelymaster: `uv tool install .` from a clone (44 s, **5.5 GB** tool env, mostly torch and CUDA wheels; the wrapper
alone needs five light packages, torch is imported only by the training round). `HOME` pointed at a scratch directory so
`~/.roger` never touched the real one. The engine was a stand-in `llama-server` script (health, metrics and chat routes,
logs its argv and signals), **not a real Gemma 4 12B**: no standalone `llama-server` or Gemma 4 12B GGUF is installed on
the Host (Basalt is the engine there), and 84 GB free on `/home` made a fresh download a poor trade for a 40-minute box.
So **no training round, no adapter attach and no real model grading was exercised**; those rows say "read, not run".
Afterwards the tool was uninstalled and the scratch directories removed; the Host has no `roger` and no `~/.roger`.

## What breaks

For Genar to paste to Thijs.

1. **No licence.** The repository has no `LICENSE` file, so it cannot be redistributed or depended on, and Vesta cannot
   ship a `wrapper` field pointing at it. A licence is the first thing needed.
2. **Stop signals work (run).** A SIGTERM to `roger` reaches the runtime in the same instant (the stand-in logged
   signal 15) and roger exits 0. Source: SIGTERM skips self-grading and training, kills the runtime within 6 s, and hands the
   round to a detached process. Our supervisor, Berth, drains for up to 30 s per step, so the 6 s fits. A clean Ctrl-C is
   needed only for in-session grading, which a supervised stop never gives: graded chats come only from the 5-minute idle
   grader, so a chat that ends within 5 minutes of the stop is ungraded and waits for the next run.
3. **The training round takes a card Vesta does not know about (read, not run).** After SIGTERM roger spawns a detached
   process (`~/.roger/train.log`) that waits until `nvidia-smi` shows no compute apps for 60 s, then loads the model with
   transformers and trains. Vesta sees a free card, so a start, game mode or `vesta free` can collide with it. The next
   `roger` launch preempts the round, but Vesta's own startup does not run roger first when a recipe has no wrapper. Vesta
   would have to treat the round as an outside unit (a Yield unit with a Keep), which needs the round's pid.
   `~/.roger/train.lock` exists; it is the only handle.
4. **Adapters break Proven and Frozen.** The attached LoRA changes daily, and roger builds it into
   `~/.roger/federated/` at launch. A Recipe's Proof and a frozen Launch pin weights by hash; a launch whose
   `--lora` changes under it is not that Launch. Native engine profiles and frozen launches take no adapter in Vesta
   today (README, engine profiles), and `vesta publish` refuses a launch with a LoRA adapter. A roger-wrapped recipe
   would have to stay a Draft.
5. **Port relay is transparent for health and metrics (run).** `/health` and `/metrics` through roger returned the
   engine's answers unchanged, so Vesta's readiness probe and `vesta metrics` read through it. Startup is slower: the
   first launch of a day pulls the federation update before the runtime starts, and one launch took longer than 8 s
   before the runtime was running. Vesta's readiness wait is separate from this, but a recipe's start time now includes a
   network call, and offline the launch waits for a connect timeout. [INFERENCE] roger forwards an
   `Authorization` header, so a Vesta `api_key` engine should work; not tested.
6. **Privacy: captures are plaintext.** The chat I sent, including `my email is a@b.com`, was saved verbatim to
   `~/.roger/messages/llama-server/<id>.json` with request and response. The PII filter runs at train time on what
   leaves, not on what is stored. Vesta's own Transcripts and roger's would both hold the chat. Gradient updates go to
   `server.rogerfederated.com` by default (opt out with `"federations": []`); the access log keeps IP and path for 7 days
   (PRIVACY.md). `roger` prints a notice and writes `privacy_ack` on first run.
7. **Footprint.** 5.5 GB of Python and torch on a Host with 84 GB free, and the round needs the full model in VRAM
   during training (QLoRA of a 12B on a 32 GB card, not measured).
8. **Model scope.** The public federation accepts only Gemma 4 12B; for any other recipe roger prints which models it
   accepts and does nothing.

## Fit with Vesta

| Question | Answer |
| --- | --- |
| Berth stop, drain | Fits (item 2). |
| Free the GPU, game mode | Stop works; the later training round is unmanaged (item 3). |
| Endpoint on 7700 and probes | Fits (item 5). |
| Engine profile LoRA pinning | Does not fit; roger's adapter is unpinned and moves daily (item 4). |
| Registry proofs | A roger recipe cannot be proven or published. |
| Licence, privacy | Blocked and plaintext capture (items 1 and 6). |

## Smallest real experiment left

One Recipe on kelymaster: Gemma 4 12B GGUF through a Draft whose native engine command is `roger llama-server -m ... --port
${port}`, with `train_every` set to 1 and `"federations": []`. It needs a standalone `llama-server` and the GGUF, `vesta
free` run first, and watching `nvidia-smi` while the detached round runs. Not done here.

## Cards worth creating

- Ask Thijs for a licence before anything else.
- A `wrapper` field on native engine profiles (a command prefix, kept out of the launch pin) only if the licence lands
  and the round is made visible to Vesta as a Yield unit.
