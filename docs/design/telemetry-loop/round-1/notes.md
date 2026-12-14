# Round 1: Local and Provider apart (layout and colour)

Critique of round 0 (the first things the eye hits): the Speed panel's hierarchy is wrong. Its figure, the big orange
tok/s, is the page's most important number and it is shown for models that have none; the Local figures are there but
under tiles that collide. Heuristics: visibility of status 2, match with the real world 1 (a "—" for a fact that
does not exist), consistency 2, aesthetic and minimalist 1. Verdict on the slop test: the Basalt look holds; the failure is
structural, not stylistic.

Changed (one category: structure of the Speed panel, plus the palette it needs):

- Latest answer is Local models only, one tile each, in an auto-fill grid with `min-width: 0`: model and colour on top,
  the Host under it with the Host's chart shape (the legend is now on the tile too), the figure, then TTFT. No label can
  reach the next tile.
- Provider calls are a table of their own under it (model, plan, calls, failed, median TTFT, tokens in/out, which Hosts
  reported them), stacked on a phone. A Provider call never gets a tok/s figure.
- The TTFT chart draws Local answers only; "Show Provider calls" adds the Provider points as open marks (off by default).
  The "Shape is the Host" key moved next to the chart title, in the secondary ink.
- Series colours 6, 7 and 9 left the orange and teal hues (sky, mint, slate); orange stays the accent's.

Critique of round 1 captures: Speed now reads. Left: the failure band, the rail's repeated "Show", "No answer" four times,
the Recent requests table (a Pool that wraps, a cut Client, no filters), a 4 px sideways scroll on a phone.

Files: `fleet-*.png`.
