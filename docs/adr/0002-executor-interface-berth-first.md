# Per-Host GPU arbitration is delegated to an Executor, Berth first

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

llamOS does not start engines or arbitrate cards itself. Each Host runs an Executor that does: starting and stopping
Deployments, handing a card from one to another, parking weights in RAM, and giving the cards up when a game starts.
llamOS owns the recipes, proofs, multi-Host view, telemetry store and UI, and talks to the Executor only through its own
interface, so the Executor can be replaced. The first implementation drives [Berth](https://github.com/T-Crypt/berth),
which already handles leases, game drains, RAM parking and stray VRAM holders; llamOS keeps its own copy of the telemetry
rather than relying on Berth's history.

## Considered options

- Build the per-Host part ourselves: most of the work, already done well by Berth.
- llama-swap as the per-Host part: it only knows the processes it starts, nothing about games or other VRAM holders.

## Consequences

Berth is alpha (v0.6) with one maintainer; the interface is what keeps that risk contained, so nothing outside the Berth
implementation may depend on Berth's configuration or API.

For the same reason the inference endpoint belongs to `llos`, not to the Executor: each Host's `llos` serves the
OpenAI- and Anthropic-compatible API for its own Deployments, asks the Executor to bring the requested one up, and proxies
to it. Clients never see Berth. Forwarding a request to another Host is left out for now.

`llos` installs and updates Berth itself: each `llos` release pins one Berth version, which `llos host add` and `llos host
update` install as a user service, and `llos` writes `berth.toml`. Native engines are not installed by `llos`; their
binaries are built by us, and a native engine profile records the binary's hash in its launch digest, so a changed binary
is flagged as no longer covered by earlier proofs and telemetry.

Sharing a card ([0021](0021-groups-let-deployments-share-a-card.md)): a start may carry the card memory it needs, which the
Executor holds it to (Berth's `--needs-mib`); without one a start takes the whole card as before.
