# Round 0: before

Dev server `-fixture trio`, the UI as it was on `main`. Every problem of Genar's screenshots reproduces:

- **Speed per request, Latest answer.** One tile per model on a Host, labelled `host · model`: the labels run into the next tile
  ("dev · anthropic/claude-opus-5-5" under "coder-3d"), the grid breaks (one tile alone on a second row), and a Provider
  model gets a tile with a huge orange "—" because Vesta has no decode speed for it. 1440 wide the page scrolls sideways;
  at 390 it is 477 wide.
- **Decode and TTFT.** Grey Provider points sit across the whole first-token chart. Colour 7 (orange, hue 50) is one
  step from the accent and 9 (brown) from it; 6 is the same teal as 1. The "shape is the Host" key is a muted caption at
  the far right.
- **VRAM over time.** 36 failed starts of one model, 13 s apart, draw 36 red triangles over 36 hollow circles: a band.
- **Recent requests.** "auto · first that fits" breaks into 2 or 3 lines, "peer-dev-peer/omp" is cut at 16 characters,
  Provider rows show "—" for tok/s, and the 20 newest rows are mostly one Provider model.
- **Rail.** A 44 px "Show" button under each Host. A Host that does not answer says "No answer" in the Host switcher,
  its rail card (twice) and its VRAM block, and the speed panel's notice names it again.

Files: `fleet-{desktop,phone}-{dark,light}.png`.
