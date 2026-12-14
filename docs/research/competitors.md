# Competitors (2026-12-03)

Projects found while looking for a new name for llamOS (task T-679). For each: what it does, how mature it is, how it
overlaps with llamOS, and what llamOS can learn from it or should state as a difference. Star, fork, commit,
contributor and release figures come from the GitHub API on 2026-12-03 (commit and contributor counts from
`per_page=1` Link-header pagination). Claims about speed or benchmarks are each project's own.

## Summary

| Project | Group | Stars | Commits | Latest release | License | Closest overlap |
|---|---|---|---|---|---|---|
| NVIDIA Personal-AI-Router | Fleet + endpoint | 1,819 | 186 | v1.1.1 (2026-11-30) | Apache-2.0 | LAN fleet, OpenAI + Anthropic endpoint, engine install, per-request routing, no pooling |
| GPUStack | Fleet + endpoint | 6,159 | 4,042 | v2.3.1 (2026-11-11) | Apache-2.0 | GPU cluster manager for teams, engines, benchmarking |
| LLMKube | Fleet + endpoint | 277 | 1,516 | v0.10.19 (2026-11-18) | Apache-2.0 | Mixed NVIDIA + Apple fleet, llama.cpp, policy routing; needs Kubernetes |
| Honeycomb Lab | Fleet + endpoint | 17 | 52 | v1.1.0 (2026-07-12) | MIT | One endpoint over a home fleet, glanceable GPU map |
| Hivenet Router | Fleet + endpoint | 18 | 183 | v0.1.9 (2026-12-02) | Apache-2.0 | Latency-aware router over running engines, wait queues, cloud fallback |
| pooled | Pooling | 682 | 681 | v2.0.0 (2026-10-16) | MIT | Browser WebGPU P2P pool |
| Tightwad | Pooling | 39 | 21 | none | MIT | llama.cpp RPC pool + speculative decoding |
| Llama-RPC-Farm | Pooling | 15 | 78 | release-3.0.5 (2026-12-03) | AGPL-3.0 | Home web UI, llama.cpp RPC, llama-swap switching |
| GEIANT Hive | Pooling | 0 | 24 | v0.5.1 (2026-05-16) | Apache-2.0 | Thin public detail; desktop installer only |
| awesome-pooled-local-llm | Pooling index | 1 | 9 | none | NOASSERTION | Index of pooling approaches |
| Hob | Local app | 647 | 208 | v0.2.6 (2026-10-30) | MIT | Picks a model that fits one machine |
| HiveBear | Local app | 5 | 123 | v0.1.13 (2026-11-03) | MIT | Hardware profile + fit, plus a pooling mesh |
| Majordomo gateway | Gateway | 0 | 14 | none | MIT | Per-client keys, per-request ledger, model aliases; cloud only |
| hearth-project/hearth | Gateway | n/a | n/a | n/a | n/a | Repo not found (404); see section |
| Olares | Also seen | 5,405 | 4,106 | 1.12.9-20261203 | AGPL-3.0 | Personal cloud OS with a model console |
| paddock | Also seen | 170 | 121 | v0.1.22 (2026-11-26) | NOASSERTION | Inference engine with OpenAI + Anthropic APIs |
| hearth (NixOS) | Also seen | 2 | 224 | v1.7.0 (2026-09-29) | MIT | NixOS local LLMs + agent sandbox, per-run audit |
| Sous | Also seen | 4 | 143 | none | MIT | Routes Claude Code subagents to a local model |

GEIANT Hive figures are for GNS-Foundation/hive-desktop, the only repo found with source; that it is the same product
as hive.geiant.com is not confirmed.

## Takeaways for llamOS

What no project here does together: start and switch models on demand per Host, give the GPU back to a game and bring
the model back, install engines and pinned weights from Nix, answer "fits here" from measured data, and write the
config for coding-agent harnesses. Routers (PAIR, Hivenet, Honeycomb, Majordomo) send requests to engines that are
already running; cluster managers (GPUStack, LLMKube) need a team-scale cluster or Kubernetes; pooling projects split
one model across machines, which llamOS does not.

Closest competitor: NVIDIA Personal-AI-Router. It has the same shape (LAN fleet, OpenAI and Anthropic endpoint,
engine install, per-request routing) and states the same non-goal (no pooling, no sharding), with NVIDIA behind it.

Statements for the README:

- "llamOS does not split a model across machines. Each model runs whole on one Host, and the endpoint forwards each
  request to the Host that runs it." (Contrast with Tightwad, pooled, Llama-RPC-Farm, HiveBear, exo.)
