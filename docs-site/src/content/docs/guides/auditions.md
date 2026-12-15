---
title: "Auditions"
description: "Blind comparisons of a candidate model with the model a Role uses now, on that Role's own past requests."
sidebar:
  order: 7
editUrl: false
---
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

