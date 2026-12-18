// Charts: the VRAM area chart with event markers and claim shading, the two
// per-request speed charts, and their readouts. uPlot is a classic global,
// loaded before this module.
/* global uPlot */
import { get } from "./api.js";
import { DEDICATED, hostMemory, isUnified } from "./memory.js";
import { colorKey, colorOf, colorVar } from "./colors.js";
import { GIB, WINDOW_SECONDS, axisLabels, esc, gib, num, percent, stamp, unixSec } from "./format.js";

const $ = (id) => document.getElementById(id);
const VRAM_HEIGHT = 220;
const SPEED_HEIGHT = 150;
const REQUEST_CAP = 5000; // as GET /requests?window= at most returns
const LIVE = new Set(["ready", "starting", "drained"]); // as the Fleet view's rail

// MARKERS maps event kinds to a shape, fill and palette colour. Other kinds are not drawn.
const MARKERS = {
  requested: { shape: "circle", fill: false, color: "fg2" },
  ready: { shape: "circle", fill: true, color: "success" },
  drained: { shape: "diamond", fill: true, color: "warn" },
  stopped: { shape: "diamond", fill: true, color: "muted" },
  failed: { shape: "triangle", fill: true, color: "danger" },
  claim_started: { shape: "square", fill: true, color: "warn" },
  claim_ended: { shape: "square", fill: false, color: "warn" },
  gpu_lost: { shape: "triangle", fill: true, color: "danger" },
  gpu_back: { shape: "circle", fill: false, color: "success" },
  gpu_unusable: { shape: "triangle", fill: true, color: "danger" },
  gpu_usable: { shape: "circle", fill: false, color: "success" },
};

// st is the chart state. Times are unix seconds; VRAM values are bytes.
const st = {
  win: "1h",
  models: [],
  modelKey: null,
  rows: [], // VRAM rows, ascending: {t, used, total, dep, label}
  events: [], // {id, t, kind}, ascending
  requests: [], // StoredRequest objects, ascending by id
  failed: false, // the last window load failed
  hover: null, // hovered VRAM row index
  pinnedT: null, // pinned VRAM row time, or null for latest
  vram: null,
  tps: null,
  ttft: null,
};

const toGiB = (bytes) => (bytes == null ? null : bytes / GIB);
const g = (bytes) => (bytes == null ? "—" : gib(bytes));
const nowSec = () => Math.floor(Date.now() / 1000);
const MIN_SPAN = 300; // seconds: the narrowest time axis, so one sample does not stretch it over years

// timeRange is the x range for data spanning lo..hi. Narrower than minSpan (one sample, or a few seconds) it shows the
// last minSpan seconds up to a little past hi; with no data (lo or hi missing) it shows fallback.
export function timeRange(lo, hi, fallback, minSpan = MIN_SPAN) {
  if (lo == null || hi == null) return fallback;
  if (hi - lo >= minSpan) return [lo, hi];
  return [hi - minSpan, hi + minSpan * 0.05];
}
// xRange reads the span from the data itself: for a lone sample uPlot hands the range function a span of years.
const xRange = (u, lo, hi) => {
  const xs = u.data[0] || [];
  return xs.length ? timeRange(xs[0], xs[xs.length - 1], null) : timeRange(lo, hi, [windowStart(), nowSec()]);
};
const windowStart = () => nowSec() - WINDOW_SECONDS[st.win];
const modelLabel = (i) => (st.models[i] ? st.models[i].alias || st.models[i].name : "—");
const ro = (k, v) => `<div><div class="ro-k">${k}</div><div class="ro-val">${v}</div></div>`;

// modelIndex returns the status-order index of the model a label names (alias or
// recipe name), or -1.
export function modelIndex(models, label) {
  if (!label) return -1;
  return models.findIndex((m) => m.alias === label || m.name === label);
}

// heldTotal is what the Deployments hold: the sum of each one's share while a Group shares the card (holdings, by
// Deployment name), else the one Deployment's.
function heldTotal(holdings, alone) {
  return holdings ? Object.values(holdings).reduce((a, b) => a + b, 0) : alone;
}

// seriesRows turns a /series reply (columns, unix seconds) into rows: VRAM in bytes plus the host metrics the tooltip
// and the readout show.
export function seriesRows(series) {
  const col = (name, i) => (series[name] || [])[i] ?? null;
  return series.t.map((t, i) => ({
    t,
    used: series.vram_used[i],
    total: series.vram_total[i],
    dep: heldTotal(col("holdings", i), series.deployment_vram[i]),
    held: col("holdings", i),
    label: (series.deployment || [])[i] || "",
    power: col("power_w", i),
    temp: col("temp_c", i),
    load: col("util_pct", i),
    ram: col("ram_used", i),
    ramTotal: col("ram_total", i),
  }));
}

