# Round 2: failures, rail, one notice

Critique of round 1: the VRAM panel still has an unreadable band of 36 stacked triangles and circles (visibility of
status 2: a run of identical events carries one fact, "it kept failing", and shows it as noise). The rail repeats a 44 px
Show button per Host (flexibility 2, minimalist 2) and a Host that does not answer says so four times.

Changed:

- A run of three or more failures (no more than max(30 s, window/120) apart) is one marker: a bar over its span, one
  triangle over its middle and "×36" over it. The start requests that failed with it are not drawn. A line under the chart
  says it in words ("36 failures, 01:13:03 to 01:20:38: coder-3d, oom"), and the bar's native tooltip says the same. Two
  failures stay two markers. The single Host's chart uses the same code.
- The rail card's head is the one button that shows the Host (name, chip, "This Host" or "via X", status, a chevron).
  No second button; the body is the VRAM bar and what runs. "Live · 1 s" and "No answer" appear once, in the head; the
  body of a Host that does not answer says when it last did.
- The Speed panel's amber pill is one muted line: "The charts leave out dev-down."

Critique of round 2 captures: the Telemetry panels are now good. The Recent requests table is the weakest part left.

Files: `fleet-*.png`.
