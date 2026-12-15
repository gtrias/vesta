---
title: "Plans, Roles and Auditions"
description: "Cloud Plans and their Pace, the Roles Harnesses ask for, and blind Auditions of candidate models."
sidebar:
  order: 5
editUrl: false
---
## Plans

A Plan is how a cloud Provider is paid for ([ADR 0013](/docs/adr/0013-pools-choose-subscription-models-harnesses-call-them/)). The Cookbook declares them in
`vesta/plans.json`, keys never included:

```json
{
  "max": {"provider": "anthropic", "kind": "subscription", "models": ["claude-opus-5-5", "claude-sonnet-5-5"],
          "quota": {"limit": "anthropic:7d", "days": 7}, "ceiling": {"limit": "anthropic:5h"}}
}
```

`kind` is `subscription`, `coding-plan` or `pay-per-token` (which takes no windows); `provider` and each `limit` are
omp's names for them. Vesta never asks a Provider: it reads the newest readings omp keeps in
`~/.omp/agent/agent.db` (table `usage_history`, opened read-only), so a Host without omp has none, and takes for
each window the freshest reading of any Host of the Fleet.

`vesta plans` shows each Plan's quota window (used, share of the window passed, Pace in points, the reset, which Host
read it and when) and its ceiling, and what that does to its models, read-only for now. The thresholds are the
[Pace settings](/docs/reference/settings/#pace-pacejson), at their defaults here:

- the ceiling is at 95 % or omp says it is exhausted: its models are out until it resets;
- the quota window is used up (used 1, or omp says it is exhausted): its models are out until it resets, however
  close the reset is and whatever the Pace says;
- ahead of Pace by more than 10 points: its models give way;
- behind by more than 10 points and with a Surplus: its models go first and Roles may move up to stronger ones, since
  the Surplus, what would be left at the reset at the rate used so far minus a 10 % reserve for the main session
  (released in the last 24 h), is lost; behind with no Surplus (only with a `margin` under the reserve) moves nothing;
- otherwise, or when the reading is older than 10 minutes or from before the window renewed, nothing moves.

`--json` prints the reply of `GET /plans?fleet=1`, which also lists the readings, the Hosts whose omp database could
not be read and the peers that did not answer. `vesta cookbook check` validates `plans.json`.

## Roles

`vesta/roles.json` names the Roles the Cookbook claims, per Harness, and the Pool each points at:
`{"omp": {"default": "default", "plan": "plan"}, "claude-code": {"opus": "plan", "sonnet": "default"}}`. Vesta reads
the Roles of omp (`modelRoles` in its `config.yml`), Claude Code (`ANTHROPIC_DEFAULT_OPUS_MODEL`, `_SONNET_`,
`_HAIKU_` in `settings.json`) and Codex (`model` in `config.toml`); each Plan lists the Harnesses that hold it
(`"harnesses": ["omp", "claude-code"]`).

`vesta roles` shows, per Harness on this Host, each claimed Role's model now and the one its Pool recommends: the first
member, in order, that is a Fleet model or that the Harness holds the Plan of, whose Plan's ceiling is not full and is
not ahead of Pace, with a Surplus if the member asks for one, and outside the reserve unless the Pool may spend it. A
Pool that may spend the reserve (`"reserve": true`) keeps a Plan's members while all but the reserve is used, ahead of
Pace or not, until a window is full or exhausted. A Plan with no fresh reading keeps its members, so nothing moves. It shows the members dropped on the way and why, and
changes no Harness config: apply a recommendation by hand.

On a Host with omp, `vesta roles` and `vesta cookbook check` also print warnings (`vesta roles --json` has `warnings`; `vesta cookbook check` has them as `warn` findings of check `omp`), never errors:
a Plan omp holds whose Provider or model is not in omp's model cache (`~/.omp/agent/models.db`), so omp's extension
cannot resolve it; a quota or ceiling limit with no reading in omp's `usage_history`, so `vesta plans` shows none, or whose newest
reading is older than its window (the quota's days; for a ceiling the hours or days its limit id ends in, as in
`anthropic:5h`), so omp has stopped polling it; and a
member of a Role's Pool with no evidence for it (membership is approval): for a Role an [Exam](/docs/guides/plans-roles-auditions/#exams) covers, a member
whose saved Exam report is missing, stale or below the Role's bar (`exam failed`, `exam missing`, `exam stale`, with the
reason; see [Bars](/docs/guides/plans-roles-auditions/#bars-what-a-pool-member-must-show)); for the `default` and `task` Roles no Exam covers, a member with no saved Audition for that Role in the
Cookbook, or one that has gone stale. The model the Role uses now (else the Pool's first member) is the reference and
needs none. A failed Exam only warns: Pool membership stays a hand edit and `vesta pools` never refuses a member. The
files are read-only, and a Host without omp gets no warnings.

omp applies its claimed Roles by itself. `vesta clients sync` writes `extensions/vesta.ts` in omp's agent directory
(`vesta clients check` says when it differs from this `vesta`); omp loads it in every session:

- The main session asks for its `default` Role when it starts and after a compaction, and before each prompt while its
  context is under 64k tokens; a long session keeps its model, since a switch re-writes its whole context into the
  new model's cache. A subagent spawned for a claimed Role (`task`) is spawned on the chosen model, with omp's own
  models behind it as its fallbacks, and the task list shows why.
- A model you picked (`--model`, `/model`, even `/model` back to the config's model) stays for the rest of the session.
  Vesta records its choice in the session, so a resumed session on that model is still managed.
- `/vesta off` turns the selection off for the omp process: no choice for the main session or subagents, the model stays
  as it is and the status line says `Vesta: off`; calls are still reported. `/vesta on` turns it on and applies the
  Choice at once, even over a model you picked; `/vesta` alone toggles and `/vesta status` says which. It is not
  remembered: a new omp process starts with the selection on.
- omp sets the model for that session only, with its own logins; its `config.yml` is never changed, and it is what omp
  uses when Vesta does not answer within 300 ms (then Vesta is not asked again for 30 s, though calls are still
  reported). The status line names the model while Vesta acts, and omp says once, with the reason, when the model
  changes. A key Vesta refuses (after a rotation) is read from the file again.
- Each call omp makes to a cloud Provider is reported, never its content, and recorded as a Request record with API
  `provider`, under the Pool member it came from; `vesta pools` shows the calls, tokens and time of each Provider
  member, summed over the Fleet. Every call (a Vesta model's too) is also reported as a Step for its Role, and one on a
  model you picked or with Vesta off names the Choice it displaced as an override (see
  [Was Vesta's choice right?](/docs/guides/pools/#was-vestas-choice-right)).

The extension uses two endpoint routes with omp's Client key: `POST /v1/vesta/choose` (`{"role": "default"}`, answers
the Role's Choice as `vesta roles` shows it, 404 for a Role the Cookbook does not claim for that Harness) and `POST
/v1/vesta/report`. A report also names the omp session and directory the call belongs to (an id and a path, never
content), which `vesta exam propose` reads.

The web UI's Roles view starts with the Plans card (what `vesta plans` shows: per Plan its quota used against Pace, what
that does to its models in words, when the window resets and its ceiling, a stale reading marked), then shows, per
Harness, each Role the Cookbook claims with the model it uses now and the one its Pool recommends, under a Role an Exam
covers a tag per Pool member with its Exam status and the advice. Under the Roles is the Evidence card: the Exam results of
each Role first (see [Run an Exam from the web UI](/docs/guides/plans-roles-auditions/#run-an-exam-from-the-web-ui)), then each Audition's tally collapsed as
"Pairwise (optional)", with the blind pair page where the judge picks a side. The Pools view tags each member with the
status per Role.

<figure class="vesta-shot"><a href="/docs/shots/roles.png"><img class="shot" src="/docs/shots/roles.png" width="1084" height="1599" alt="The Roles view: the Plans card with each Plan's quota against Pace, what that does to its models, the reset and the ceiling, then each Harness's Roles with the model now and the one recommended" loading="lazy" decoding="async"></a></figure>

## Auditions

An Audition is the quality floor under a Pool: before a model sits in a Role's Pool, a judge compares what it would
have done with what the Role's model did, on real steps. `vesta audition` runs the pipeline on this Host; the
Audition Samples and answers are files under `~/.local/share/vesta/auditions/` (`samples/<id>.json`,
`answers/<id>__<provider>_<model>.json`), the judge's Audition verdicts are in the telemetry database (table `verdicts`).

- `vesta audition sample --role default|task [--n 15] [--days 14] [--seed 1] [--reference provider/model]` picks steps
  the reference model took in omp's sessions (the default Role from main sessions, `task` from subagents'
  transcripts), spread over five groups (tool or reply step, short or long context, the first steps after a manual
  switch to the reference), at most two per session per group, and skips steps it sampled before. The reference is
  the model omp's config gives the Role unless `--reference` says otherwise. It runs locally, not through the daemon.
- `vesta audition run --role ROLE --candidate provider/model` has the candidate answer each Sample it has not answered,
  through `omp -p` with omp's own logins (no tools, no session: the transcript so far, and "write your next turn"). It
  first prints the estimated cost, the reference's recorded API-equivalent $ over those Samples, and refuses when the
  candidate's Plan (the Plan whose Provider and Models hold it; none for `vesta/...`) is ahead of Pace (`give-way`)
  or its ceiling is full (`out`), unless `--force`. A failed or timed-out call is reported and left unanswered, so
  running again retries it. It refuses a Role with no Samples, and a candidate that is neither a model of a Plan in
  `plans.json` (as `provider/model`) nor `vesta/<alias or Pool>` for an Alias or Pool the Cookbook knows, naming up to
  eight that are valid. `sample`, `run` and `ls` end with a `next:` line: the command to run next, or "open the Roles
  view on this Host's web UI" to judge the pairs left.
- The Roles view shows each Audition's tally and the blind pair page: the judge sees the two answers
  as A and B without knowing which is the candidate (`1` picks A, `2` a tie, `3` B). Which side the candidate takes is
  fixed by a hash of the Audition Sample and the model, and the pairs come in a hashed order, so an Audition verdict
  keeps its meaning. The last Audition verdict on a pair counts.
- `vesta audition ls` (`GET /auditions`) prints, per Role and candidate, the wins, ties and losses against the
  reference, in total and the worst group (lowest tie-or-win share among groups with 3 or more judged pairs, as
  `worst reply-short 0/0/6 (W/T/L)`), the median seconds per step, the API-equivalent $ of each side (see below),
  how many answered pairs wait for an Audition verdict, whether the Audition is `stale` (its reference is neither a member of the
  Role's Pool nor the model omp's config gives the Role now) and whether the Cookbook holds it. A fully judged, fresh,
  unsaved Audition ends with `next: vesta audition save ROLE CANDIDATE` only when the candidate tied or won at least 70 %
  of the pairs (`audition.SaveMinPct`); below that it says so. The web UI's Save button asks to confirm below 70 % too.
- `vesta audition save ROLE CANDIDATE` writes the summary to the Cookbook as `vesta/auditions/<role>/<provider>_<model>.json`
  and commits (and pushes) that one file, as a saved Draft is. Nothing approves a candidate: the Pools stay edited by hand.
- `vesta audition import DIR` brings in the throwaway prototype's data (`samples/`, `results/`, `verdicts.jsonl`): its
  groups `task-X` become Role `task` and `default-X` or `X` Role `default`, and its Audition verdicts keep their meaning.

The API-equivalent $ of the two sides are comparable. Replaying a step makes the candidate write the whole context
into its prompt cache, while the reference read it from cache in the real session, so omp's recorded cost of the
replay says little about what the candidate would cost in the Role. The reference's $ is what omp recorded. The
candidate's, per judged step, is the reference's input, cache-read and cache-write tokens at the candidate's own
per-token prices, plus the candidate's own output tokens at its output price. A candidate with no learned cache-write price but an
input price is a Provider that records no cache writes and bills those tokens as input, so the reference's cache-write
tokens are priced at its input price. A Local model (provider `vesta`, or `vesta-<host>` for a peer's) costs no
quota: its $ is 0 whatever omp recorded, as candidate and as reference, and its steps are never unpriced. Every answer keeps omp's token split
and per-category cost (`usage`), and the prices are learned from omp's records: the cost over the tokens of each
category, per provider/model, summed over the assistant messages `vesta audition sample` scans in omp's sessions
(main and subagent files within `--days`) and over every Sample's reference and answer in the store. They are kept in
`prices.json` beside `samples/` (USD per million tokens; a category with no tokens stays unknown) and updated by
`sample`, `run` and `import`; omp's model database is not read. When the candidate has no learned price for any other
category a step needs, or the step has no usage, that step's candidate $ is omp's real one and the summary's
`unpriced` counts such steps; the UI shows it when it is not zero.

The routes (`GET /auditions`, `GET /auditions/next?role=&candidate=`, `POST /auditions/verdicts`, `POST
/auditions/save`, `POST /auditions/import`) are control routes the web UI may call.

## Exams

An Exam is a fixed set of Exercises a candidate model will sit through a Role's Harness (a Probe, Exercises, three Attempts each, graded by tests or a judge). Only
the Probe, the builder, the Attempt runner, the grader and the way to add your own Exercises ([below](/docs/guides/plans-roles-auditions/#write-your-own-exercises)) exist so far: `vesta exam build --repo PATH [--repo PATH...] [--name main] [--since 90d] [--n 20]
[--build CMD] [--test CMD] [--timeout 600] [--replace]` reads the first-parent history of each repo (a merge commit or a
squash commit is one merge; the PR's title and body come from `gh` when it answers, else the commit message) and keeps
merges that touch 1 to 8 files and under 300 lines, state a goal in 40 or more characters, and are not a revert, bump,
release, bot change, format-only change, lockfile, vendored or generated file. Each one is verified in a throwaway
clone: the parent must build (`--build`, default `go build ./...` for a Go module), and when the merge added or changed
tests the check (`--test`, default `go test` of their packages for a Go module) must **fail at the parent with those tests
applied and pass at the merge**; otherwise the Exercise is judge-graded and marked so. Exercises are spread over repos and
kinds (fix, feature, refactor, docs), half are marked held out, and the instructions have the PR's own links, mentions and
trailers stripped. The reference diff stays in the Exercise file, so the Cookbook stays private.

The Exam is written to the Cookbook as `vesta/exams/<name>/exam.json` and `exercises/<id>.json` and committed when the
Cookbook is a git repository. `exam.json` holds a content hash of every Exercise file: building the same set again leaves
it as is, another set is refused (`--replace` makes the next version, since reports compare only within one), and an
edited Exercise file fails `vesta exam ls`, which lists the Exams (`vesta exam ls NAME` lists the Exercises of one).

`vesta exam probe --candidate MODEL [--client exam] [--url URL] [--timeout 120]` is the one-minute check that gates an Exam.
It asks the model, through this Host's endpoint and as the Client `exam` (make it once with `vesta clients add exam
--harness other`, so telemetry marks the calls), 20 scripted single turns with a list of eight tools: 16 are due a tool
call and 4 are due plain text, one of them after a tool result. A turn is right when the model calls the tool that is due
with arguments that fit its schema and say what was asked, or answers in text where text is due, and stops. It is a
**silent stop** when the turn ends with neither text nor a call. The Probe passes with at least 90 % right turns and no
silent stop; a call written as text, arguments that are not a JSON string of an object, a reply cut at the token limit
and an engine error each count as a wrong turn. It stops asking once the floor is out of reach (a third wrong turn, or the
first silent stop), prints each turn and exits 1 on a failure: a broken chat template or tool parser shows up here
before any GPU hours go to Exercises. `MODEL` is an alias or Pool the endpoint serves; a refused request (an unknown model,
a held card, a bad key) is an error, not a failed Probe.

`vesta exam attempt --candidate MODEL [--exam main] [--exercise ID...] [--attempts 3] [--mode both] [--wall 1200] [--turns 60]
[--network] [--client exam] [--url URL] [--omp omp]` runs the Attempts of an Exam's Exercises, one at a time, through one
Harness for every model: `omp -p` with its tools, pointed at this Host's endpoint as the Client `exam`, the model forced to
`MODEL`. Each Attempt gets a new directory with a shallow clone of the Exercise's parent commit (no later history, no
remote, so no reference diff), a `HOME` and omp agent directory of its own and an environment that passes on only `PATH`
and what Go needs; the directory and any process the Harness left are removed when the Attempt ends. A wall-time cap
(`--wall`, 20 minutes) and a turn cap (`--turns`, 60) end it, and Ctrl-C cancels the run. Unless `--network` is given, the
Harness's proxy variables point at a closed port and only the endpoint is exempt, so a tool that honours them cannot
reach anything else (a first version: a process that ignores proxies is not stopped; containers come later). `--mode`
is `strict` (omp's own tool-call parser sees the model's reply as is), `forgiving` (a loopback proxy first repairs a
call's arguments given as an object, in a code fence, with a trailing comma or encoded twice, and a tool name in the
wrong case, and counts the calls it changed) or `both`, the default, which runs every Exercise in each; the gap between
them says whether a model is poor or only badly parsed. Each Attempt prints how it ended (`done`, `wall`, `turns`,
`cancelled` or `error`), its turns, tool calls and failed ones, silent stops and files changed; `--json` also carries
the diff it left, output tokens, cost and the Harness version for grading. It does not grade.

`vesta exam grade [--exam main] [--attempts FILE] [--judge MODEL] [--confirm-quota] [--force] [--check-timeout 600]
[--judge-timeout 600] [--seed N]` grades what `vesta exam attempt --json` wrote (`FILE`, or standard input). An Exercise with
a check is graded by running it: a shallow clone of the Exercise's parent commit (a new directory, the Harness's environment
with the network denied), the Attempt's diff applied except for the files the merge's tests own (the Attempt's own version of
a test file is dropped, so a test it wrote earns nothing), those test files from the merge, then the check; it passes or it
does not, a diff that no longer applies or a check over `--check-timeout` fails. An Exercise without one is graded by a
**judge**, a model of another family and another Provider than the candidate (`--judge`; a judge sharing a family word or a
Provider with any candidate is refused before anything runs), given the instructions, the reference diff and the
candidate's diff; it answers `accept`, `partial` or `fail` with a one-sentence reason as JSON. An invalid answer is asked
for once more, then the Attempt is **ungraded**: it counts as failed and is listed. An accept solves the Attempt, a partial
counts half, and an Attempt that changed nothing fails without asking the judge. When a check fails and a judge is given it
is asked too, a second opinion that catches a bad test: the check still decides, but a judge's accept on a failed check is a
**disagreement**. The output ends with the **human-check list**, the only Attempts a person needs to look at: every
disagreement, every ungraded Attempt and 3 judge-graded ones picked at random (`--seed` repeats the pick; the output names
the seed). The judge runs through `omp -p` with omp's own logins and no tools. A judge that is a Plan model spends that
Plan's quota, so it needs `--confirm-quota` and stops, as an Audition does, when the Plan is ahead of Pace (`--force`).
`--json` carries every grade, the list and the judge's cost.

## Bars: what a Pool member must show

`vesta/exams/<name>/bars.json` names the Roles an Exam is the evidence for and the bar each must clear. An Exam covers a
Role when its `bars.json` lists it or it holds a saved report for it; the first Exam (by name) that does is the Role's.

```json
{"roles": {"default": {"completion": 0.85, "silent_stops": 0.05}, "task": {}}}
```

A candidate passes when its Probe passed (at least 90 % of calls right, no silent stop in 20), its silent-stop rate is at
most `silent_stops` (default 0.05) and its completion rate is at least `completion` (default 0.85) of the reference's, the
model the Role uses now (the Pool's first member when the Harness sets none), from a fresh saved report of that Exam; the
numbers are the strict Harness mode's. Cost per solved task never excludes a model; it orders those that passed. A member
is `passed`, `failed` (the reasons are listed, and a model that fails strict and passes forgiving mode is called out: a
Dialect or chat template fix would admit it), `missing` (no saved report, or none of the reference to compare with),
`stale` (the Exam's Exercises or the candidate's launch changed since) or the `reference`. `vesta roles` and `vesta pools`
(and `--json`: `exam` on a Role, `exams` on a Pool member) show each status with its reason, and an advice line such as
`inkling solves 71 % against the reference anthropic/opus's 78 %, no quota, 31 GPU-seconds per solved task: add as last
member of pool default` for a candidate with a saved report outside the Pool, or `list inkling ahead of anthropic/opus`
when the cheapest member that passed is not first. They advise and warn only; they never edit `pools.json`.

## Write your own Exercises

`vesta exam build` finds Exercises in your history. You know better what "good" means for your code, so you can add
Exercises by hand, from a commit you point at, from a task you write, or from an omp session. Each goes through the
builder's own verification and is saved in the Exam as its next version. `vesta exam report --role ROLE --candidate MODEL --attempts FILE --grades FILE [--exam main] [--probe FILE]
[--reference MODEL] [--harness VERSION] [--remote] [--save]` makes the Exam report from the files `exam attempt --json`,
`exam grade --json` and `exam probe --json` wrote: per Harness mode the completion rate (a judge's partial counts half and
is shown apart), tool-call accuracy, silent-stop rate, median wall time (also of the solved Attempts), turns and output
tokens, and the cost per solved task, which counts every Attempt, failed ones included (infinite when nothing was solved).
Two figures, never added: the quota/API-equivalent $ (a Provider model's recorded cost; 0 for a local one, whose quota saved
is priced at `--reference` from the learned prices, as a lower bound) and, for a local model, the GPU-seconds its Deployment
served the Attempts (they run one at a time) per solved task. `--save` commits it to the Cookbook as
`vesta/exams/<exam>/reports/<role>/<model>.json`, with the Exam's hash and a digest of the candidate's recipe and launch
pin. `vesta exam reports [EXAM]` lists the saved ones; a report is `stale` when the Exam's Exercises changed or the
candidate's launch did (a new quant or engine bump).

## Online signals close the loop

An Exam predicts; the Steps Harnesses report say whether the prediction held. `vesta exam calibrate [--exam main]
[--since 7d] [--pass 0.5] [--min-steps 20] [--kept 0.6]` sets each saved report beside what the owner did with its
candidate as that report's Role: of the Steps the candidate was chosen for, the share the owner kept (not overridden, not
cancelled, not retried; [Was Vesta's choice right?](/docs/guides/pools/#was-vestas-choice-right)). A report passes the Role's bar in
`bars.json` when the report of the model it was measured against is saved too; else it passes when its Probe passed and
its better Harness mode completed at least `--pass` of the Attempts. A passed report whose member got at least
`--min-steps` Steps and had fewer than `--kept` of them kept is `contested`: `exam passed, online poor`, with the
Exercises it did not solve every time to look at first and the commands that re-run the Exam. It is never an automatic
Pool edit, and a failed Exam still only warns. Other statuses: `confirmed`, `unconfirmed` (too few Steps), `failed`,
`stale`.

`vesta exam propose [--exam main] [--since 7d]` lists the omp sessions that struggled (an override, a cancel, a retry or an
error) in a repo of the Exam, so the Exam follows what went wrong: the extension reports each call's session id and
directory with its Step. A session is `ready` when its file is on this Host, a commit from before it started exists and
the owner made a fix commit while it ran, and then prints the `vesta exam add --session` command that makes its
Exercise from the session's task, that start commit and that fix; otherwise it says what is missing. Nothing is added
until you run it.

`vesta exam add EXAM` takes exactly one entry
point (`--repo PATH` is the repository, the current directory by default):

- **A commit or a merged pull request**: `vesta exam add main --commit SHA` (or `--pr 42`, found with `gh`). The commit's
  parent is the start, its message (or the PR's title and body, with the links to its own diff taken out) the
  instructions, its diff without the test files the reference. The size, goal and kind filters of `build` do not apply:
  you chose it. `--task TEXT` replaces the instructions.
- **A task you write**: `vesta exam add main --base SHA --task 'Make the export skip empty rows'`, for work not done yet or
  not code. `--reference SHA` names the commit that does it (its diff is the reference, and a check must pass at it).
- **An omp session**: `vesta exam add main --session ID` (a unique part of the id, or the path of the session file) takes
  the session's first message as the task, the commit before the session started as the start and the last commit made
  while it ran as the reference, your own fix. `--base`, `--reference` and `--task` replace any of them; `--repo` replaces
  the directory the session ran in.

`--check COMMAND` is how an Exercise is graded by tests: with it, the check must **fail at the start (with the reference's
test files applied) and pass at the reference**, so it needs a reference commit; `{files}` stands for the reference's
test files. `--build COMMAND` must pass at the start (`go build ./...` for a Go module by default). When the check does
not hold, or there is none and the reference changed no test, a judge grades the Exercise and the command says so and
why. It prints what it verified. `--kind fix|feature|refactor|docs` replaces the guessed kind.

Adding makes a new version of the Exam (a new hash) with the Exercise in it; adding the same Exercise again changes
nothing, and another Exercise under the same id is refused. Reports compare only within one version of an Exam: an Exam
report (not built yet) records the Exam's hash, so one made before an Exercise was added reads as "older Exam version"
instead of becoming invalid. `vesta exam rm EXAM ID...` takes Exercises out the same
way (an Exam keeps at least one) and `vesta exam ls EXAM` lists them. Both commit to the Cookbook like `build` does.

The web UI's Exams view lists the Exams of the Host's Cookbook, each with its Exercises, and its **Add exercise** action
is the same for the first two entry points: pick a commit, a pull request or a task you write, give the repository's path on
the Host (it starts at the one the Exam's Exercises came from), and press Add and verify. It runs the build and the check
in a copy of the repository on the Host, which can take a few minutes, then shows what was verified and the Exam's new
version. The check and build commands run on the Host as the user running `vesta serve`, like the ones you type
at the CLI, so a browser paired with the Host can run commands there through this form.

<figure class="vesta-shot"><a href="/docs/shots/exams.png"><img class="shot" src="/docs/shots/exams.png" width="1084" height="1152" alt="The Exams view: the Exam main with its Exercises, how each is graded and where it came from, and the Add exercise form after adding a commit with a check: version 3, graded by tests, what was verified" loading="lazy" decoding="async"></a></figure>

## Run an Exam from the web UI

The Roles view's **Evidence** card shows, per Role, a row for each candidate with a saved Exam report: the Probe's result,
the completion rate, silent-stop rate, median time and cost per solved task of each Harness mode (a local model's cost is
GPU-seconds, a Provider model's API-equivalent $, never added), and a status: `fresh`, `stale` (the Exam's Exercises or the
candidate's launch changed since) or `probe failed`. A failed or stale Exam only shows; nothing refuses a Pool member.
The Audition's tallies sit under it, collapsed, as "Pairwise (optional)".

<figure class="vesta-shot"><a href="/docs/shots/evidence.png"><img class="shot" src="/docs/shots/evidence.png" width="1084" height="1080" alt="The Roles view's Evidence card: a finished run with its Attempts, and the candidates of the Role task with their Probe, completion, silent stops, median time and cost per solved task in each Harness mode, and their status" loading="lazy" decoding="async"></a></figure>

**Run an Exam** on the card does what `vesta exam probe`, `attempt`, `grade` and `report` do in a row: pick the Role, the
Exam, the candidate (an Alias or Pool this Host serves), a judge of another family (needed while any Exercise has no check),
the Attempts per Exercise and the Harness mode. One run goes at a time, because the Attempts hold the card; it needs the
Client `exam` (`vesta clients add exam --harness other`). The card shows the Probe's turns, then the Exercise and Attempt
it is on, with each Attempt's graded result as it ends (solved, partial, failed), and a Cancel that stops the Attempt on
screen and deletes its checkout. A candidate that fails the Probe ends there, with no Exercise run. A judge or a candidate
that spends a Plan's quota is refused until the box saying so is ticked, as `--confirm-quota` does on the CLI. A finished
run is kept in memory (the last eight, until a restart): **Save to Cookbook** commits its report like `vesta exam report
--save`, and **Human check** opens the list of Attempts a person should look at (the check and the judge disagree, an
invalid judge answer, and three random judge-graded ones) with the task, how each was graded, the candidate's diff and the
reference side by side.