// sampleRow turns a live sample into the same row shape.
export function sampleRow(sample) {
  return {
    t: unixSec(sample.at),
    used: sample.vram_used,
    total: sample.vram_total,
    dep: heldTotal(sample.holdings, sample.deployment_vram),
    held: sample.holdings ?? null,
    label: sample.deployment || "",
    power: sample.power_w ?? null,
    temp: sample.temp_c ?? null,
    load: sample.util_pct ?? null,
    ram: sample.ram_used ?? null,
    ramTotal: sample.ram_total ?? null,
  };
}

// vramData builds the uPlot columns in GiB: x, used, card total, then one column per model in models order.
export function vramData(rows, models) {
  const cols = [[], [], [], ...models.map(() => [])];
  for (const r of rows) {
    const idx = modelIndex(models, r.label);
    cols[0].push(r.t);
    cols[1].push(toGiB(r.used));
    cols[2].push(toGiB(r.total));
    for (let i = 0; i < models.length; i++) {
      // While a Group shares the card each member has its own share (r.held, by Deployment name).
      const share = r.held ? r.held[models[i].name] : i === idx ? r.dep : undefined;
      cols[3 + i].push(share == null ? null : toGiB(share));
    }
  }
  return cols;
}

// claimSpans pairs claim_started with claim_ended; an open claim runs to nowSecValue.
export function claimSpans(events, nowSecValue) {
  const spans = [];
  let open = null;
  for (const ev of events) {
    if (ev.kind === "claim_started" && open === null) {
      open = ev.t;
    } else if (ev.kind === "claim_ended" && open !== null) {
      spans.push({ from: open, to: ev.t });
      open = null;
    }
  }
  if (open !== null) spans.push({ from: open, to: nowSecValue });
  return spans;
}

// markerFor returns the marker spec for an event kind, or null.
export function markerFor(kind) {
  return MARKERS[kind] ?? null;
}

// EVENT_LABELS names each marker kind in words, for the text list of events and the Fleet's too.
const EVENT_LABELS = {
  requested: "Start requested",
  ready: "Ready",
  drained: "Drained",
  stopped: "Stopped",
  failed: "Failure",
  claim_started: "Game started",
  claim_ended: "Game ended",
  gpu_lost: "GPU lost",
  gpu_back: "GPU back",
  gpu_unusable: "GPU unusable",
  gpu_usable: "GPU usable",
};


// A run of failed starts (a Harness retrying a Start that cannot fit, every few seconds) would stack into a band of
// triangles. markerGroups puts each run of GROUP_MIN or more failures with no more than gap seconds between them into
// one group; every other event stays a group of one. A start request that falls inside a failure group is one of its
// retries and is left out.
const GROUPED = new Set(["failed"]);
const GROUP_MIN = 3;

// groupGap is how far apart two failures of one run may be in window win: a hundred and twentieth of the window, 30 s at least.
export const groupGap = (win) => Math.max(30, WINDOW_SECONDS[win] / 120);

export function markerGroups(events, gap) {
  const out = [];
  let run = null; // the open failure group: events of other kinds between its failures do not end it
  for (const ev of events) {
    if (GROUPED.has(ev.kind) && run && ev.t - run.t1 <= gap) {
      run.t1 = ev.t;
      run.n++;
      run.events.push(ev);
      continue;
    }
    const g = { kind: ev.kind, t: ev.t, t0: ev.t, t1: ev.t, n: 1, events: [ev] };
    out.push(g);
    if (GROUPED.has(ev.kind)) run = g;
  }
  // A run of fewer than GROUP_MIN failures is its failures again.
  const spread = out.flatMap((g) => (g.n > 1 && g.n < GROUP_MIN
    ? g.events.map((ev) => ({ kind: ev.kind, t: ev.t, t0: ev.t, t1: ev.t, n: 1, events: [ev] })) : [g]));
  const runs = spread.filter((g) => GROUPED.has(g.kind) && g.n >= GROUP_MIN);
  return spread.filter((g) => !(g.kind === "requested" && runs.some((r) => g.t >= r.t0 - 5 && g.t <= r.t1))).sort((a, b) => a.t0 - b.t0);
}

// groupText says one marker group in words: "36 failures, 00:34 to 00:42: coder-3d, oom".
export function groupText(g, win) {
  const what = g.events.flatMap((e) => [e.deployment, e.cause].filter(Boolean));
  const detail = [...new Set(what)].join(", ");
  const label = EVENT_LABELS[g.kind] ?? g.kind;
  if (g.n === 1) return `${label} ${stamp(g.t, win)}${detail ? `: ${detail}` : ""}`;
  return `${g.n} ${g.kind === "failed" ? "failures" : `${label} events`}, ${stamp(g.t0, win)} to ${stamp(g.t1, win)}${detail ? `: ${detail}` : ""}`;
}