- "Routers send requests to engines that are already up; llamOS also decides when a model starts, switches, or yields
  the GPU to a game." (Contrast with PAIR, Hivenet Router, Honeycomb Lab.)
- "One binary per Host, no cluster or Kubernetes." (Contrast with GPUStack, LLMKube.)

Ideas worth borrowing:

- Latency-aware Host choice (smoothed RTT, queue depth) and a per-model wait queue before fallback, from Hivenet
  Router, for `auto` routing and the switch queue.
- Policy-tagged routing that keeps sensitive requests on local Hosts and fails closed, from LLMKube's ModelRouter.
- A trace id and span path per request to show which agent step spent which tokens and seconds, from Majordomo.
- A per-card `unvalidated` label for recipes nobody has proven, from paddock; it fits the Registry's lab proofs.
- Turning measured telemetry into recommended settings per card, like GPUStack's Auto Tune.
- A comparison table and a "what llamOS is not" section, from HiveBear and awesome-pooled-local-llm.
- Multi-vendor GPU detection (AMD, Apple, others) from gpustack/runtime, if llamOS adds non-NVIDIA Hosts.

## Direct competitors: home GPU fleet + one endpoint

### Honeycomb Lab (joeynyc/honeycomb-lab)
- **What it does:** A hub-based control plane for a personal GPU fleet: a stdlib-only Python OpenAI-compatible gateway (port 4000, `cheap` and `any` aliases with failover) plus a native macOS Swift 6 app and a self-served web dashboard (usable from iPad/phone over Tailscale). Nodes are drawn as hexes on a map that lights up with traffic; the app can PING nodes, SERVE/STOP an inference container over SSH, and run an external DOCTOR tool. Backends are declared in `fleet.json` and gateway config; it routes to vLLM boxes and LM Studio endpoints. It is an orchestrator around existing engines, not an engine installer.
- **Maturity:** 17 stars, 3 forks, 52 commits, 1 contributor, created 2026-07-11, last push 2026-11-23, latest release v1.1.0 (2026-07-12), MIT license. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Closest in spirit: one OpenAI-compatible endpoint over a home fleet, a visual "is my GPU busy" view, remote control over Tailscale, and a mobile-friendly dashboard. Divergences: Honeycomb has no engine installation from Nix or pinned weights, no Recipes/Registry, no `llos fit`, no game-aware GPU release, no on-demand model switching (it routes to already-running backends), no harness config writers, and it is Mac-hosted rather than a per-Host Go binary. Its hub is a Mac app, llamOS's is a Go server per Host.
- **Learn / state as difference:** The hex-map "traffic lights up" telemetry is a glanceable pattern worth copying for llamOS's web UI. Its `fleet.json` single-file source of truth is a clean model for the Fleet definition. Difference to state: "llamOS starts and switches models on demand and installs the engines; Honeycomb routes to backends you already run."
- **Sources:** https://github.com/joeynyc/honeycomb-lab ; README (fetched 2026-12-03)

### NVIDIA Personal AI Router, PAIR (NVIDIA/Personal-AI-Router)
- **What it does:** A Go router (app for Windows, Linux, macOS) that discovers paired computers on the same LAN and presents local proxy endpoints for Ollama-compatible, OpenAI-compatible and Anthropic Messages API requests. It installs and manages engines (Ollama, LM Studio, llama.cpp, vLLM) from its UI, and routes each independent request to one node by engine availability, model availability and current workload. Live GPU and memory per node are shown in an Overview.
- **Maturity:** 1,819 stars, 318 forks, 186 commits, 27 contributors, created 2026-07-02, last push 2026-12-02, latest release v1.1.1 (2026-11-30), Apache-2.0. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Strongest direct overlap: home-fleet pairing on LAN, multi-protocol endpoint (OpenAI + Anthropic), engine install, per-request routing and live per-node GPU view. It explicitly states the same non-goal as llamOS: it does not pool GPU memory or shard a model across machines, and an in-flight request is not split. Divergences: PAIR routes to already-loaded engines and is not framed around a GPU game-release/return cycle, Nix-pinned installs, Recipes or `llos fit`; no coding-harness config writer is evident in the README. It is a desktop app, not a CLI-first Go binary per Host.
- **Learn / state as difference:** Its README wording "routes each independent request to one node. It does not pool GPU memory..." is the exact non-goal statement llamOS should keep in its README. Learn its "PAIR running on a machine does not mean an engine will" caveat: separate "the control plane works" from "this model fits this card" (which is what `llos fit` should answer). Difference sentence: "PAIR routes requests to engines that are already up; llamOS also decides when a model starts, switches, or yields the GPU to a game."
- **Sources:** https://github.com/NVIDIA/Personal-AI-Router ; README (fetched 2026-12-03)

