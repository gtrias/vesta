# Round 4: polish

Critique of round 3: density and rhythm. An idle Host's VRAM chart is 170 px of flat line (96 px now when no model held its
card in the window). On a phone a Host's eight readouts took six rows (three columns, 14 px now); a `.table-wrap` with a
negative margin made the page 4 px wider than the screen (margin removed; verified no element passes 390 px at 390, and the
Fleet table does not scroll sideways at 1440); the Tokens header wrapped (nowrap); "×36" was too small (12 px bold, above
the bar). Duplicate `#fs-ro` rules from the old readout were removed.

Critique of round 4 captures (my heuristic estimate: about 33 of 40, against about 22 of 40 for round 0): no major issue left. Minor and
left alone on purpose: the Host selector at the top and the rail both show each Host's state (two places for one fact
is the Host switcher's job, from the first Basalt pass); the Latest answer tiles show nothing for a Local model that
answered nothing in the window.

Files: `fleet-*.png`.