// failureNote is the line under a chart that says the failures in it: the newest runs of two or more, in words ("3
// failures" is more useful than three triangles), or "" when there is none.
export function failureNote(groups, win, n = 3) {
  return groups.filter((g) => g.kind === "failed" && g.n > 1).slice(-n).reverse().map((g) => groupText(g, win)).join("; ");
}

// drawMarkers draws marker groups on a uPlot chart at baseline y: a lone event as its shape; a run as a bar over its
// span with one shape over the middle of it and "×n" above it.
export function drawMarkers(u, groups, y, r, p) {
  const dpr = window.devicePixelRatio || 1;
  const { min, max } = u.scales.x;
  const ctx = u.ctx;
  for (const g of groups) {
    const m = markerFor(g.kind);
    if (!m || g.t1 < min || g.t0 > max) continue;
    if (g.n === 1) {
      drawShape(ctx, u.valToPos(g.t, "x", true), y, r, m, p[m.color]);
      continue;
    }
    const x0 = u.valToPos(Math.max(g.t0, min), "x", true);
    const x1 = u.valToPos(Math.min(g.t1, max), "x", true);
    ctx.save();
    ctx.globalAlpha = 0.45;
    ctx.fillStyle = p[m.color];
    ctx.fillRect(x0 - r / 2, y - r / 2, Math.max(x1 - x0, 0) + r, r);
    ctx.restore();
    drawShape(ctx, (x0 + x1) / 2, y, r * 1.15, m, p[m.color]);
    ctx.save();
    ctx.fillStyle = p.fg2;
    ctx.font = `700 ${12 * dpr}px ui-monospace, monospace`;
    ctx.textAlign = "center";
    ctx.textBaseline = "alphabetic";
    ctx.fillText(`×${g.n}`, (x0 + x1) / 2, y - r * 1.9);
    ctx.restore();
  }
}

// attachMarkerTip gives the plot of u the native tooltip of the group under the pointer in its bottom strip, where the
// markers are. groupsOf and winOf are read on each move, since both change while the chart lives.
export function attachMarkerTip(u, groupsOf, winOf) {
  u.over.addEventListener("mousemove", (e) => {
    let hit = null;
    if (e.offsetY > u.over.clientHeight - 26) {
      for (const g of groupsOf()) {
        const x0 = u.valToPos(g.t0, "x");
        const x1 = u.valToPos(g.t1, "x");
        if (markerFor(g.kind) && e.offsetX >= x0 - 8 && e.offsetX <= x1 + 8) hit = g;
      }
    }
    const text = hit ? groupText(hit, winOf()) : "";
    if (u.over.title !== text) u.over.title = text;
  });
}

// eventLines writes the newest n events of a window (ascending by t) as text, newest first, for the screen reader
// list that stands in for the markers: "10:02:11 Ready". Kinds without a marker are left out.
export function eventLines(events, win, n = 8) {
  const named = events.filter((e) => EVENT_LABELS[e.kind]);
  return named.slice(-n).reverse().map((e) => `${stamp(e.t, win)} ${EVENT_LABELS[e.kind]}`);
}

// eventsHTML is that list's items; with no event it says so.
export function eventsHTML(events, win) {
  const lines = eventLines(events, win);
  return lines.length ? lines.map((l) => `<li>${esc(l)}</li>`).join("") : "<li>No events in this window.</li>";
}

// vramSummary is the VRAM chart's text alternative: how many samples, over what time, the latest and the peak.
export function vramSummary(rows, win, title = "VRAM over time") {
  if (!rows.length) return `${title}: no samples in this window.`;
  const last = rows.at(-1);
  const peak = rows.reduce((m, r) => Math.max(m, r.used ?? 0), 0);
  return `${title}: ${rows.length} samples from ${stamp(rows[0].t, win)} to ${stamp(last.t, win)}. ` +
    `Latest ${g(last.used)} of ${g(last.total)} GiB used; peak ${gib(peak)} GiB.`;
}

// speedSummary is a speed chart's text alternative. cols is the uPlot columns (x, then one per name): per name with a
// point, how many, their range and the latest.
export function speedSummary(title, cols, names, unit, digits) {
  const parts = [];
  names.forEach((name, i) => {
    const vals = (cols[i + 1] || []).filter((v) => v != null);
    if (!vals.length) return;
    const lo = Math.min(...vals);
    const hi = Math.max(...vals);
    parts.push(`${name}: ${vals.length} request${vals.length === 1 ? "" : "s"}, ${lo.toFixed(digits)} to ${hi.toFixed(digits)} ${unit}, ` +
      `latest ${vals.at(-1).toFixed(digits)}`);
  });
  return parts.length ? `${title}: ${parts.join("; ")}.` : `${title}: no points in this window.`;
}

// rowText is one VRAM row said in words, for a chart's slider value while the keyboard walks it.
export function rowText(row, win) {
  if (row.used == null) return `${stamp(row.t, win)}: no sample`;
  return `${stamp(row.t, win)}: ${g(row.used)} of ${g(row.total)} GiB used, models ${g(row.dep)}${row.label ? ` (${row.label})` : ""}, other ${otherFree(row).other}`;
}