### GPUStack (gpustack/gpustack) and GPUStack Runtime (gpustack/runtime)
- **Relationship:** Runtime is a library underneath the main project. gpustack's pyproject pins `gpustack-runtime==0.2.9.post2`, so Runtime does GPU detection and container/workload management (Docker, Kubernetes, Podman) and GPUStack is the cluster manager, UI and scheduler on top.
- **What it does:** GPUStack is an open-source GPU cluster manager (Python) for model serving and on-demand SSH-accessible GPU instances. It manages on-premise servers, Kubernetes and cloud GPUs, configures pluggable engines (vLLM, SGLang, TensorRT-LLM, custom), offers tuned low-latency/high-throughput modes, prefill/decode disaggregation, shared KV cache, speculative decoding and built-in benchmarking (Auto Tune). Runtime is a pip package (`gpustack-runtime`) that unifies detection across NVIDIA, AMD, Ascend, Cambricon, Hygon, Iluvatar, MetaX, Moore Threads and T-Head GPUs and manages workloads on Docker, Kubernetes and experimental Podman.
- **Maturity (gpustack):** 6,159 stars, 776 forks, 4,042 commits, 86 contributors, created 2024-05-11, last push 2026-12-03, latest release v2.3.1 (2026-11-11), Apache-2.0. (GitHub API, 2026-12-03)
- **Maturity (runtime):** 17 stars, 31 forks, 393 commits, 13 contributors, created 2025-09-08, last push 2026-11-25, latest release v0.2.9.post2 (2026-11-25), Apache-2.0. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Shares fleet management, GPU detection, engine configuration and an endpoint, and it is the most feature-rich project here. Divergences: GPUStack targets multi-cluster, Kubernetes and cloud GPU clusters, with SSH GPU rental and disaggregated serving. llamOS targets a personal home fleet with a single Go binary, no cluster or Kubernetes, game-aware GPU yielding, and a Recipes/Registry model. Its scale (prefill/decode split, KV-cache pooling across nodes) is beyond llamOS's non-goals, and some of it is GPU pooling-adjacent.
- **Learn / state as difference:** Runtime's multi-vendor GPU detection table is a reference for `llos` hardware probing beyond NVIDIA. Its Auto Tune benchmarking is an idea for turning llamOS telemetry into recommended settings per card. Difference sentence: "GPUStack manages GPU clusters for teams; llamOS manages your own few GPU boxes at home and gives the GPU back to your games."
- **Sources:** https://github.com/gpustack/gpustack ; https://github.com/gpustack/runtime ; https://github.com/gpustack/gpustack/blob/main/pyproject.toml ; READMEs (fetched 2026-12-03)

### LLMKube (defilantech/LLMKube)
- **What it does:** A Go Kubernetes operator that deploys LLMs from CRDs (`Model`, `InferenceService`, `ModelRouter`) and handles downloads, caching, GPU scheduling, health checks, scaling and an OpenAI-compatible endpoint. Runtimes are llama.cpp, vLLM, TGI and mlx-server. A Metal Agent runs `llama-server`, `mlx-server` and `vllm-swift` as native macOS processes so Apple Silicon keeps Metal access; NVIDIA, AMD (Vulkan), Intel and Apple hosts sit under one operator. ModelRouter does fail-closed policy routing between local models and Anthropic/OpenAI/LiteLLM, with PII/PHI routing by header.
- **Maturity:** 277 stars, 48 forks, 1,516 commits, 29 contributors, created 2025-11-12, last push 2026-12-01, latest release v0.10.19 (2026-11-18), Apache-2.0. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Shares the mixed-hardware fleet goal (NVIDIA plus Apple Silicon), native macOS Metal runs without containers, llama.cpp as a core runtime, an OpenAI-compatible endpoint, and local-first routing with external fallback (the `auto`-style routing llamOS plans). Divergences: it requires Kubernetes and is for platform/AI-ops teams, pre-1.0 `v1alpha1` CRDs. llamOS is a single binary with no cluster. LLMKube's description also advertises multi-GPU sharding; llamOS does not split one model across machines.
- **Learn / state as difference:** The Metal Agent design (native processes on macOS, not containers) is a precise, citable argument for llamOS's laptop Host. The policy-tagged routing that keeps sensitive requests on local tiers and fails closed is a pattern for llamOS's `auto` routing. Difference sentence: "LLMKube is a Kubernetes operator for platform teams; llamOS is one binary for a personal fleet, no cluster required."
- **Sources:** https://github.com/defilantech/LLMKube ; README (fetched 2026-12-03)

