# Exams: task-based evaluation of a model for a Role

Status: design, not built. Genar's decisions are in [Decisions](#decisions). ADR draft:
[0017](../../adr/0017-exams-decide-pool-membership.md).

## Problem

An Audition (15 blind pairs, judged by hand) is the only thing that says whether a model may join a Pool. Genar found it
too noisy and too laborious to be the deciding evidence: 15 pairs per Role and candidate, a human judge per pair, a
verdict on one step that says nothing about whether the model finishes a task. TwinRouterBench ([arXiv
2605.18859](https://arxiv.org/abs/2605.18859)) makes the same point for routers: a single replayed step looking fine
does not prove the whole task succeeds, so verify end to end. CoreWeave's
[How to choose open models for coding agents](https://www.coreweave.com/blog/how-to-choose-open-models-for-coding-agents)
gives the shape of the answer: run the same Harness on real tasks from your own repos, several attempts, grade the
outcome, report completion and cost per solved task.

## Name

**Exam**: a fixed set of Exercises a candidate model sits through the Harness a Role belongs to; its result is an
**Exam report**. Glossary fit: the Audition's _Avoid_ list takes eval, benchmark, trial and tasting, a Proof's takes
benchmark, so those are out. One **Exercise** is one task (a repo at a commit plus instructions); one **Attempt** is one
run of one model on one Exercise. The **Probe** is the one-minute tool-call check that gates an Exam. Go package
`internal/exam`. (Alternative names in the open decisions.)

## What exists

- `internal/audition`: Samples from omp sessions, replay through `omp -p` with no tools, blind pairs, verdicts in
  telemetry, `vesta audition save` writes `vesta/auditions/<role>/<provider>_<model>.json` to the Cookbook, `stale`
  rule, 70 % save floor, learned prices (`prices.go`), `quota` give-way check before spending a Plan.
- Roles/README: a member of the `default` or `task` Role's Pool with no fresh saved Audition earns a warning ("membership
  is approval"); nothing enforces it.
- `vesta prove` (ADR 0005): a Proof says a recipe loads and answers; it says nothing about quality.
- Pools, Strategies, Choice (CONTEXT.md); the omp extension reports each call (Request record with Pool member, tokens,
  time, outcome).
- kata zbmd (online signals: overrides, cancels, retries, errors per member and Role) and xm46 (per-step Strategy).

Missing: any evidence about whole tasks, any measure of tool-call reliability, a gate that is cheap and automatic.

## Design

### Pipeline

`vesta exam run --role ROLE --candidate MODEL [--exam NAME] [--attempts 3]`

1. **Probe** (about a minute). 10 to 20 scripted single-turn requests through the endpoint with a tool list: must call
   the right tool with schema-valid arguments, must not answer in prose when a call is due, must stop. Strict
   pass/fail on tool-call accuracy and silent stops (a turn that ends with no text and no call). Below the floor
   (default 90 % accurate, 0 silent stops in 20) the Exam ends there with a failed report; no Exercise runs. This
   catches a broken chat template or Dialect before GPU hours are spent.
2. **Exercises** run only if the Probe passes.
3. **Report** written, compared, optionally saved to the Cookbook.

### Exercise set

Built from Genar's own repos' history, not from public benchmarks (they measure what a model memorised, and not this
codebase's conventions).

- `vesta exam build --repo PATH [--since 90d] [--n 20]` scans merged PRs/commits (merge commits and squash commits on the
  default branch; `gh` when PRs exist, plain git otherwise).
- Filters: touches 1 to 8 files and under about 300 changed lines; has a PR title/body or a commit message of 40+
  characters that states the goal; not a revert, bump, format-only, vendor, lockfile or generated-file change; builds
  at the parent commit; not by a bot.
- Each Exercise stores: repo URL or path, parent commit, instructions (PR title and body, with links and mentions of the
  fix's own diff stripped), the merged diff (the reference, never shown to the candidate), and the **check**: the test
  command and the test files the merge added or changed, when it has any.
- Tests-first grading needs a runnable check. At build time Vesta verifies it: the check must **fail at the parent with
  the merged tests applied and pass at the merge commit**; otherwise the Exercise is judge-graded (below) and marked so.
- Stratify by kind (fix, feature, refactor, docs/config) and by repo so one noisy repo cannot own the result; keep a
  held-out half out of any prompt tuning.
- Exercises are files in the Cookbook (`vesta/exams/<name>/exercises/<id>.json`; the reference diff is stored with the
  Exercise, so the Cookbook stays private, as ADR 0016 says it is). A fixed Exam is frozen by a content hash; changing
  its Exercises makes a new version, because reports are only comparable within one.

### Harness and isolation

- The Harness is the one the Role belongs to. First version: **omp headless** (`omp -p`, with tools, in a checkout) pointed
  at Vesta's endpoint as a Client with its own key (an Exam Client, so telemetry marks the calls), model name = the
  candidate's alias, the Role's own Pool member list not applied (the candidate is forced). Same prompt, same tools,
  same context-file rules for every model; the Harness version is part of the report.
- Reference runs use the same Harness against the model the Role uses now (a subscription model runs through omp's own
  logins; it spends Plan quota and goes through the existing `quota` give-way check and the cost estimate first).
- Per Attempt: fresh `git worktree` of the parent commit in a temp directory, no network except the endpoint (default
  denied; opt-in per Exercise for dependency install), no access to the reference diff or the repo's later history
  (a shallow clone at the parent commit, not the real repo), `HOME` and omp config isolated, wall-time cap and
  turn cap per Attempt. Teardown deletes the worktree. Execution of untrusted generated code is local to the Host's
  user; the open decision below asks whether to require a container.
- **3 Attempts** per Exercise per model (clean checkout each); an Exercise counts as solved at the rate of its Attempts,
  and the report shows `solved in k of 3` so variance is visible.
- **Strict and forgiving harness modes.** Strict: the Harness's tool-call parser as is, a malformed call is an error
  the model must recover from. Forgiving: the same plus a repair pass for the common local-model slips (arguments
  as a string, trailing commas, a tool name in the wrong case). Both run; the gap between them says whether a model
  is poor or only badly parsed (a Dialect/template fix, which is Vesta's to make).
- GPU: Exam Attempts load the candidate through the normal path (Berth arbitrates), so an Exam waits for the card
  like any request and is cancellable. Attempts run one at a time per model.

### Grading

1. **Tests where present**: run the Exercise's check in the Attempt's tree. Pass = solved.
2. **Cross-family judge otherwise** (and as a second opinion on test-graded failures, to catch bad tests): a model from
   a different family than the candidate (never the candidate's own family or the same Provider), given the
   instructions, the reference diff and the candidate's diff, answers `accept`, `partial` or `fail` with a reason of one
   sentence. Judge choice is configured per Exam (a local model by default, a Plan model by explicit choice) and
   recorded. Judge output is JSON, validated; an invalid answer is retried once, then the Attempt is `ungraded` and
   counts as failed in the strict view and is listed.
3. A judge `partial` counts as half in the completion rate and is shown separately.
4. Sampled human check: the report lists the Attempts where judge and tests disagree, and 3 judge-graded ones at
   random; only those need a human (the web UI shows the diff, the reference and the verdict). Contrast with the
   Audition: a human sees a handful of cases, not every one.

### Metrics

Per model, per Exam, with the Harness mode and Harness version:

| Metric | Definition |
|---|---|
| Completion rate | solved Attempts / all Attempts (partial = 0.5, shown apart) |
| Tool-call accuracy | schema-valid calls to existing tools / all calls, from the Attempt transcripts |
| Silent-stop rate | turns ending with neither text nor call / all turns |
| Median wall time | per Attempt, and per solved Attempt |
| Turns, output tokens | median per Attempt |
| Cost per solved task | see below |
| Probe result | accuracy and silent stops from step 1 |

**Cost per solved task** counts every Attempt, failed ones included: `sum(cost of all Attempts) / solved Attempts`,
infinite when nothing was solved. Two figures, never mixed into one:

- *Quota/API-equivalent $*: for a Provider model, omp's recorded cost (the learned prices of `internal/audition`);
  for a local model 0, since it spends no quota. The same API-equivalent $ a Pool member would have cost is shown as
  "quota saved" so the number stays comparable with the Audition's.
- *GPU time*: card-seconds the candidate's Deployment was serving the Attempts (from Berth/telemetry), per solved task.
  A local model is free in quota but not in the GPU hours that block the card for everything else; with the card's
  VRAM share it is the local model's price. An optional watt-hour figure may follow from the Host's power
  telemetry; not required.

### Where it feeds

- **Registry / Cookbook.** An Exam report is saved like an Audition summary: `vesta/exams/<name>/reports/<role>/<model>.json`
  in the Cookbook, committed by `vesta exam save` (ADR 0016: the Cookbook keeps what the Registry's schema cannot
  hold; the Registry gets nothing, an Exam is about this owner's code). It records the Exam's content hash, Harness and
  version, the candidate's recipe/launch digest, so a new quant or engine bump makes the report `stale`, as a Proof does.
- **Pool/Role admission.** A member of a Role's Pool needs a fresh, saved Exam report that passed the Role's **bar**
  (completion rate at least X of the reference's, silent-stop rate at most Y, Probe passed, cost per solved task not
  worse than Z), kept in `vesta/exams/<name>/bars.json`. `vesta pools` and `vesta roles` show "exam passed / failed /
  missing / stale" where the Audition warning is now, and give an advice line ("candidate A solves 71 % against the
  reference's 78 %, at no quota: add as last member"). First version advises and warns; it does not edit `pools.json`
  (ADR 0013's "membership is approval" stays a hand edit).
- **Order inside a Pool** is advised from the same reports: the member with the best cost per solved task that passes
  the bar goes first within the quota rules Roles already apply. xm46's per-class Strategy reads Exercise kinds as its
  classes only if Genar approves that card; the report stores kind per Exercise so the data exists.
- **Web UI.** The Roles view's Audition card becomes a card of the Role's evidence: Exam result first (a row per
  candidate: Probe, completion, silent stops, time, cost per solved task, status chip), the Audition tally below as a
  collapsed "pairwise (optional)" section. An Exam run shows progress (Exercise k of n, Attempt k of 3, live pass/fail)
  and can be cancelled; the human-check list is a page like the blind pair page. `vesta exam ls` and `GET /exams` mirror
  it; the control routes follow `internal/control`'s one-file-per-group rule.

## The Audition stays, optional

- Nothing is removed: `vesta audition` and its Roles-view page keep working, with the same files and verdicts.
- It stops being what the warning asks for. A pairwise Audition is a cheap taste check for a Role whose Exercises do not
  exist yet (no repo history, a chat Role) or to compare two close candidates after both passed the Exam, and its
  result is shown next to the Exam's, never in place of it.
- A Role with no Exam yet keeps the old warning until it has one: this is a gradual cutover per Role.
- Samples and replays of real steps still seed the **replay trace** option below.

## Online signals close the loop (zbmd)

An Exam predicts; the overrides, cancels, retries and errors that zbmd records say whether the prediction held. Three
links:

1. **Calibration.** Per Pool member over 7 days, compare "share of steps chosen by Vesta and kept" and error rate with
   the member's Exam report. A member that passed the Exam but is overridden often is shown as `exam passed, online
   poor`, and its Exercises are the first to look at.
2. **Demotion.** Online signals below a threshold over a window mark the Exam report `contested`, which the Pools view
   shows and which asks for a re-run (not an automatic Pool edit).
3. **New Exercises from failures.** An override or retry on a task whose repo is an Exam repo proposes an Exercise
   (the session's start commit and the user's own fix), so the set follows what actually went wrong. This is the
   CoreWeave "replay production traces; an LLM judge flags behaviour differences; humans review only those", reusing
   the Audition Sample extraction. Later work, behind zbmd's data.

zbmd's columns are independent of this design and should ship first; Exams add a column "Exam" beside them.

## Decisions

Genar's answers (2026-12-14):

1. **Name**: Exam, Exercise, Attempt, Probe.
2. **First repos**: Vesta (Go) and a TypeScript repo (the most active one under `~/src` that Genar uses with omp
   when this was written; Genar can swap it).
3. **Bars**: Probe at least 90 % tool-call accuracy and 0 silent stops in 20; completion rate compared with the
   reference model's; cost per solved task never vetoes a better model (it orders, it does not exclude).
4. **Judge**: tests where an Exercise has them, Claude otherwise (a different family from any candidate; a candidate
   from Anthropic needs another judge).
5. **Isolation**: git worktree plus network deny first; containers later.
6. **Local cost**: GPU-seconds only, no money conversion.
7. **Admission strength**: a failed Exam only warns; `vesta pools` never refuses a member.
8. **xm46**: no link for now; Exams are admission only (Exercise kind is still stored).
9. **Plan quota**: any run that spends a Plan's quota (reference or judge) always needs Genar's confirmation, never
   automatic.

## Done when

- `vesta exam build` makes an Exam of at least 15 verified Exercises from two of Genar's repos, frozen and saved in the
  Cookbook; at least half are test-graded, each verified to fail at the parent and pass at the merge.
- `vesta exam run` on one local candidate and the current Role model produces a report with the Probe and all metrics
  above, on three Attempts per Exercise, in strict and forgiving modes, with no leftover worktrees or processes.
- A deliberately broken candidate (wrong chat template) fails at the Probe in under two minutes without running an
  Exercise.
- `vesta roles`/`vesta pools --json` and the Roles view show exam status per member; saving writes the report to the
  Cookbook and a changed launch digest makes it stale.
- The Audition's commands and tests are unchanged and pass.
- README, docs-site `reference/cli.md` and `control-api.md`, CONTEXT.md (Exam, Exercise, Attempt, Probe, Exam report)
  updated; `scripts/check.sh` and, for UI, `scripts/uicheck.sh` green.

## Slices (kata cards)

1. Tool-call Probe: `vesta exam probe`, scripted requests, report type.
2. Exercise builder from git/PR history with filters and the fail-then-pass verification.
3. Attempt runner: omp headless against the endpoint, isolation, caps, strict/forgiving modes, cancel.
4. Grading: test runner, cross-family judge, human-check list.
5. Metrics and Exam report, cost per solved task incl. GPU time; save/stale in the Cookbook.
6. Pools/Roles integration: bars, status, advice line; Audition becomes optional in warnings.
7. Web UI: Role evidence card, run progress, human-check page.
8. Online loop: calibration and `contested` from zbmd data; Exercises proposed from failures.

## Not in scope

- Implementation, now; this is the design.
- Changing `pools.json` automatically; editing Harness config (ADR 0007, 0013).
- Public benchmarks, leaderboards, publishing Exam reports to the Registry.
- Training or fine-tuning; judging chat quality (no task, no check).
- A router model or xm46's classifier (an Exam only supplies its data).
- Replacing Proofs: a Proof says the recipe loads and answers, an Exam says the model does the work.