// sliderState is what a VRAM chart's slider says: it moves along the rows (0 to the last), and its value text is row i
// said in words, led by "Pinned" while the readout is pinned. i past the rows is the latest; no rows say so.
export function sliderState(rows, win, i, pinned = false) {
  if (!rows.length) return { min: 0, max: 0, now: 0, text: "No samples in this window" };
  const now = Math.min(Math.max(i, 0), rows.length - 1);
  return { min: 0, max: rows.length - 1, now, text: `${pinned ? "Pinned, " : ""}${rowText(rows[now], win)}` };
}

// setSlider writes a sliderState on el, an element with role=slider, touching only what changed.
export function setSlider(el, s) {
  for (const [name, value] of [["aria-valuemin", s.min], ["aria-valuemax", s.max], ["aria-valuenow", s.now], ["aria-valuetext", s.text]]) {
    if (el.getAttribute(name) !== String(value)) el.setAttribute(name, String(value));
  }
}

// setText writes text into el only when it changed, so a screen reader reading it is not cut off.
export function setText(el, text) {
  if (el.textContent !== text) el.textContent = text;
}

// keyIndex is the row a chart key moves to: i is the current row (null for the latest), n the number of rows. Left and
// right step one row, PageUp and PageDown ten, Home and End go to the ends. Null for any other key or no rows.
export function keyIndex(key, i, n) {
  if (n <= 0) return null;
  const last = n - 1;
  const cur = i ?? last;
  switch (key) {
    case "ArrowLeft": return Math.max(0, cur - 1);
    case "ArrowRight": return Math.min(last, cur + 1);
    case "PageUp": return Math.max(0, cur - 10);
    case "PageDown": return Math.min(last, cur + 10);
    case "Home": return 0;
    case "End": return last;
    default: return null;
  }
}

// setHTML writes html into el only when it changed, so a screen reader reading the list is not cut off by the
// refresh every sample brings.
const written = new WeakMap();
export function setHTML(el, html) {
  if (written.get(el) === html) return;
  written.set(el, html);
  el.innerHTML = html;
}

function requestModel(models, r) {
  const i = modelIndex(models, r.deployment);
  return i >= 0 ? i : modelIndex(models, r.recipe);
}

// speedRows builds the speed columns from OK requests since sinceSec, in time order (uPlot needs x ascending; ids are
// not, when Hosts or seeds write out of order): x, then one tps and one ttft column per model in models order.
// Requests of no model are left out.
export function speedRows(requests, models, sinceSec) {
  const cols = { x: [], tps: models.map(() => []), ttft: models.map(() => []) };
  const ordered = requests.map((r) => [unixSec(r.at), r]).sort((a, b) => a[0] - b[0] || a[1].id - b[1].id);
  for (const [at, r] of ordered) {
    if (r.outcome !== "ok" || at < sinceSec) continue;
    const idx = requestModel(models, r);
    if (idx < 0) continue;
    const tps = r.decode_tps > 0 ? r.decode_tps : null;
    const ttft = r.ttft_ms > 0 ? r.ttft_ms / 1000 : null;
    cols.x.push(at);
    for (let i = 0; i < models.length; i++) {
      cols.tps[i].push(i === idx ? tps : null);
      cols.ttft[i].push(i === idx ? ttft : null);
    }
  }
  return cols;
}

function speedColumns(cols, metric) {
  return [cols.x, ...cols[metric]];
}

// shownModels is the indexes, in models order, of the models the legends and the speed readout name: those running,
// and those with VRAM or an OK answer since sinceSec.
export function shownModels(models, rows, requests, sinceSec) {
  const shown = new Set();
  models.forEach((m, i) => LIVE.has(m.state) && shown.add(i));
  for (const r of rows) {
    const i = r.t >= sinceSec ? modelIndex(models, r.label) : -1;
    if (i >= 0) shown.add(i);
  }
  for (const r of requests) {
    const i = r.outcome === "ok" && unixSec(r.at) >= sinceSec ? requestModel(models, r) : -1;
    if (i >= 0) shown.add(i);
  }
  return [...shown].sort((a, b) => a - b);
}

// palette resolves the theme's chart colours. The Fleet view uses it too, with the helpers exported below.
export function palette() {
  const style = getComputedStyle(document.documentElement);
  const v = (name) => style.getPropertyValue(name).trim();
  return {
    inkling: v("--series-inkling"),
    coder: v("--series-coder"),
    other: v("--series-other"),
    muted: v("--muted"),
    fg2: v("--fg-2"),
    grid: v("--border-soft"),
    success: v("--success"),
    warn: v("--warn"),
    danger: v("--danger"),
  };
}

export const mix = (colour, pct) => `color-mix(in oklch, ${colour} ${pct}%, transparent)`;