### Hivenet Router (HivenetOSS/hivenet_router)
- **What it is:** Not previously read; the GitHub repo has no description field. Per its README it is a Go, Apache-2.0 router that gives a single OpenAI-compatible API in front of self-hosted inference agents (vLLM, Ollama, SGLang, llama.cpp, Infinity). A central router tracks each agent's health, load and latency (RFC 6298 smoothed RTT, queue depth, KV cache, GPU usage) and forwards each request to the best backend. It has YAML routing policies, per-model wait queues, ordered fallback chains with optional OpenAI/Anthropic failover, Prometheus metrics and Grafana dashboards, and separate router and agent binaries. It is explicitly not an inference engine and is in alpha.
- **Maturity:** 18 stars, 3 forks, 183 commits, 7 contributors, created 2026-08-05, last push 2026-12-03, latest release v0.1.9 (2026-12-02), Apache-2.0. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Overlaps on the central OpenAI-compatible endpoint, per-backend health and latency routing, and optional cloud fallback (llamOS's `auto` pseudo-model). Divergences: it does not start, stop or switch models, install engines, handle GPU-yield for games, provide telemetry in SQLite, fit-checking, or harness config. It is a router over engines someone else runs, with a router/agent split rather than one `llos` binary per Host.
- **Learn / state as difference:** Its latency-aware selection (EWMA/RFC 6298 over backend RTT) and per-model wait queue absorbing bursts before fallback are concrete designs for llamOS's switch queue. Difference sentence: "Hivenet Router routes across engines that are already running; llamOS starts the right model on the right Host and keeps the GPU for your games."
- **Sources:** https://github.com/HivenetOSS/hivenet_router ; README (fetched 2026-12-03)

## GPU pooling: one model split across machines

### Tightwad (tightwad.dev/pool)

- **What it does:** Pools mixed-vendor GPUs (CUDA, ROCm, Metal, CPU-only) across machines into one OpenAI-compatible endpoint, built on llama.cpp RPC. A coordinator mmaps the full GGUF and distributes layers/tensors to `rpc-server` workers. A "Combined Mode" adds speculative decoding: a small draft model on a cheap box proposes 32 tokens, and the pool verifies them in one batch. Reports 1.86x on Llama 3.3 70B across 4 consumer GPUs over WiFi (self-reported, their README/site). Requires the coordinator to hold the full model in system RAM. Draft and target must share a model family.
- **Maturity:** 39 stars, 5 forks, 21 commits, 1 contributor, created 2026-04-10, last push 2026-07-02, no releases, MIT (GitHub API, 2026-12-03). Repo found at github.com/youngharold/tightwad, linked from tightwad.dev; the site is the only source for the pool page.
- **Overlap with llamOS:** Same underlying tech (llama.cpp RPC) and same goal of one OpenAI-compatible endpoint over home hardware. Both are fully local with $0 cloud. Divergence: Tightwad splits one model across machines (the thing llamOS explicitly does not do). llamOS instead assigns one model per Deployment to one Host, with on-demand switching, game-aware GPU release, Fleet-wide key-per-Client routing, and telemetry. Tightwad has no fleet/telemetry/recipe surface evident from the page.
- **Learn / state as difference:** Their honest caveats (coordinator RAM = full model size; 2–3 tok/s over WiFi for pure RPC) are a good model for llamOS docs. Suggested README line: "llamOS does not split a model across machines. Each model runs whole on one Host, which keeps latency at local-GPU speed and lets the fleet serve many models at once."
- **Sources:** https://tightwad.dev/pool/ · https://github.com/youngharold/tightwad · https://api.github.com/repos/youngharold/tightwad

### pooled (Nehanth/pooled)

- **What it does:** Peer-to-peer LLM inference in the browser. Devices join over WebRTC and run open models in a tab via WebGPU, so there is no install. Targets chat and coding agents. Shares the pool across any device that opens the page, phone or desktop.
- **Maturity:** 682 stars, 99 forks, 681 commits, 5 contributors, created 2026-09-01, last push 2026-11-03, latest release v2.0.0 (2026-10-16), MIT (GitHub API, 2026-12-03).
- **Overlap with llamOS:** Both target "run big models on hardware you own" and both expose an endpoint to coding agents. Divergence: pooled is browser WebGPU P2P, so it pools the model across peers, and it has no native engines, no Host daemon, no GPU-game handoff, no VRAM telemetry. llamOS runs native llama.cpp/etc. on each Host and does not pool.
- **Learn / state as difference:** Its zero-install join flow is a UX reference (QR/URL to add a device). llamOS already pairs by QR, so state: "Adding a machine is pairing, not sharing a model: llamOS never moves weights between Hosts at inference time."
- **Sources:** https://github.com/Nehanth/pooled · https://api.github.com/repos/Nehanth/pooled/releases

### Llama-RPC-Farm (dakotacookson/Llama-RPC-Farm)

- **What it does:** Web UI that pools home machines into one llama.cpp RPC cluster for multi-machine GPU pooling, and also serves multiple models on demand through llama-swap. It therefore covers both halves that llamOS covers for model switching, but its pooling is via llama.cpp RPC rather than per-Host routing.
- **Maturity:** 15 stars, 2 forks, 78 commits, 1 contributor, created 2026-10-31, last push 2026-12-03, latest release release-3.0.5 (2026-12-03), 18 releases total, AGPL-3.0 (GitHub API, 2026-12-03).
- **Overlap with llamOS:** Closest overlap in intent: home-fleet web UI, llama-swap-style on-demand model switching, llama.cpp as engine. Divergence: it pools one model across machines (RPC), which llamOS does not. It has no evident OpenAI/Anthropic endpoint per Client, no key model, no Recipes/Registry, no `llos fit`, no game-aware GPU release, and no SQLite telemetry. Its AGPL license is a point to note for any code reuse.
- **Learn / state as difference:** The llama-swap multi-model web UI validates the "one model per Deployment, switch on demand" design. State: "llamOS keeps each model whole on one Host and switches Deployments on demand; it does not build a GPU cluster."
- **Sources:** https://github.com/dakotacookson/Llama-RPC-Farm · https://api.github.com/repos/dakotacookson/Llama-RPC-Farm/releases

### GEIANT Hive (hive.geiant.com)

- **What it does:** Marketed as "enterprise AI inference powered by your existing hardware", no GPU rental, no cloud dependency, jurisdictional data control. The site copy is thin (meta description only, no architecture details on the landing page). The repos found are GNS-Foundation/hive-desktop (Tauri 2.x desktop onboarding installer) and GNS-Foundation/hai-mcp (an MCP server to connect Claude/Cursor to the "GNS Protocol" with geospatial inference and @handle identity). The "hai-mcp" repo has zero commits (HTTP 409, "Git Repository is empty"), so its npm package is not verifiable from source.
- **Maturity:** hive-desktop: 0 stars, 0 forks, 24 commits, 1 contributor, created 2026-05-11, last push 2026-08-31, latest release v0.5.1 (2026-05-16), Apache-2.0. hai-mcp: 0 stars, 0 forks, 0 commits (empty repo), created 2026-04-01, no license (GitHub API, 2026-12-03).
- **Overlap with llamOS:** Overlaps on "use hardware you own instead of cloud" and on exposing inference to agent clients via MCP. Divergence: Hive's pitch is a geo/identity-routed swarm across many nodes, not a single-owner fleet on the owner's own Hosts. It is not verifiably pooling one model (the site does not say). llamOS has no MCP surface and no geospatial routing.
- **Learn / state as difference:** Low priority. If anything, note that Hive frames the "no cloud dependency, your jurisdiction" argument, which llamOS could state explicitly in its README, since its Fleet runs at home. The hai-mcp repo shows the MCP-client pattern is in demand; llamOS's OpenAI-compatible endpoint already reaches MCP-capable clients via their adapters.
- **Sources:** https://hive.geiant.com/ · https://github.com/GNS-Foundation/hive-desktop · https://github.com/GNS-Foundation/hai-mcp

### awesome-pooled-local-llm (charetterat/awesome-pooled-local-llm)

- **What it does:** A curated, source-linked index of ways to run one LLM across devices you own: Mac+iPhone, two-PC splits, LAN clusters, browser P2P. It is a list, not a runtime. It adds gotchas from issue threads, and it has a scripted URL/keyword verifier (scripts/verify_sources.py). Its data lives in data/entries.json and README is generated.
- **Maturity:** 1 star, 0 forks, 9 commits, created 2026-10-07, last push 2026-11-05, no releases, license reported as "Other"/NOASSERTION by GitHub. Its README claims a star snapshot of 2026-11-05 (GitHub API, 2026-12-03).
- **Overlap with llamOS:** Its list covers the pooling side (the same category llamOS is explicitly outside of), so it is useful for positioning. It does not cover fleet/endpoint/router products; those are only single-owner alternatives in its "No second device?" section.
- **Learn / state as difference:** The index's "Corrections" table (e.g. "more devices is always better" is false) is a good model for a "What llamOS is not" section. Suggested statement: "llamOS is not a GPU pool. A pool can be slower than the right single machine; llamOS picks the right Host for each model."
- **Sources:** https://github.com/charetterat/awesome-pooled-local-llm

#### Also in the index

The index's README and `data/entries.json` (12 KB, checked) do not mention Honeycomb Lab, NVIDIA Personal-AI-Router, GPUStack, LLMKube, Hivenet router, Hob, HiveBear, Majordomo, hearth, Olares, paddock, or Sous. None are listed, so none are added here. Notable pooling/fleet projects it does list that are not among the assigned projects:

- [Backburner](https://github.com/StayLameBro/backburner): Mac + iPhone over USB-C pipelined split, 1153 stars (index snapshot).
- [exo](https://github.com/exo-explore/exo): distributed frontier models across Apple-silicon/GPU/phone devices, 48153 stars (index snapshot).
- [llamacpp-distributed-inference](https://github.com/ADT109119/llamacpp-distributed-inference): GUI wrapper for llama.cpp RPC across a LAN, 95 stars (index snapshot).
- [DRIFT](https://github.com/TaewoooPark/DRIFT): Mac MPS + Windows CUDA split, 26 stars (index snapshot).
- [dsv41-flash-offload](https://github.com/0xSero/dsv41-flash-offload): single-3090 RAM+SSD tiering, 155 stars (index snapshot).
- [moe-l2](https://github.com/yalun753/moe-l2): single 8 GB GPU expert offload, 146 stars (index snapshot).

## Easy local AI apps

### Hob (FrigadeHQ/hob)
- **What it does:** Desktop app (Mac, Windows, Linux AppImage) that runs open-weight models (Gemma, gpt-oss, Qwen) on the user's own computer. It picks the best model that fits the machine and handles setup itself. Beyond chat it reads and edits user-shared folders, looks at images, runs code in a sandbox, fills PDFs and draws charts, and can connect email, calendar and app connectors. Written in TypeScript, MIT, from Frigade and backed by Y Combinator. It has no telemetry and no account, and can be set to fully offline web access.
- **Maturity:** 647 stars, 54 forks, 208 commits, 3 contributors, created 2026-10-14, last push 2026-10-30, latest release v0.2.6 (2026-10-30), MIT. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Same target user (single owner, one machine, local models, private, offline) and the same "auto-pick the model that fits the hardware" idea that `llos fit` answers. Hob is an end-user chat and document app. llamOS is a control plane: it serves an OpenAI and Anthropic compatible endpoint to a whole fleet, switches models on Hosts, frees the GPU for games, and writes configs for coding-agent harnesses. Hob has no multi-machine or API-server role.
- **Learn / state as difference:** Borrow the "hardware tier to recommended model" onboarding copy for `llos fit`, with a concrete RAM and disk table per tier (Hob gives 8 GB minimum, 16 GB everyday, 32 GB+ best, and 10 to 25 GB disk). Suggested README line: "llamOS is the control plane for your local models across every machine you own, not a chat app for one of them."
- **Sources:** https://www.hob.chat/ ; https://github.com/FrigadeHQ/hob ; GitHub API (2026-12-03)

### HiveBear (BeckhamLabsLLC/HiveBear)
- **What it does:** Rust app and CLI (`hivebear profile`, `hivebear run`) with a native GUI and browser playground. It profiles the hardware, recommends a model that fits, and runs it with llama.cpp and Candle, using GPU backends (CUDA, Metal, Vulkan, WebGPU). It also has a peer-to-peer "hive" mesh over QUIC that splits one model's layers across several machines via pipeline parallelism, and it exposes an OpenAI-compatible API. Community benchmarks are shared opt-in. The landing page says the mesh is in early days. No separate `hivebear` repo was found; the code lives at BeckhamLabsLLC/HiveBear. The name-only `hivebear.com` search also hit forks at kuromi04/HiveBear (1 star).
- **Maturity:** 5 stars, 3 forks, 123 commits, 1 contributor, created 2026-03-29, last push 2026-11-03, latest release v0.1.13 (2026-11-03), MIT. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Hardware profiling and model fit (`llos fit`), OpenAI-compatible endpoint, multi-engine (llama.cpp), and multi-device use. It diverges on purpose. HiveBear pools compute across machines by splitting one model over the network, which llamOS explicitly does not do (no GPU pooling or RPC). llamOS keeps each model on one Host and routes requests to the Host that runs it.
- **Learn / state as difference:** The landing page's comparison table (against Ollama, LM Studio and Jan) is a reusable format for llamOS's README. State it as: "llamOS does not split a model across machines. Each model runs whole on one GPU Host, and the fleet routes to it." This is the explicit contrast to HiveBear's pipeline-parallel hive.
- **Sources:** https://hivebear.com/ ; https://github.com/BeckhamLabsLLC/HiveBear ; GitHub API (2026-12-03)

## Gateways and control planes

### Majordomo gateway (go-majordomo/majordomo-gateway)
- **What it does:** Self-hosted LLM gateway in Go. Apps send requests to it with an `X-Majordomo-Key` and the gateway forwards them to OpenAI, Anthropic, Gemini, Bedrock and OpenAI-compatible providers, relaying the caller's own provider key. It prices every request and logs it to the operator's Postgres, and groups agent calls into per-run cost waterfalls by trace id and span path. The interface is a CLI (`gateway-cli`) and an MCP server, with no web UI. Opt-in provider routing sends a virtual slug to the cheapest healthy provider, using an AES-256-GCM encrypted key store. The model catalog lives in `model_catalog.json`, and `model_aliases.json` maps provider-returned model names (for example dated `gpt-5-…-2025-08-07`) to canonical names. Ships a Dockerfile, docker-compose and k8s manifests.
- **Maturity:** 0 stars, 2 forks, 14 commits, 2 contributors, created 2026-08-06, last push 2026-11-19, no releases, MIT. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Both are a single OpenAI-compatible endpoint that sits in front of model backends, uses per-client keys, and records per-request telemetry (tokens, latency, model) in a database. Its `model_aliases.json` and `model_catalog.json` pattern matches llamOS's need to map names across backends. It diverges in three ways. Majordomo is a cloud-provider cost ledger (it bills and prices API calls) and does not manage local processes, GPUs or model lifecycle. It has no fleet, no Host start or stop, and no game-aware GPU freeing. It has no Anthropic dialect translation beyond passthrough. llamOS is local-first and runs the engines.
- **Learn / state as difference:** Copy the per-run cost waterfall idea: stamp requests with a trace id and span path so `llos` can show which agent step drove which tokens and seconds (first-token and speed are already in SQLite). Use the alias file as the template for an explicit name-mapping file for Recipes. README sentence: "Unlike cloud gateways that price API calls, llamOS runs the models itself: it starts them on your Hosts, frees the GPU for your games, and measures speed and first token on your own hardware."
- **Sources:** https://github.com/go-majordomo/majordomo-gateway ; https://docs.gomajordomo.com/introduction.md ; GitHub API (2026-12-03)

### hearth-project/hearth (K8s scale-to-zero LLM serving): repository not found
- **What it does:** The URL https://github.com/hearth-project/hearth returns 404 (checked by API and by HTTP), and the org has no such repo. The `hearth-project` org lists `hearth-cli`, a Go program (Apache-2.0) called "a portable workspace for coding agents". It syncs skills and credentials across machines for Codex, Claude Code, AGY and Comate, with a remote control plane (`hearth mcp`, `hearth exec`, `hearth cp`, `hearth forward`), SSH relay, GPU and CPU heartbeats, and end-to-end encrypted secrets. It is not LLM serving and has no Kubernetes scale-to-zero. No repo matching the K8s scale-to-zero description was found by search.
- **Maturity (hearth-cli, the closest repo):** 1 star, 1 fork, 276 commits, 2 contributors, created 2026-10-28, last push 2026-12-03, latest release v0.1.8 (2026-11-25), Apache-2.0. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Low. Both give a multi-machine view and GPU heartbeats and support remote execution on home or team machines. hearth-cli manages agent skills and remote shells. llamOS manages model serving.
- **Learn / state as difference:** Heartbeat of GPU VRAM and utilization per machine matches llamOS's glanceable VRAM panel. State the difference: "llamOS serves models, not agent skills or remote shells." Verify the intended K8s project with the user before citing it anywhere else.
- **Sources:** https://github.com/hearth-project/hearth (404) ; https://github.com/hearth-project/hearth-cli ; GitHub API (2026-12-03)

## Also seen

### Olares (beclab/Olares)
- **What it does:** Open-source personal cloud OS, based on Kubernetes, built to run AI agents and LLMs on the user's own hardware. It ships an app market with one-click local AI apps, a Model Console for local LLMs, GPU pooling and time or memory slicing across nodes, file and storage management, a private VPN and reverse proxy, and a built-in assistant (Lares) and OpenClaw agent. Written in Go, AGPL-3.0. The repo is a monorepo (apps, cli, daemon, platform, infrastructure).
- **Maturity:** 5,405 stars, 342 forks, 4,106 commits, 38 contributors, created 2024-04-29, last push 2026-12-03, latest release 1.12.9-20261203 (2026-12-03), AGPL-3.0. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Same mission (self-hosted AI on owned hardware, local LLMs, GPU sharing, one place to manage). It is a whole OS and app platform, far broader than llamOS's single binary. Olares does pool GPUs across nodes; llamOS does not split a model across machines.
- **Learn / state as difference:** Its "Model Console" and one-click model install are the closest analogue to llamOS's Registry and Recipes. State: "llamOS is one binary for the model layer, not a personal cloud OS. It does not pool GPUs across machines."
- **Sources:** https://github.com/beclab/Olares ; GitHub API (2026-12-03)

### hearth (NixOS) (EricFinland/hearth)
- **What it does:** A reproducible NixOS system (flake) for running local LLMs and sandboxed agents. Agents run as ephemeral systemd processes with nftables egress rules per run, a daily token budget breaker with Telegram and ntfy alerts, a per-run SQLite audit with a replay and run-diff browser, and a boot dashboard. Python, MIT. The docs site is https://ericfinland.github.io/hearth/. Its own name collides with the other hearth above.
- **Maturity:** 2 stars, 0 forks, 224 commits, 1 contributor, created 2026-06-20, last push 2026-11-04, latest release v1.7.0 (2026-09-29), MIT. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Local LLM hosting on owned hardware, per-run audit and token and cost telemetry, and glanceable model status. It diverges by being an OS (NixOS) and a security sandbox for agents, not a fleet control plane for a model server.
- **Learn / state as difference:** The per-run audit and replay view could inspire an `llos` request-replay screen. Its daily budget breaker is an idea llamOS could borrow for Client keys. State: "llamOS is a model control plane for many machines, not an OS or agent sandbox."
- **Sources:** https://ericfinland.github.io/hearth/ ; https://github.com/EricFinland/hearth ; GitHub API (2026-12-03)

### paddock (truespar/paddock)
- **What it does:** Native Rust inference server for NVIDIA GPUs and Apple Silicon. It has its own scheduler, paged KV cache, and CUDA and Metal kernels (not a llama.cpp wrapper). It serves OpenAI- and Anthropic-compatible APIs over GGUF, safetensors and MLX, with a built-in web Studio and a native Swift macOS app. It has a two-binary split: `paddock-runner` runs models and `paddock` is the manager. Released as CLI pkg and DMG for macOS (pre-release).
- **Maturity:** 170 stars, 28 forks, 121 commits, 6 contributors, created 2026-09-03, last push 2026-11-26, latest release v0.1.22 (2026-11-26), license reported as NOASSERTION by GitHub (the README does not state a license in the portion read). (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Same hardware (RTX 5090, Apple Silicon), both expose OpenAI and Anthropic APIs, and both have a manager with a UI. It is the inference engine itself, which llamOS installs and drives (llama.cpp etc.). It has no fleet routing, no Host switching, no game-aware GPU release.
- **Learn / state as difference:** Its runner and manager split and its Anthropic dialect support confirm llamOS's approach. A concrete point: report measured per-card support status and an `UNVALIDATED` label (as paddock does for untested GPUs) in the Registry, to match llamOS's "lab-proven recipes per card". State: "llamOS drives engines you already trust (llama.cpp and others) and adds the fleet layer; it does not replace the engine."
- **Sources:** https://github.com/truespar/paddock ; GitHub API (2026-12-03)

### Sous (krcm0209/sous)
- **What it does:** Local Python daemon for Apple silicon, sitting between Claude Code and Anthropic. Main-loop requests are forwarded untouched to Anthropic. Subagent turns are answered by a local MLX model (Qwen by default, about 16 GB). It keeps a cached prefix of the subagent tool definitions to cut time to first token, and has `sous tune` to benchmark models on the user's Mac. It proxies only sessions started with `sous claude`. MIT.
- **Maturity:** 4 stars, 1 fork, 143 commits, 2 contributors, created 2026-08-15, last push 2026-11-28, no releases, MIT. (GitHub API, 2026-12-03)
- **Overlap with llamOS:** Both write and route to a local model for a coding-agent harness, and both tune to the hardware. It targets Claude Code only and works as a proxy, not as a model fleet. llamOS writes the harness config for omp, Claude Code, OpenCode, Codex and Pi.
- **Learn / state as difference:** Its prefix-cache note (time to first token dropped from 170 s to 16 s for repeated subagent prefixes) is a benchmark style worth copying for llamOS's first-token telemetry. State: "llamOS writes the harness config and routes by model. It does not proxy one harness only."
- **Sources:** https://github.com/krcm0209/sous ; GitHub API (2026-12-03)

#### Not verified
- Hob's and HiveBear's benchmark claims are marketing copy from their sites, not measured here.
- No public URL for a Kubernetes scale-to-zero LLM project named hearth was found (see the hearth-project section).
