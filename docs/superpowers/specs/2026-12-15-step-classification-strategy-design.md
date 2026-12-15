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

Owner's goals on PR 50: a configurable Pool that is easy to reason about, easy to test with visible results, and that
always uses the best available model for a task. Each option is judged against those four: **configurable**,
**reasonable** (one can predict what it does), **testable** (results are visible), **best model** (quality is not given
up for savings). Recommendations are the spec's v1 unless the owner overrules.

### 1. Minimum verdicts per group (N) before an Audition counts for a class

| Option | Configurable | Reasonable | Testable | Best model |
|---|---|---|---|---|
| A. Fixed N (e.g. 5) in code | no | yes, one number | yes | thin evidence can drop a good member or keep a weak one |
| B. N per Pool in `pools.json`, default 5 | yes | yes: the number is in the file that names the Pool | yes: `vesta pools` shows "evidence: 4/5 verdicts, unknown" per member and class | owner picks the risk; default errs to keep |
| C. Statistical bound (Wilson lower bound over 70 %) | partly | no: nobody predicts it by eye | hard | best on paper |

Recommendation: **B**. Below N a member is `unknown` and kept (decision 3), so a low N never removes a good model on
noise; only evidence removes. `vesta pools` prints verdict counts so the owner sees why a class has no opinion.

### 2. What makes a request `tool`: tools offered, or last message is a tool result

| Option | Configurable | Reasonable | Testable | Best model |
|---|---|---|---|---|
| A. `tools` present in the request | no | yes, but almost every agent request offers tools, so `reply` classes rarely occur and the split carries little signal | yes, trivial fixtures | misses the cheap-reply case, never wrong the other way |
| B. last message is a tool result (continuing a loop) | no | yes: "the model is mid tool loop" | yes, fixtures per shape | matches how a step is mostly a call; a user turn that will need a call is called `reply`, so a fit-for-reply member may be asked for a call |
| C. A and B combined into a third class `tool-loop` | needs new Audition group | more classes to explain | needs resampling | best, costs new evidence |

Recommendation: **A in v1, with the class recorded in every Request record**, and the evaluation run with B computed
alongside (shadow). The Audition groups are defined by the answer; neither option reproduces them exactly, so choose by
measured agreement: switch to B if the shadow data shows it agrees more with the sampler's group. Keeping v1 on A means
the safer failure: a request is classed `tool`, which asks for the stricter evidence (tool-call accuracy), never the
weaker.

### 3. Members with no evidence for a class: kept, or dropped

| Option | Configurable | Reasonable | Testable | Best model |
|---|---|---|---|---|
| A. Always keep unknown | no | yes: "a Strategy removes only what it has evidence against" | yes | an unvetted model may answer a step it is bad at |
| B. Always drop unknown | no | yes, but a new Pool does nothing until audited | yes | strongest guard, but can drop the only capable member |
| C. Per Pool `"unknown": "keep" \| "drop"`, default keep | yes | yes: the file says it | yes: a fixture per mode | owner decides; strict Pools protect quality |

Recommendation: **C**, default `keep`. Never-empty rule stays (if all are dropped, keep all and record `none-fit`).
Order inside the kept set is the Pool's hand order, so "best" is still the owner's ranking; the Strategy only removes.

### 4. Target saving and the shadow period

| Option | Configurable | Reasonable | Testable | Best model |
|---|---|---|---|---|
| A. Fixed target (e.g. 20 % less quota) | no | one number | yes | optimises cost, which can fight "best model" |
| B. No saving target: gate on quality only (override, cancel and retry rates on re-routed steps not worse than the first member's) | n/a | yes | yes, from the Request records already kept | directly the goal |
| C. Both | partly | two criteria to balance | yes | quality first, saving reported |

Recommendation: **B as the acceptance gate, saving reported not required**. The owner's goal is the best model for the
task, not the cheapest; a saving is a visible side effect. Shadow period: one week of the owner's own sessions or 500
classified steps per Pool, whichever is later, so each class has data. `vesta pools` shows, per class, steps seen, steps
the Strategy would have re-routed, and the outcome rates of each side.

### 5. Does the extension's `choose` classify itself, or read the endpoint's decision

| Option | Configurable | Reasonable | Testable | Best model |
|---|---|---|---|---|
| A. Extension classifies (its own copy of the rules) | rules live in two places | no: two classifiers can disagree (split brain) | two suites | same |
| B. Endpoint is the only classifier; `choose` calls the control API's route that runs `Classify` and returns class and kept members | one place | yes: one function, one config | one suite, one golden file | same |

Recommendation: **B**. The extension keeps its 300 ms wait; a rule classifier takes microseconds, and the round trip is the
existing one. The extension ships no rules, so a Strategy change never needs an extension update.

### 6. `after-switch` as a class

| Option | Configurable | Reasonable | Testable | Best model |
|---|---|---|---|---|
| A. Not a class (v1) | n/a | four classes only | yes | a member just switched in is judged like any other |
| B. A class | needs sampler and request signal | request cannot know it was switched; needs session state | hard | marginal |

Recommendation: **A**. The sampler's `after-switch` describes how a sample was taken; a request has no such property
without per-session state, which hurts both reasoning and testing. Revisit only if the evaluation shows steps after a
switch fare worse.

## How the pieces answer the owner's goals

- **Configurable:** per Pool in `pools.json`: `strategies`, minimum verdicts, `unknown` mode, shadow (`step?`).
- **Easy to reason about:** four classes defined by request shape; the Strategy only removes members with evidence
  against them; the Pool's hand order decides among the rest; one classifier, in the endpoint.
- **Easy to test and see results:** `Classify` is pure, so golden fixtures per shape; every Request record keeps the
  class and removed members; `vesta pools` shows per-class evidence, would-have-re-routed counts and outcome rates; shadow
  mode gives the same numbers before anything changes.
- **Best available model for the task:** nothing is chosen for being cheap; a member leaves a class only on evidence it
  does worse there, the order stays the owner's, and the quality gate (decision 4) is what lets v1 stay on.