export function axes(p) {
  const base = {
    stroke: p.muted,
    grid: { stroke: p.grid, width: 1 },
    ticks: { stroke: p.grid, width: 1 },
    font: "12px system-ui, sans-serif",
  };
  return [{ ...base, values: (u, splits, axis, space, incr) => axisLabels(splits, incr) }, { ...base, size: 52 }];
}

function cardGiB() {
  return toGiB(st.rows.at(-1)?.total) ?? 0;
}

function shadeClaims(u) {
  const spans = claimSpans(st.events, nowSec());
  const { ctx, bbox } = u;
  ctx.fillStyle = mix(palette().warn, 14);
  for (const s of spans) {
    const x0 = u.valToPos(Math.max(s.from, u.scales.x.min), "x", true);
    const x1 = u.valToPos(Math.min(s.to, u.scales.x.max), "x", true);
    if (x1 > x0) ctx.fillRect(x0, bbox.top, x1 - x0, bbox.height);
  }
}

export function drawShape(ctx, x, y, r, m, colour) {
  ctx.beginPath();
  switch (m.shape) {
    case "circle":
      ctx.arc(x, y, r, 0, Math.PI * 2);
      break;
    case "square":
      ctx.rect(x - r, y - r, 2 * r, 2 * r);
      break;
    case "diamond":
      ctx.moveTo(x, y - 1.3 * r);
      ctx.lineTo(x + 1.3 * r, y);
      ctx.lineTo(x, y + 1.3 * r);
      ctx.lineTo(x - 1.3 * r, y);
      ctx.closePath();
      break;
    case "triangle":
      ctx.moveTo(x, y - 1.2 * r);
      ctx.lineTo(x + 1.2 * r, y + r);
      ctx.lineTo(x - 1.2 * r, y + r);
      ctx.closePath();
      break;
    default:
      return;
  }
  ctx.strokeStyle = colour;
  ctx.lineWidth = 1.5 * (window.devicePixelRatio || 1);
  if (m.fill) {
    ctx.fillStyle = colour;
    ctx.fill();
  }
  ctx.stroke();
}

function markEvents(u) {
  const { bbox } = u;
  const dpr = window.devicePixelRatio || 1;
  const p = palette();
  const y = bbox.top + bbox.height - 9 * dpr;
  const r = 4 * dpr;
  drawMarkers(u, markerGroups(st.events, groupGap(st.win)), y, r, p);
}

// pinnedMark is the time to draw the pin's vertical line at: the pinned time when a row of the window has it and it is
// inside [min, max], else null (nothing pinned, or the row left the window).
export function pinnedMark(rows, pinnedT, min, max) {
  if (pinnedT == null || pinnedT < min || pinnedT > max) return null;
  return rows.some((r) => r.t === pinnedT) ? pinnedT : null;
}

// markPin draws a vertical line through the pinned time, so the readout's time stays visible on the chart once the
// mouse has left it.
function markPin(u) {
  const t = pinnedMark(st.rows, st.pinnedT, u.scales.x.min, u.scales.x.max);
  if (t == null) return;
  const { ctx, bbox } = u;
  const dpr = window.devicePixelRatio || 1;
  const x = Math.round(u.valToPos(t, "x", true));
  ctx.save();
  ctx.strokeStyle = palette().fg2;
  ctx.lineWidth = 1.5 * dpr;
  ctx.beginPath();
  ctx.moveTo(x, bbox.top);
  ctx.lineTo(x, bbox.top + bbox.height);
  ctx.stroke();
  ctx.restore();
}

// otherFree is the VRAM no model holds and the VRAM left over: "—" where the row has no sample to work them out from
// (a gap in the history), not a zero that reads as "nothing free".
function otherFree(row) {
  const known = row.used != null;
  return {
    other: known ? gib(Math.max(0, row.used - (row.dep ?? 0))) : "—",
    free: known && row.total != null ? gib(Math.max(0, row.total - row.used)) : "—",
  };
}

export function vramReadout(row, mem = DEDICATED) {
  const { other, free } = otherFree(row);
  return [
    ro("Used", `${g(row.used)} <small>/ ${g(row.total)} GiB</small>`),
    ro("Models", `${g(row.dep)} <small>GiB</small>`),
    ro("Other", `${other} <small>GiB</small>`),
    ro("Free", `${free} <small>GiB</small>`),
    ro("GPU power", `${num(row.power)} <small>W</small>`),
    ro("Temp", `${num(row.temp)} <small>°C</small>`),
    ro("Load", `${num(row.load)}<small>%</small>`),
    ro(isUnified(mem) ? "RAM (shared)" : "Host RAM", `${g(row.ram)} <small>/ ${g(row.ramTotal)} GiB</small>`),
  ].join("");
}

