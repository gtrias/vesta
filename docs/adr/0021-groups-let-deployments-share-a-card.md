# Groups let Deployments share a card, only when the Cookbook says so

Status: accepted

A Host runs one Deployment at a time and every start drains the others ([0002](0002-executor-interface-berth-first.md),
[0011](0011-pools-prefer-the-deployment-that-holds-the-card.md)). Several small models fit one card together, and a Pool
whose members stay loaded together never pays a switch. Decided:

- **A Group is the only way to share.** `vesta/groups.json` maps a name to `members` (Aliases or recipes) and an optional
  `headroom_mib` (1024 when unset). A Deployment is in at most one Group; one in no Group never shares. Vesta never decides
  sharing from Fit or from free memory. `vesta cookbook check` refuses an unknown member, a member in two Groups and a
  negative headroom. No `groups.json`, no sharing.
- **Starting a member of the active Group keeps the others loaded.** The active Group is the one whose members are live.
  The new one loads beside them when the needs of all of them fit the card; otherwise Vesta stops the member that has been
  idle longest, and the next, until they do. Starting anything else (a non-member, a member of another Group) drains every
  Deployment as before. Games, a Keep, `vesta free` and a Yield claim drain the whole Group.
- **Every member needs a measured peak on this Host.** Its need is the peak card memory measured here (Fit's measured
  source, per process) plus the Group's headroom, passed to Berth as `--needs-mib` so Berth itself refuses an overcommit
  and a stray process cannot be squeezed out unseen. A member with no peak measured on this Host does not start shared: the
  error names it and says to run it alone once (`vesta up`, or `vesta prove`) so a peak is recorded. A Host's single
  card is assumed; placing members on cards of a multi-GPU Host is left out.
- **Attribution stays per process.** The Executor's `Usage` already returns bytes held per Deployment; telemetry keeps each
  Deployment's share, not the card's total.
- **In a Pool, the first loaded member answers.** Members are still tried in list order; a member already loaded holds the
  card (0011), and with several loaded the first in list order answers, so a Group makes the Pool switch-free.
- **Requests that ran on a shared card are flagged.** A Request is `shared` when more than one Deployment held the card at
  any point during it. Speeds, Fit's measured peaks and Pool advice keep shared Requests out of the solo baseline, since
  contention changes speed and a peak measured beside others is not the model's own; they are kept as a separate series.

## Considered options

- Share whenever Fit says the sum fits: Vesta guessing at a card it measures only after the fact, with the same estimate
  error 0011 left out of switching; a surprise OOM would stop a Deployment nobody asked to start.
- Groups in `host.json`: the grouping belongs to the models, which the Cookbook owns and Hosts share; peaks are per Host.
- A fixed headroom: one number is wrong for both a 2 GB embedder and a 20 GB chat model.
- Per-card placement now: each Host has one card; a second axis for nothing.

## Consequences

- ADR 0011's "a Host runs one Deployment" holds outside a Group. ADR 0002's interface gains a need per start (`Spec`
  carries it; Berth gets `--needs-mib`, and the local Executor's `Room` hook uses it). ADR 0018's `local` Executor decides
  room from the same need.
- A peak measured while sharing is not recorded as the model's peak, so a Group cannot ratchet its own needs upward.
