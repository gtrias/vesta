# Web UI redesign mockups

Kata r4bk. Every screen of the web UI mocked up at 1440 and 390 px wide, dark and light. Two directions were drawn (A, Instrument Panel refined; B, Basalt). **Genar chose B (Basalt)**; A is dropped and its files removed. What he likes most: the Host selector at the top, the left rail, the charts and colours, the tabs and the time-range (days) selector at the top. B is implemented in `internal/ui/assets` (kata issue linked to r4bk).

B: persimmon orange accent (#fd5b08, as on the getvesta.app landing and basaltllm.com), mono uppercase labels and headers, heavy system sans titles, 40 px+ tok/s figures, open sections divided by hairlines over contour lines. DESIGN.md's One Signal Rule changes its hue from blue to orange.

Generated with OpenDesign on vicuna (project `vesta-ui-redesign`, see `scripts/landing/landing.mjs`). `src/` holds the source and the briefs. The mockup renders one screen chosen by `?screen=ID&theme=dark|light`: `src/b.html?screen=models&theme=light`. Regenerate the images with `node docs/design/ui-redesign/export.mjs`; the baseline is captured from the dev server with `capture-before.mjs`.

Not implemented: Replay (kata g04v; room is left in the Recipe row), the Clients screen (its data was invented and the control API does not give it) and the read-only peer view (a proposal only).

Data in the mockups is the dev fixture's, with the landing's Host aliases (alpaca, vicuna, guanaco). Figures are illustrative.

## Screens

Images below are 1440 wide, dark. Every screen also exists in light and at 390 wide: change `desktop-dark` in the file name to `phone-dark`, `desktop-light` or `phone-light`.

### Telemetry

| Before | B |
|---|---|
| ![before](before/telemetry-desktop-dark.png) | ![B](b/telemetry-desktop-dark.png) |

**What changed and why.** The rail was a stack of unrelated boxes and the charts sat in three equal panels. The rail merges the rail into one column (VRAM figure first, Deployments, Outside vesta, the single call to action, Clients link), make the VRAM and tok/s figures the largest type on the page and tighten Recent requests into hairline rows. Phone shows a one-line VRAM summary behind the rail toggle.

B makes tok/s and VRAM orange display figures over contour lines.

Phone and light: [phone](b/telemetry-phone-dark.png), [light](b/telemetry-desktop-light.png), [phone light](b/telemetry-phone-light.png), [before phone](before/telemetry-phone-dark.png).

### Models

| Before | B |
|---|---|
| ![before](before/models-desktop-dark.png) | ![B](b/models-desktop-dark.png) |

**What changed and why.** The Models page was a list plus a table soup. Now: a ranked list with one row per model (rank, colour, intelligence bar), the selected model's strip, then Recipes per Host with the decode figure as the hero of each row. Replay sits as a text button in the Recipe row action cell, only on rows that have a measurement.

Replay is an orange underlined text button, as on Basalt.

Phone and light: [phone](b/models-phone-dark.png), [light](b/models-desktop-light.png), [phone light](b/models-phone-light.png), [before phone](before/models-phone-dark.png).

### Replay dialog (new, kata g04v)

| Before | B |
|---|---|
| none (new) | ![B](b/replay-desktop-dark.png) |

**What changed and why.** Opens from a Recipe row. Types a fixed answer at the measured decode speed after the TTFT pause, live tok/s and token counter, Replay again, and the permanent source note: measured by Vesta, from how many answers, which day, not live model output.

No baseline: new feature.

Phone and light: [phone](b/replay-phone-dark.png), [light](b/replay-desktop-light.png), [phone light](b/replay-phone-light.png).

### Draft editor

| Before | B |
|---|---|
| ![before](before/models-draft-desktop-dark.png) | ![B](b/draft-desktop-dark.png) |

**What changed and why.** The editor was a form under a table. Now one panel: field grid with default underneath and a change marker, live argv preview in mono with changed tokens highlighted, Save Draft as the one primary action.

Changed fields are marked in orange.

Phone and light: [phone](b/draft-phone-dark.png), [light](b/draft-desktop-light.png), [phone light](b/draft-phone-light.png), [before phone](before/models-draft-phone-dark.png).

### Roles

| Before | B |
|---|---|
| ![before](before/roles-desktop-dark.png) | ![B](b/roles-desktop-dark.png) |

**What changed and why.** Plans and Roles are two tables with consistent headers, state words next to every lamp, and the files that declare them named in the empty state.

B uses mono uppercase headers and open sections.

Phone and light: [phone](b/roles-phone-dark.png), [light](b/roles-desktop-light.png), [phone light](b/roles-phone-light.png), [before phone](before/roles-phone-dark.png).

### Fleet

| Before | B |
|---|---|
| ![before](before/fleet-desktop-dark.png) | ![B](b/fleet-desktop-dark.png) |

**What changed and why.** One row per Host with its VRAM share and state, a fleet-wide speed chart, and the combined request log with a Host column.

Open sections over the contours.

Phone and light: [phone](b/fleet-phone-dark.png), [light](b/fleet-desktop-light.png), [phone light](b/fleet-phone-light.png), [before phone](before/fleet-phone-dark.png).

### Host switcher

| Before | B |
|---|---|
| ![before](before/host-switcher-desktop-dark.png) | ![B](b/host-switcher-desktop-dark.png) |

**What changed and why.** Fleet first, then each Host with an up or down dot and a word for a peer that does not answer. Opens over Telemetry.

Larger rows (44 px), Host facts (card, VRAM) in the list.

Phone and light: [phone](b/host-switcher-phone-dark.png), [light](b/host-switcher-desktop-light.png), [phone light](b/host-switcher-phone-light.png), [before phone](before/host-switcher-phone-dark.png).

### Peer Host

| Before | B |
|---|---|
| ![before](before/peer-desktop-dark.png) | ![B](b/peer-desktop-dark.png) |

**What changed and why.** A lock note says which Host is shown (a peer, numbers measured on it). The mockup shows it read-only with Start dimmed; that is a design proposal to check against the Fleet forwarding, which today can start a model on a peer from Models.

The same layout as this Host, with a peer badge.

Phone and light: [phone](b/peer-phone-dark.png), [light](b/peer-desktop-light.png), [phone light](b/peer-phone-light.png), [before phone](before/peer-phone-dark.png).

### Host down (error)

| Before | B |
|---|---|
| ![before](before/host-down-desktop-dark.png) | ![B](b/host-down-desktop-dark.png) |

**What changed and why.** A centred message with the reason, the last time the Host answered and a Back to this Host button, instead of a bare heading.

Red is used for the reason box only.

Phone and light: [phone](b/host-down-phone-dark.png), [light](b/host-down-desktop-light.png), [phone light](b/host-down-phone-light.png), [before phone](before/host-down-phone-dark.png).

### A game holds the GPU

| Before | B |
|---|---|
| ![before](before/claimed-desktop-dark.png) | ![B](b/claimed-desktop-dark.png) |

**What changed and why.** Amber banner, Deployments paused, and the call to action becomes Release the GPU.

Amber at 9 % tint with a full outline, per DESIGN.md (no side stripe).

Phone and light: [phone](b/claimed-phone-dark.png), [light](b/claimed-desktop-light.png), [phone light](b/claimed-phone-light.png), [before phone](before/claimed-phone-dark.png).

### Failed start (error)

| Before | B |
|---|---|
| none (new) | ![B](b/start-failed-desktop-dark.png) |

**What changed and why.** A red reason box on the Deployment with the verdict and the next command.

No baseline screenshot: the dev server cannot produce it on demand.

Phone and light: [phone](b/start-failed-phone-dark.png), [light](b/start-failed-desktop-light.png), [phone light](b/start-failed-phone-light.png).

### Pairing

| Before | B |
|---|---|
| ![before](before/pair-desktop-dark.png) | ![B](b/pair-desktop-dark.png) |

**What changed and why.** The unpaired page says what it is waiting for and shows the command to run on the Host.

B adds the contour background and the display wordmark.

Phone and light: [phone](b/pair-phone-dark.png), [light](b/pair-desktop-light.png), [phone light](b/pair-phone-light.png), [before phone](before/pair-phone-dark.png).

### Clients (paired browsers, new)

| Before | B |
|---|---|
| none (new) | ![B](b/clients-desktop-dark.png) |

**What changed and why.** A small panel linked from the rail: paired browsers with name, last seen and Revoke. The current UI has no such screen; the names, times and key fingerprints in the mockup are invented, and the control API may not expose them.

No baseline: new surface, to be checked against the control API before implementation.

Phone and light: [phone](b/clients-phone-dark.png), [light](b/clients-desktop-light.png), [phone light](b/clients-phone-light.png).

### Empty: Telemetry

| Before | B |
|---|---|
| ![before](before/empty-telemetry-desktop-dark.png) | ![B](b/empty-telemetry-desktop-dark.png) |

**What changed and why.** Says what appears here and when.

Same copy as today, set as a quiet panel.

Phone and light: [phone](b/empty-telemetry-phone-dark.png), [light](b/empty-telemetry-desktop-light.png), [phone light](b/empty-telemetry-phone-light.png), [before phone](before/empty-telemetry-phone-dark.png).

### Empty: Models

| Before | B |
|---|---|
| ![before](before/empty-models-desktop-dark.png) | ![B](b/empty-models-desktop-dark.png) |

**What changed and why.** Says there are no models and points at `vesta host check`.

Command shown in a mono block.

Phone and light: [phone](b/empty-models-phone-dark.png), [light](b/empty-models-desktop-light.png), [phone light](b/empty-models-phone-light.png), [before phone](before/empty-models-phone-dark.png).

### Empty: Roles

| Before | B |
|---|---|
| ![before](before/empty-roles-desktop-dark.png) | ![B](b/empty-roles-desktop-dark.png) |

**What changed and why.** Names `vesta/plans.json` and `vesta/roles.json`.

Two panels, one per file.

Phone and light: [phone](b/empty-roles-phone-dark.png), [light](b/empty-roles-desktop-light.png), [phone light](b/empty-roles-phone-light.png), [before phone](before/empty-roles-phone-dark.png).

## Where Replay sits

In Models, in the Recipe table, as a text button left of Edit and Start, on every Recipe row that has a measurement (measured by Vesta, else a lab proof). No measurement, no button. It opens the Replay dialog; the same dialog is the one for the landing's `vesta fit` figures. See "Replay dialog" above.