// tipText is the tooltip body for one row: VRAM split, then GPU power, temperature, load and host RAM.
function tipText(row) {
  const { other } = otherFree(row);
  return (
    `<b>${esc(stamp(row.t, st.win))}</b><br>` +
    `${esc(g(row.used))} / ${esc(g(row.total))} GiB · models ${esc(g(row.dep))} · other ${esc(other)}<br>` +
    `${esc(num(row.power))} W · ${esc(num(row.temp))} °C · ${esc(percent(row.load))} · RAM ${esc(g(row.ram))} GiB`
  );
}

function renderVramReadout() {
  const latest = st.rows.at(-1);
  const pinned = st.pinnedT == null ? null : (st.rows.find((r) => r.t === st.pinnedT) ?? null);
  const row = pinned ?? (st.hover == null ? latest : st.rows[st.hover]) ?? null;
  $("vram-ro").innerHTML = row ? vramReadout(row, hostMemory()) : "";
  $("vram-when").textContent = !row ? "—" : !pinned && row === latest ? "Latest" : stamp(row.t, st.win);
  $("vram-reset").hidden = !pinned;
}

function togglePin() {
  const row = st.hover == null ? null : st.rows[st.hover];
  if (!row) return;
  st.pinnedT = st.pinnedT === row.t ? null : row.t;
  renderVramReadout();
  st.vram?.redraw(false);
}

// showTip draws the tooltip for the hovered row and the readout under it.
function showTip(u) {
  const row = st.hover == null ? null : st.rows[st.hover];
  const tip = $("vram-tip");
  tip.hidden = !row;
  if (row) {
    tip.innerHTML = tipText(row);
    tip.style.left = `${Math.min(Math.max(u.cursor.left ?? 0, 70), u.width - 70)}px`;
  }
  renderVramReadout();
}

function onVramCursor(u) {
  st.hover = u.cursor.idx ?? null;
  showTip(u);
  if (document.activeElement !== $("vram-chart")) syncSlider();
}

// syncSlider puts the VRAM chart's slider on the row the readout shows: the pinned row, the hovered one or the latest.
function syncSlider() {
  const pinned = st.pinnedT == null ? -1 : st.rows.findIndex((r) => r.t === st.pinnedT);
  const i = pinned >= 0 ? pinned : (st.hover ?? st.rows.length - 1);
  setSlider($("vram-chart"), st.failed ? sliderState([], st.win, 0) : sliderState(st.rows, st.win, i, pinned >= 0));
}

// hoverRow puts the crosshair, tooltip and readout on row i, as the mouse would. uPlot picks the row by pixel, which
// can be a neighbour when a pixel spans several rows, so the row is set after the cursor moved.
function hoverRow(i) {
  const u = st.vram;
  const row = st.rows[i];
  if (!u || !row) return;
  u.setCursor({ left: u.valToPos(row.t, "x"), top: 0 });
  st.hover = i;
  if (st.pinnedT != null) st.pinnedT = row.t; // a pinned chart moves its pin with the keys
  showTip(u);
  if (st.pinnedT != null) u.redraw(false);
  syncSlider();
}

// onVramKey is the chart's keyboard: left and right (PageUp, PageDown, Home, End) move along the samples, Enter or
// Space pins the readout to the row, Escape lifts the pin.
function onVramKey(event) {
  if (event.ctrlKey || event.metaKey || event.altKey || !st.rows.length) return;
  if (event.key === "Enter" || event.key === " ") {
    event.preventDefault();
    if (st.hover == null) hoverRow(st.rows.length - 1);
    togglePin();
    syncSlider();
    return;
  }
  if (event.key === "Escape" && st.pinnedT != null) {
    event.preventDefault();
    st.pinnedT = null;
    renderVramReadout();
    st.vram?.redraw(false);
    syncSlider();
    return;
  }
  const pinned = st.pinnedT == null ? -1 : st.rows.findIndex((r) => r.t === st.pinnedT);
  const i = keyIndex(event.key, pinned >= 0 ? pinned : st.hover, st.rows.length);
  if (i == null) return;
  event.preventDefault();
  hoverRow(i);
}

// paintAlternatives writes the charts' text alternatives: each chart's summary and the list of events.
function paintAlternatives(cols) {
  const none = (title) => `${title}: no data for this window.`;
  const names = st.models.map((_, i) => modelLabel(i));
  const over = `${hostMemory().label} over time`;
  setText($("vram-summary"), st.failed ? none(over) : vramSummary(st.rows, st.win, over));
  if (document.activeElement !== $("vram-chart")) syncSlider(); // a focused chart keeps its value while samples arrive
  $("tps-chart").setAttribute("aria-label", st.failed ? none("Decode speed per request")
    : speedSummary("Decode speed per request", speedColumns(cols, "tps"), names, "tokens per second", 1));
  $("ttft-chart").setAttribute("aria-label", st.failed ? none("Time to first token per request")
    : speedSummary("Time to first token per request", speedColumns(cols, "ttft"), names, "seconds", 2));
  setHTML($("vram-events"), eventsHTML(st.events, st.win));
  const note = failureNote(markerGroups(st.events, groupGap(st.win)), st.win);
  $("vram-fails").hidden = !note;
  setText($("vram-fails"), note);
}

