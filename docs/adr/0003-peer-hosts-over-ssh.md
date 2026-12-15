# Hosts are peers reached over SSH, like herdr

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

Every Host runs its own `llos` server, owns its cards, Executor and telemetry, and keeps working when the others are
unreachable. Hosts reach each other the way herdr does: `llos host add <ssh-target>` registers a Host, and the local `llos`
talks to the remote one through `ssh … llos connect` over that session's stdio; `llos host update` copies the binary and
restarts it there while its Deployments keep running. Any Host's CLI or UI shows every Host (`--on <host>`). Recipes live in
one git repo that every Host clones. There is no central server or shared database.

## Considered options

- A hub with agents: losing the hub loses the view of everything.
- Peers over HTTP on the tailnet with a shared fleet key (Local Studio's way): a new listening port and a new secret to
  manage, where SSH keys and access already exist for every Host.

## Consequences

Only inference endpoints listen on the network; control traffic between Hosts never does.

## As built

The first slice's `llos serve` stops its Deployments on exit: after the endpoint and control API drain, it calls `Down`.
A restart of `llos` therefore leaves nothing running, which contradicts `host update` restarting the binary while its
Deployments keep running. Reconcile this before `host update` is built: either `serve` leaves Deployments up on exit, or
`host update` stops them itself.
