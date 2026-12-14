# Round 3: Recent requests

Critique of round 2: the table is a log, not a tool. Pool chip on three lines, Client cut at 16 characters, Provider
rows dilute the Local ones (20 rows, 14 of them one Provider model), tok/s "—" on every Provider row, no way to look
for one kind of request, no detail (recognition over recall: the request id and the Pool's reason are in a tooltip).

Changed:

- Filters above the table: All, Local, Provider, a Host and a Pool (including "No Pool"). Each Host keeps its newest 200
  requests; the table shows 20 and "Show 20 more".
- Pool column: the Pool's name as a link to its Pools section and the reason in a word beside it ("loaded", "first fit",
  "most context"), on one line; the title has the reason in full and a Provider member's Plan state.
- Client: a request a peer forwarded reads "omp via dev-peer"; the full name stays in the title and the detail.
- Provider rows: an open mark, the model, the plan or Provider as a chip, and a dim "—" for tok/s with a tooltip that says
  why.
- Each row's time is a button that opens the row: request id (selectable), Client, the Pool's decision, tokens, the speeds,
  the call.
- The stacked layout for the Fleet's table starts under 1030 px (its columns need more than the single Host's table).

Critique of round 3 captures: nothing major left in the table. Left: the idle Host's chart is as tall as a busy one
(wasted height), a phone page still scrolls 4 px sideways, the phone's six-row VRAM readout per Host.

Files: `fleet-*.png`.
