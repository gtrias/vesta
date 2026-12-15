# Fleet Telemetry loop and the Pools view

Part 1 (the Fleet Telemetry screen) and Part 2 (the Pools view). The maintainer's live screenshots of Fleet
(this Host on a 5090, a peer on a 3090, a third Host not answering, 1H) showed a Telemetry screen that stopped
being readable once Harnesses sent many Provider calls through Pools. The loop reproduced it in the dev server and
changed one category per round, inside direction B (Basalt): no new palette, type or components; the same hairlines, mono
labels and orange figure.

## How it was captured

`scripts/uicheck.sh`'s dev server, `-fixture trio` (this Host `dev`, a peer `dev-peer`, `dev-down` that does not
answer; `internal/ui/devserver/busy.go` adds ~90 Provider calls an hour, Local answers a Pool chose for each reason from
three Clients, one run of 36 failed starts and a Client forwarded by a peer). `node docs/design/telemetry-loop/capture.mjs
PAIR_URL OUT_DIR` writes `NAME-{desktop,phone}-{dark,light}.png` at 1440 and 390 wide.

| Folder | State |
|---|---|
| `round-0/` | before: the UI as it was, on the busy fixture (reproduces every problem the maintainer listed) |
| `round-1/` | Local and Provider apart, tiles that cannot overlap, palette off the accent's hue |
| `round-2/` | repeated failures as one marker, the rail's Host head, one "did not answer" |
| `round-3/` | Recent requests: filters, Pool column, Client, row detail |
| `round-4/` | polish: idle Hosts' short charts, no sideways scroll, stacking breakpoint, readout columns |
| `final/` | the end state of this branch: the Fleet and single-Host Telemetry (before in `before/`), and the Pools view |
| `pools-mock.md` | the quick mockup and the decision for Part 2 |

## About the critiques

The critique of each round is `$impeccable critique`'s method (a design review against the product register, Nielsen's
heuristics, the cognitive-load checklist and the AI-slop and product-slop tests) written down in each round's
`notes.md`. The two assessments were not run in separate sub-agents (this work ran alone); the deterministic detector
(`npx impeccable`) reads static HTML only, so it could not see the JS-drawn screens: on `index.html` it reports
5 `cramped-padding` warnings before and 7 after, all of them the `.card` and `.seg` rules that direction B restyles as open
sections and underlined tabs (the 2 new ones are the Pools tab and the requests filter, which are the Models tab's `.seg`).
They are false positives, as the 5 before were.
