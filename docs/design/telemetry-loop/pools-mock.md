# Part 2 mockup: where Pools go

The question: a Pools tab, or a section under Roles. A sketch of each, with the same data.

```
Roles (section)                               Pools (tab)
┌ Roles ─────────────────────────┐            ┌ auto ──────────────────────────── 3 members · 83 requests ┐
│ omp   smol → vesta/glimmer      │            │ Next request goes to inkling on dev: ...                   │
│       task → vesta/glimmer      │            │ 1 inkling on dev  NOT LOADED  [next request]               │
│ Claude sonnet → vesta/inkling   │            │     ✓ Served  ✓ Fits   12 already loaded · 70 tok/s       │
│ ...                             │            │ 3 claude-sonnet-5-5 plan max  DROPPED                      │
│ Pools ▸ auto (collapsed) ...    │            │     ✓ Plan held  ✕ Pace  ✕ Surplus                         │
└────────────────────────────────┘            │ Sent by: omp · plan → ..., claude-code · sonnet → ...      │
                                               │ Newest requests: 01:32 omp → inkling "most context"        │
                                               └────────────────────────────────────────────────────────────┘
```

Decision: **a Pools tab**, between Models and Roles.

- A Role is one Harness's slot; a Pool is the Cookbook's list and the unit people edit (`vesta/pools.json`). Put under
  Roles, a Pool appears once per Role that points at it, and a Pool no Role points at (what a Client asks for by name,
  like `auto`) has no place.
- The Pool chip in Recent requests needs a target that is the Pool itself; the URL `#view=pools&pool=auto` is that.
- The Roles view already holds Plans, Roles and Auditions: three tables. A fourth section would bury the one the
  question is about.
- Roles stays where the per-Harness answer lives; the Pools tab shows each Pool's Roles under "Sent by", from the same
  `roles.Recommend`, so the two views cannot disagree.

Data: `GET /pools` (already in the web UI's allowlist and behind `vesta pools`) gains, per member, `now`, `checks` and
`holders`, and per Pool `reserve`, `roles`, `clients` and `recent`. Nothing new is recorded: the Strategies' verdicts
come from `roles.Checks` (the function `roles.drop` is now built on), the Fit from `fit.Of`, the card from the
Manager, the rest from the Request records.
