# One model per Deployment; engines' own model routers stay off

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

A Deployment is one model in one engine process. Engines that can hold several models and swap or sleep them on their own
(Basalt's `models[]` with `idle-unload`/`idle-sleep`, llama.cpp's router mode, ninfer-knoopx's `ModelRouter`) run with one
model and those features off, because the Executor is the only thing that decides what holds a card, and telemetry per
recipe is only true when a Deployment is one model. Freeing a card while keeping weights in RAM is the Executor's park
(Berth's `cuda-checkpoint` or its park protocol), not each engine's sleep.

## Consequences

Basalt's `idle-sleep` is unused under llamOS until Basalt speaks Berth's park protocol or `cuda-checkpoint` parks it.