function renderSpeedReadout(since, shown) {
  const latest = new Map();
  for (const r of st.requests) {
    if (r.outcome !== "ok" || unixSec(r.at) < since) continue;
    const i = requestModel(st.models, r);
    if (i >= 0) latest.set(i, r);
  }
  $("speed-ro").innerHTML = shown
    .map((i) => {
      const r = latest.get(i);
      if (!r) return ro(esc(modelLabel(i)), "—");
      const tps = r.decode_tps > 0 ? r.decode_tps.toFixed(1) : "—";
      const ttft = r.ttft_ms > 0 ? (r.ttft_ms / 1000).toFixed(2) : "—";
      return ro(esc(modelLabel(i)), speedValue(tps, ttft));
    })
    .join("");
}

// speedValue is a speed readout's value: the decode speed, then the TTFT, each unit kept with its number. A wrap falls
// between the two, so no separator is left at a line's end.
export function speedValue(tps, ttft) {
  return `${tps} <small><span class="nw">tok/s</span>&emsp;<span class="nw">TTFT ${ttft} s</span></small>`;
}

// ttftState says why the TTFT chart has no point: no finished request in the window, or none that measured a first token.
export function ttftState(cols) {
  if (!cols.x.length) return "No finished requests in this window.";
  return cols.ttft.some((col) => col.some((v) => v !== null)) ? null : "No time to first token measured in this window.";
}

function setState(id, text) {
  const el = $(id);
  el.hidden = !text;
  el.textContent = text ?? "";
}

function legendHTML(shown, swatch) {
  return shown
    .map((i) => `<span><i class="${swatch}" style="background:${colorVar(modelLabel(i))}"></i>${esc(modelLabel(i))}</span>`)
    .join("");
}

function paintLegends(shown) {
  $("vram-legend").innerHTML =
    `${legendHTML(shown, "sw")}<span><i class="sw" style="background:var(--series-other)"></i>Other processes</span>`;
  $("speed-legend").innerHTML = legendHTML(shown, "sw round");
}

function buildVram() {
  const p = palette();
  const el = $("vram-chart");
  return new uPlot(
    {
      width: el.clientWidth || 320,
      height: VRAM_HEIGHT,
      legend: { show: false },
      cursor: { drag: { x: false, y: false }, points: { show: false }, sync: { key: "vram" } },
      scales: {
        x: { time: true, range: xRange },
        y: { range: (u, lo, hi) => [0, Math.max(cardGiB(), hi || 0, 1)] },
      },
      axes: axes(p),
      series: [
        {},
        { label: "used", stroke: p.other, width: 1.5, fill: mix(p.other, 18), points: { show: (u, si, i0, i1) => i0 === i1, size: 6, fill: p.other } }, // a lone sample has no line, so it is a dot
        { label: "card", stroke: p.muted, width: 1, dash: [6, 4], points: { show: false } },
        ...st.models.map((_, i) => {
          const c = colorOf(modelLabel(i));
          return { label: modelLabel(i), stroke: c, width: 1.5, fill: mix(c, 32), spanGaps: true, points: { show: false } };
        }),
      ],
      hooks: {
        ready: [(u) => u.over.addEventListener("click", togglePin), (u) => attachMarkerTip(u, () => markerGroups(st.events, groupGap(st.win)), () => st.win)],
        drawClear: [shadeClaims],
        draw: [markEvents, markPin],
        setCursor: [onVramCursor],
      },
    },
    vramData(st.rows, st.models),
    el,
  );
}

function buildSpeed(id, metric, yScale) {
  const p = palette();
  const el = $(id);
  return new uPlot(
    {
      width: el.clientWidth || 320,
      height: SPEED_HEIGHT,
      legend: { show: false },
      cursor: { points: { show: false }, sync: { key: "speed" } },
      scales: { x: { time: true, range: xRange }, y: yScale },
      axes: axes(p),
      series: [
        {},
        ...st.models.map((_, i) => {
          const c = colorOf(modelLabel(i));
          return { label: modelLabel(i), stroke: c, width: 0, points: { show: true, size: 6, stroke: c, fill: c } };
        }),
      ],
    },
    speedColumns(speedRows(st.requests, st.models, windowStart()), metric),
    el,
  );
}

