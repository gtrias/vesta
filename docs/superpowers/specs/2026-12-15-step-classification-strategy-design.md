# Strategy: choose within a Pool by what the step asks

Status: design, not built. Kata issue xm46. Genar approved the direction on 2026-12-15 (see [Decisions](#decisions)); the
open questions below are for review of this spec. Spec only: no code accompanies it.

## Problem

A Pool picks the first member, in its hand-written order, that meets the request's needs (`internal/endpoint/pool.go`:
`needs` is only "has an image" and an estimated token count). Every step of a session therefore goes to the same member,
though steps differ: a one-line tool call does not need the model a long code-reasoning step does, and a long-context
read needs a member with room. CONTEXT.md lists a **Strategy** the endpoint applies to each request as "Not built".

Also: a saved Audition says per group (tool/reply, short/long) how a candidate fares against the reference, yet the Pool
order is still edited by hand in `pools.json`.

## Goal and non-goals

Goal: for each Pool request, classify the step from its shape and keep only the members fit for that class, within the
latency budget, with no model call.

Non-goals (v1): a decision model (a small local LLM classifying the prompt); content-based intent detection (reading the
user's words); changing the extension's `choose` call; editing `pools.json` automatically (an Exam or Audition advises,
it never edits a Pool, CONTEXT.md).

## Where it runs

In the endpoint, in the Pool resolution that already reads the request body, before candidates are ordered. Reasons:

- The endpoint is the only place that sees every request of every Harness, including those with no extension.
- It already parses `tools`, `messages` and images for `needs`; classification adds fields to the same pass, no second
  parse and no allocation of a copy of the body (the dialect splice keeps raw bytes).
- The omp extension's `choose` call waits at most 300 ms; a rule classifier costs microseconds, so the extension path
  may call the same function (`Classify`) through the control API's choose route and stay far under budget. A decision
  model (tens to hundreds of ms on a busy card, and it would compete for the card the answer needs) is the reason it is
  out of v1.

Latency budget: classification and member filtering add under 1 ms at p99 on a 200 k-token body; a test asserts it
against a large fixture. Estimating tokens already scans the body once: classification reuses its counters.

## Classes

Same axes as the Audition's groups (`internal/audition/sampler.go`: kind `tool`/`reply`, length `short`/`long`, plus
`after-switch`), so a class means the same thing in the sampler, in a saved Audition and at request time:

| Class | Rule on the request shape |
|---|---|
| `tool-short` | `tools` present, estimated context below the Short limit |
| `tool-long` | `tools` present, context at or above it |
| `reply-short` | no `tools`, context below the Short limit |
| `reply-long` | no `tools`, context at or above it |

Modifiers, not classes: `image` (an image in the last user turn: members must take images; already `needs.image`) and
`fresh` (the first request of a session, no assistant turn yet, tends to plan: never routed to the cheapest member).
`after-switch` is a property of how a sample was taken, not of a request; it is not a class.

The Short limit is the sampler's (`Short`), one constant shared by both, so a threshold change moves both together.

Whether the last assistant turn ended in a tool call distinguishes "continuing a tool loop" from "answering the user";
the sampler's `tool` kind is about the answer being a call, which a request cannot know in advance. v1 therefore keys
`tool` on "the request offers tools", an approximation to be checked by the evaluation below, with "last message is a
tool result" as the alternative if it classifies badly.

## How Audition and Exam results map to a class

Each Audition saved for a Role and candidate (`vesta/auditions/<role>/<provider>_<model>.json`) holds per-group results:
ties-or-wins rate against the reference and speed. A member is **fit** for a class when:

1. it has a fresh saved Audition for the Role (the existing `stale` rule), and
2. in that class's group, its tie-or-win rate is at least the save floor (70 %, as now), with at least N verdicts in the
   group (open decision: N; groups of 15 pairs split four ways are thin).

A member with no Audition data for a class is **unknown**, not unfit: Strategies keep unknown members (a Strategy only
removes what it has evidence against), which keeps a new Pool working before anyone auditions it. An Exam report that
passes its Bar makes a member fit for every class of its Role, since it judges whole tasks; a failed Bar only warns, as
today.

The Strategy never leaves a Pool empty: if it would remove every member, it keeps all and the Request record notes
`strategy: none-fit`.

## Interface

A Pool gains an optional `strategies` list in `pools.json` (strict JSON, unknown fields refused), e.g.
`{"strategies": ["step"]}`. `step` is the new Strategy; the existing built-in tests (Plan-held, ceiling, Pace) and the
future Local test are others. A Pool applies all of its Strategies and chooses among the members all keep (CONTEXT.md).

```
func Classify(req needs) Class                      // pure, no I/O
func (s StepStrategy) Keep(c Class, m Member) Keep  // fit | unknown | unfit
```

Evidence is read from the Cookbook at Pool load, not per request. The Request record keeps the class and the members the
Strategy removed, so telemetry can score it and `vesta explain`-style output can say why a member was skipped. The Pool
reason header set (`ready`, `first`, `context`) gains `step` when the Strategy changed the member that answered.

## Advice from Auditions (the second half of the issue)

`vesta pools` prints one advice line per Pool whose saved Auditions suggest another order: members fit in the most
classes first, then cheaper (learned prices, `prices.go`) first, local before Provider only if the Local test is on. The
web UI's Pool view shows the same proposal with an "Apply order" button that writes `pools.json` after a confirmation
showing the diff. This is advice produced from evidence; the button is the owner's act, so the "never edits a Pool" rule
holds. The proposal function is shared by CLI and UI (`internal/roles/evidence.go` is the likely home).

## Evaluation

Offline, before enabling it anywhere: replay recorded Request records (class, member, outcome) per Pool and compute what
the Strategy would have kept. The outcome metric card (task-eval design) has the signals to compare: overrides, cancels,
retries and errors per member and Role, plus cost per solved task from an Exam. Accept v1 when, over at least a week of
Genar's own sessions on alpaca/vicuna:

- the share of steps routed away from the first member is reported per class;
- override, cancel and retry rates on those steps are not worse than the first member's on the same classes;
- Provider quota spent or GPU-seconds fall by a stated target (open decision), and
- classification latency is under the budget.

A shadow mode (`"strategies": ["step?"]`: classify and record what it would drop, change nothing) gives the data without
risk and is the first rollout step.

## Relation to other issues

The Pool-rule issues 0q1m, c07e and 7cf2 are follow-ons: they extend what a Pool can say about which member serves what
(rules on request fields beyond shape). This spec supplies the `Classify` result and the Strategy hook they consume; it
does not decide their syntax. Their authors should reuse `Class` rather than add a second vocabulary.

## Decisions

Genar, 2026-12-15 (kata xm46): spec first; endpoint-side rule classifier on request shape (tools, context size, images)
using the Audition/Exam groups; no decision model in v1; under the 300 ms budget; Pool rules 0q1m, c07e, 7cf2 follow it.

## Open decisions

1. Minimum verdicts per group (N) before an Audition counts as evidence for a class.
2. `tool` keyed on "request offers tools" or on "last message is a tool result".
3. Is `unknown` kept (proposed) or dropped for a Pool that opts in to strict mode?
4. Target saving that makes v1 worth keeping, and the shadow period's length.
5. Whether the extension's `choose` call classifies itself or only reads the endpoint's decision.
6. Whether `after-switch` deserves its own class later (a member just switched in has a cold cache).
