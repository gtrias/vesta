# Pools choose subscription models too, but only the Harness that holds the Plan calls them

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

A Pool's members may now be a Provider's model through one Plan, next to Aliases, so one rule chooses every model a
Role gets: local, pay-per-token and subscription alike. llamOS never calls a subscription member and never holds its
OAuth token: the endpoint serves Local members and those whose Plan has a key (pay-per-token, Coding Plan), and for a
subscription member it only tells the Harness which model to use, through an omp extension that asks before a session
or a short request, or as a Role recommendation the user applies by hand in Claude Code and Codex. Sending a Claude Max
token through a server that is not Anthropic's breaks the subscription's terms and risks the account, and the quota
problem this solves (Max at 58 % of its week with 32 h to its reset on 2026-12-07, Codex at 100 % of its 5 h window
with 31 % of its week) is about which model each Role gets, which needs no proxy.

This widens ADR 0011 and 0012: a Pool is no longer only Aliases, and its choice no longer always ends in a forward or a
load.

## Considered options

- llamOS proxies subscriptions with the Harness's OAuth token: one place sees every call and can switch per request,
  at the price of the account.
- Pools stay Local and pay-per-token; a separate rule picks each Role's subscription model: two mechanisms competing
  for the same Role, each blind to what the other decided.
- llamOS reads each Provider's usage endpoint itself: needs the same OAuth token. omp already polls it every ~30 s into
  `usage_history` in `~/.omp/agent/agent.db`, readable with no token, and the quota is the account's, so that one
  reading includes what Claude Code and Codex spend.

## Consequences

- llamOS cannot change a subscription model in the middle of a request, only between requests, and the extension
  switches the main session only at its start, after a compaction or for a subagent: re-writing ~350k tokens of context
  into another model's prompt cache costs more quota than the switch saves.
- llamOS learns a subscription Plan's quota from omp's `usage_history`, the freshest reading in the Fleet; one older
  than 10 minutes moves no Role. That table is omp's own schema, read in one place in llamOS, until the omp extension
  reports the readings itself.
- A decision llamOS gives the extension is a Request record (Pool, member, why, Pace) that the extension completes with
  the call's tokens, time to first token and outcome, never its content, so `llos pools` covers subscription members.
- When llamOS does not answer within ~300 ms the extension uses the Role's model in omp's own config and does not ask
  again for 30 s. So choose never waits on a peer: it reads this Host's quota and the peers' last readings (kept with
  their own recording time, so staleness still applies), refreshed in the background.
- Claude Code's `~/.claude/settings.json` and Codex's `config.toml` stay the user's (ADR 0007): llamOS recommends their
  models and does not write them, until its recommendations have proven right for a few weeks.