function redraw() {
  if (!st.vram) return;
  const since = windowStart();
  st.rows = st.rows.filter((r) => r.t >= since);
  st.events = st.events.filter((e) => e.t >= since);
  const cols = speedRows(st.requests, st.models, since);
  st.vram.setData(vramData(st.rows, st.models));
  st.tps.setData(speedColumns(cols, "tps"));
  st.ttft.setData(speedColumns(cols, "ttft"));
  setState("vram-state", st.failed ? "No data for this window." : st.rows.length ? null : "No samples in this window yet.");
  setState("speed-state", st.failed ? "No data for this window." : cols.x.length ? null : "No finished requests in this window.");
  setState("ttft-state", st.failed ? "No data for this window." : ttftState(cols));
  const shown = shownModels(st.models, st.rows, st.requests, since);
  paintLegends(shown);
  renderVramReadout();
  renderSpeedReadout(since, shown);
  paintAlternatives(cols);
}

function rebuild() {
  st.vram?.destroy();
  st.tps?.destroy();
  st.ttft?.destroy();
  st.vram = buildVram();
  st.tps = buildSpeed("tps-chart", "tps", {});
  st.ttft = buildSpeed("ttft-chart", "ttft", { distr: 3, log: 10 });
  redraw();
}

// restyleCharts draws the charts again after a theme change: they take their colours when they are built.
export function restyleCharts() {
  if (st.vram) rebuild();
}

function resizeCharts() {
  const sizes = [
    [st.vram, "vram-chart", VRAM_HEIGHT],
    [st.tps, "tps-chart", SPEED_HEIGHT],
    [st.ttft, "ttft-chart", SPEED_HEIGHT],
  ];
  for (const [chart, id, height] of sizes) {
    const width = $(id).clientWidth;
    if (chart && width > 0 && chart.width !== width) chart.setSize({ width, height });
  }
}

// initCharts wires the pin reset and resizing. The charts are built by setModels. A ResizeObserver (not a window
// resize listener) sizes them, because they can be built while the app view is still hidden (width 0) and must grow
// to their container as soon as it is shown.
export function initCharts() {
  $("vram-reset").addEventListener("click", () => {
    st.pinnedT = null;
    renderVramReadout();
    st.vram?.redraw(false);
    syncSlider();
  });
  const vramEl = $("vram-chart");
  vramEl.addEventListener("keydown", onVramKey);
  vramEl.addEventListener("focus", syncSlider);
  vramEl.addEventListener("blur", () => {
    st.vram?.setCursor({ left: -10, top: -10 });
    syncSlider();
  });
  const observer = new ResizeObserver(resizeCharts);
  for (const id of ["vram-chart", "tps-chart", "ttft-chart"]) observer.observe($(id));
}

// setModels takes the status models in order: each is drawn in its alias's colour, and the legends name those running
// or with data in the window. The charts are rebuilt only when the set of models or the colour map changes.
export function setModels(models) {
  st.models = models;
  const key = `${models.map((m) => `${m.alias}=${m.name}`).join("|")}#${colorKey()}`;
  if (key !== st.modelKey || !st.vram) {
    st.modelKey = key;
    rebuild();
  } else {
    redraw();
  }
}

// fetchWindow reads the series, events and answers of a window, as the server sends them.
export async function fetchWindow(win) {
  const [series, events, requests] = await Promise.all([
    get(`/series?window=${win}`),
    get(`/events?window=${win}`),
    get(`/requests?window=${win}`),
  ]);
  return { series, events, requests };
}

// eventOf is a stored event as the charts keep it: its time in seconds and, for the tooltips, what it was about.
function eventOf(ev) {
  const model = st.models.find((m) => m.name === ev.deployment);
  return { id: ev.id, t: unixSec(ev.at), kind: ev.kind, deployment: model?.alias || ev.deployment || "", cause: ev.cause || "" };
}

// applyWindow draws what fetchWindow read for win.
export function applyWindow(win, data) {
  st.win = win;
  st.pinnedT = null;
  st.rows = seriesRows(data.series);
  st.events = data.events.map(eventOf).sort((a, b) => a.t - b.t || a.id - b.id);
  st.requests = data.requests.slice().sort((a, b) => a.id - b.id);
  st.failed = false;
  redraw();
  syncSlider();
}

// failWindow shows "No data for this window" for a window that could not be read.
export function failWindow(win) {
  st.win = win;
  st.pinnedT = null;
  st.rows = [];
  st.events = [];
  st.failed = true;
  redraw();
  syncSlider();
}

// addSample appends a live telemetry sample to the VRAM series. The stream resends the newest sample every 2 s even
// when nothing new was sampled, so a sample with the time of the last row is dropped.
export function addSample(sample) {
  const row = sampleRow(sample);
  if (st.rows.length && st.rows.at(-1).t >= row.t) return;
  st.rows.push(row);
  redraw();
}

// addEvent appends a live lifecycle or claim event as a marker.
export function addEvent(ev) {
  if (st.events.some((e) => e.id === ev.id)) return;
  st.events.push(eventOf(ev));
  redraw();
}

// addRequest appends a finished request, ignoring duplicates.
export function addRequest(req) {
  if (st.requests.some((r) => r.id === req.id)) return;
  st.requests.push(req);
  if (st.requests.length > REQUEST_CAP) st.requests.shift();
  redraw();
}
