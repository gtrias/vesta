import { test } from "node:test";
import assert from "node:assert/strict";
import { claimSpans, eventLines, failureNote, groupGap, groupText, keyIndex, markerFor, markerGroups, modelIndex, pinnedMark, rowText, seriesRows, sliderState, shownModels, speedRows, speedSummary, speedValue, timeRange, ttftState, vramData, vramReadout, vramSummary } from "../assets/charts.js";

const GIB = 1024 ** 3;
const AT0 = "2026-12-01T10:00:00Z";
const AT5 = "2026-12-01T10:00:05Z";
const AT9 = "2026-12-01T10:00:09Z";
const T0 = Date.parse(AT0) / 1000;
const MODELS = [
  { alias: "inkling", name: "inkling-2-mini.basalt.256k", state: "stopped" },
  { alias: "coder-3d", name: "inkling-2-mini-3d-coder.llama.cpp.64k", state: "stopped" },
  { alias: "qwen4", name: "qwen4-35b-a3b.llama.cpp", state: "ready" },
];

test("modelIndex matches an alias or a recipe name, else -1", () => {
  assert.equal(modelIndex(MODELS, "coder-3d"), 1);
  assert.equal(modelIndex(MODELS, "inkling-2-mini.basalt.256k"), 0);
  assert.equal(modelIndex(MODELS, ""), -1);
  assert.equal(modelIndex(MODELS, "other"), -1);
});

test("seriesRows turns the columnar reply into rows, keeps nulls and carries the host metrics", () => {
  const rows = seriesRows({
    t: [100, 101],
    vram_used: [GIB, null],
    vram_total: [32 * GIB, 32 * GIB],
    deployment_vram: [GIB, 0],
    deployment: ["inkling", ""],
    power_w: [71, null],
    temp_c: [41, null],
    util_pct: [2, null],
    ram_used: [20 * GIB, null],
    ram_total: [64 * GIB, null],
  });
  assert.deepEqual(rows, [
    { t: 100, used: GIB, total: 32 * GIB, dep: GIB, held: null, label: "inkling", power: 71, temp: 41, load: 2, ram: 20 * GIB, ramTotal: 64 * GIB },
    { t: 101, used: null, total: 32 * GIB, dep: 0, held: null, label: "", power: null, temp: null, load: null, ram: null, ramTotal: null },
  ]);
});

test("vramData fills one column per model, past the second too, and leaves unknown labels out", () => {
  const rows = [
    { t: 100, used: 2 * GIB, total: 32 * GIB, dep: GIB, label: "inkling" },
    { t: 101, used: null, total: 32 * GIB, dep: 3 * GIB, label: "coder-3d" },
    { t: 102, used: GIB, total: 32 * GIB, dep: GIB, label: "unknown" },
    { t: 103, used: 30 * GIB, total: 32 * GIB, dep: 28 * GIB, label: "qwen4-35b-a3b.llama.cpp" },
  ];
  assert.deepEqual(vramData(rows, MODELS), [
    [100, 101, 102, 103],
    [2, null, 1, 30],
    [32, 32, 32, 32],
    [1, null, null, null],
    [null, 3, null, null],
    [null, null, null, 28],
  ]);
});

test("claimSpans pairs claim_started with claim_ended and closes an open claim at now", () => {
  const events = [
    { t: 10, kind: "requested" },
    { t: 20, kind: "claim_started" },
    { t: 30, kind: "claim_ended" },
    { t: 40, kind: "claim_started" },
  ];
  assert.deepEqual(claimSpans(events, 50), [
    { from: 20, to: 30 },
    { from: 40, to: 50 },
  ]);
});

test("markerFor maps failed to a filled triangle and ignores unknown kinds", () => {
  assert.deepEqual(markerFor("failed"), { shape: "triangle", fill: true, color: "danger" });
  assert.equal(markerFor("bogus"), null);
});

const REQS = [
  { id: 1, at: AT0, outcome: "ok", deployment: "inkling", recipe: "x", decode_tps: 40, ttft_ms: 500 },
  { id: 2, at: AT5, outcome: "error", deployment: "coder-3d", recipe: "", decode_tps: 0, ttft_ms: 0 },
  {
    id: 3,
    at: AT9,
    outcome: "ok",
    deployment: "",
    recipe: "inkling-2-mini-3d-coder.llama.cpp.64k",
    decode_tps: 0,
    ttft_ms: 2000,
  },
];

test("speedRows keeps OK requests, matches by alias or recipe, and converts TTFT to seconds", () => {
  assert.deepEqual(speedRows(REQS, MODELS, 0), {
    x: [T0, T0 + 9],
    tps: [[40, null], [null, null], [null, null]],
    ttft: [[0.5, null], [null, 2], [null, null]],
  });
});

test("speedRows drops requests before the window start", () => {
  assert.deepEqual(speedRows(REQS, MODELS, T0 + 1), {
    x: [T0 + 9],
    tps: [[null], [null], [null]],
    ttft: [[null], [2], [null]],
  });
});

test("speedRows plots a model past the second in status order", () => {
  const q = { id: 4, at: AT5, outcome: "ok", deployment: "qwen4-35b-a3b.llama.cpp", recipe: "", decode_tps: 130, ttft_ms: 1000 };
  assert.deepEqual(speedRows([q], MODELS, 0), { x: [T0 + 5], tps: [[null], [null], [130]], ttft: [[null], [null], [1]] });
});

test("speedRows orders by time, not by id", () => {
  const late = { id: 1, at: AT9, deployment: "inkling-2-mini.basalt.256k", outcome: "ok", decode_tps: 50, ttft_ms: 100 };
  const early = { id: 2, at: AT0, deployment: "inkling-2-mini.basalt.256k", outcome: "ok", decode_tps: 60, ttft_ms: 100 };
  assert.deepEqual(speedRows([late, early], MODELS, 0).x, [T0, T0 + 9]);
});

test("shownModels names running models and those with VRAM or an OK answer in the window", () => {
  assert.deepEqual(shownModels(MODELS, [], [], 0), [2]);
  assert.deepEqual(shownModels(MODELS, [], REQS, 0), [0, 1, 2]);
  assert.deepEqual(shownModels(MODELS, [], REQS, T0 + 1), [1, 2]);
  assert.deepEqual(shownModels(MODELS, [{ t: T0, label: "inkling" }], [], T0 + 1), [2]);
  assert.deepEqual(shownModels(MODELS, [{ t: T0 + 1, label: "inkling" }], [], T0 + 1), [0, 2]);
});

test("timeRange keeps a wide span and widens a lone sample to a few minutes, not years", () => {
  const fallback = [0, 3600];
  assert.deepEqual(timeRange(1000, 2000, fallback), [1000, 2000]);
  assert.deepEqual(timeRange(5000, 5000, fallback, 300), [4700, 5015]);
  assert.deepEqual(timeRange(5000, 5100, fallback, 300), [4800, 5115]);
  assert.deepEqual(timeRange(null, null, fallback), fallback);
});

test("ttftState says why the TTFT chart is empty, or nothing when it has a point", () => {
  assert.equal(ttftState({ x: [], tps: [], ttft: [] }), "No finished requests in this window.");
  assert.match(ttftState({ x: [1], tps: [[10]], ttft: [[null]] }), /No time to first token measured/);
  assert.equal(ttftState({ x: [1], tps: [[10]], ttft: [[0.3]] }), null);
});

test("pinnedMark gives the pinned time while its row is in the window, else nothing", () => {
  const rows = [{ t: 10 }, { t: 20 }, { t: 30 }];
  assert.equal(pinnedMark(rows, 20, 0, 40), 20);
  assert.equal(pinnedMark(rows, null, 0, 40), null);
  assert.equal(pinnedMark(rows, 25, 0, 40), null);
  assert.equal(pinnedMark(rows, 10, 15, 40), null);
  assert.equal(pinnedMark([], 10, 0, 40), null);
});

test("keyIndex walks the rows: one step, ten, the ends; the latest is where an unset row starts", () => {
  assert.equal(keyIndex("ArrowLeft", null, 5), 3);
  assert.equal(keyIndex("ArrowRight", null, 5), 4);
  assert.equal(keyIndex("ArrowLeft", 0, 5), 0);
  assert.equal(keyIndex("ArrowRight", 2, 5), 3);
  assert.equal(keyIndex("PageUp", 12, 30), 2);
  assert.equal(keyIndex("PageDown", 25, 30), 29);
  assert.equal(keyIndex("Home", 3, 5), 0);
  assert.equal(keyIndex("End", 3, 5), 4);
  assert.equal(keyIndex("a", 3, 5), null);
  assert.equal(keyIndex("ArrowLeft", null, 0), null);
});

test("eventLines lists the newest events first, in words, and leaves out kinds with no marker", () => {
  const events = [
    { t: T0, kind: "requested" },
    { t: T0 + 1, kind: "other" },
    { t: T0 + 5, kind: "ready" },
    { t: T0 + 9, kind: "claim_started" },
  ];
  const lines = eventLines(events, "1h");
  assert.equal(lines.length, 3);
  assert.match(lines[0], /Game started$/);
  assert.match(lines[1], /Ready$/);
  assert.match(lines[2], /Start requested$/);
  assert.equal(eventLines(events, "1h", 1).length, 1);
});

test("vramSummary says the sample count, the latest and the peak; an empty window says so", () => {
  const rows = [
    { t: T0, used: 4 * GIB, total: 32 * GIB },
    { t: T0 + 5, used: 20 * GIB, total: 32 * GIB },
    { t: T0 + 9, used: 10 * GIB, total: 32 * GIB },
  ];
  const text = vramSummary(rows, "1h");
  assert.match(text, /3 samples/);
  assert.ok(text.includes("Latest 10.0 of 32.0 GiB used; peak 20.0 GiB."));
  assert.equal(vramSummary([], "1h"), "VRAM over time: no samples in this window.");
  assert.ok(vramSummary(rows, "1h", "beta VRAM over time").startsWith("beta VRAM over time: 3 samples"));
});

test("speedSummary names each series with points and skips the empty ones", () => {
  const cols = [[1, 2, 3], [10, null, 30], [null, null, null], [null, 5, null]];
  const text = speedSummary("Decode", cols, ["a", "b", "c"], "tokens per second", 1);
  assert.equal(text, "Decode: a: 2 requests, 10.0 to 30.0 tokens per second, latest 30.0; c: 1 request, 5.0 to 5.0 tokens per second, latest 5.0.");
  assert.equal(speedSummary("Decode", [[], []], ["a"], "s", 1), "Decode: no points in this window.");
});

test("rowText reads a VRAM row with its time, the used share and the model that held it", () => {
  const text = rowText({ t: T0, used: 12 * GIB, total: 32 * GIB, dep: 10 * GIB, label: "inkling" }, "1h");
  assert.match(text, /12\.0 of 32\.0 GiB used, models 10\.0 \(inkling\), other 2\.0$/);
});

test("a row with no sample says so: no zero Other or Free, in the readout or in words", () => {
  const gap = { t: T0, used: null, total: null, dep: null, label: "", power: null, temp: null, load: null, ram: null, ramTotal: null };
  const html = vramReadout(gap);
  assert.ok(html.includes("Other</div><div class=\"ro-val\">— <small>GiB") && html.includes("Free</div><div class=\"ro-val\">— <small>GiB"), html);
  assert.doesNotMatch(html, /0\.0 <small>GiB/);
  assert.match(rowText(gap, "1h"), /: no sample$/);
  const real = vramReadout({ ...gap, used: 12 * GIB, total: 32 * GIB, dep: 10 * GIB });
  assert.ok(real.includes("2.0 <small>GiB") && real.includes("20.0 <small>GiB"), real);
});

test("speedValue keeps each unit with its number and has no separator to strand at a line end", () => {
  const html = speedValue("74.0", "0.45");
  assert.ok(html.includes('<span class="nw">tok/s</span>') && html.includes('<span class="nw">TTFT 0.45 s</span>'));
  assert.ok(!html.includes("·"));
});

test("sliderState walks the rows, says the row at i, leads with Pinned, clamps i and says so with no rows", () => {
  const rows = [0, 5, 10].map((d) => ({ t: T0 + d, used: 12 * GIB, total: 32 * GIB, dep: 10 * GIB, label: "inkling" }));
  const at = sliderState(rows, "1h", 1);
  assert.deepEqual([at.min, at.max, at.now], [0, 2, 1]);
  assert.equal(at.text, rowText(rows[1], "1h"));
  assert.equal(sliderState(rows, "1h", 1, true).text, `Pinned, ${rowText(rows[1], "1h")}`);
  assert.equal(sliderState(rows, "1h", 9).now, 2);
  assert.deepEqual(sliderState([], "1h", 0), { min: 0, max: 0, now: 0, text: "No samples in this window" });
});

test("repeated failures become one group with a count; the starts that failed with them are left out", () => {
  const ev = (id, t, kind, extra = {}) => ({ id, t, kind, deployment: "coder-3d", cause: kind === "failed" ? "oom" : "client:omp", ...extra });
  const events = [ev(1, 100, "ready", { cause: "start" })];
  for (let i = 0; i < 5; i++) events.push(ev(10 + 2 * i, 200 + 13 * i, "requested"), ev(11 + 2 * i, 202 + 13 * i, "failed"));
  events.push(ev(30, 900, "failed"), ev(31, 910, "stopped"));
  const gap = groupGap("1h");
  assert.equal(gap, 30);
  const groups = markerGroups(events, gap);
  assert.deepEqual(groups.map((g) => [g.kind, g.n]), [["ready", 1], ["failed", 5], ["failed", 1], ["stopped", 1]], "five failures are one group; its five starts are gone; a failure far later stands alone");
  const run = groups[1];
  assert.deepEqual([run.t0, run.t1], [202, 254]);
  assert.match(groupText(run, "1h"), /^5 failures, .* to .*: coder-3d, oom$/);
  assert.match(groupText(groups[2], "1h"), /^Failure .*: coder-3d, oom$/);
  assert.match(failureNote(groups, "1h"), /^5 failures, .* to .*: coder-3d, oom$/, "only a run of two or more is said under the chart");
  assert.equal(failureNote([groups[2]], "1h"), "");
});

test("two failures are two markers, and the starts between interleaved events do not end a run", () => {
  const ev = (id, t, kind) => ({ id, t, kind, deployment: "", cause: "" });
  assert.deepEqual(markerGroups([ev(1, 10, "failed"), ev(2, 20, "failed")], 30).map((g) => g.n), [1, 1]);
  const run = markerGroups([ev(1, 10, "failed"), ev(2, 15, "ready"), ev(3, 20, "failed"), ev(4, 30, "failed")], 30);
  assert.deepEqual(run.map((g) => [g.kind, g.n]), [["failed", 3], ["ready", 1]]);
  assert.equal(groupGap("24h"), 720);
});

test("while a Group shares the card every member gets its own share, and the models total is their sum", () => {
  const rows = seriesRows({
    t: [100, 101],
    vram_used: [10 * GIB, 6 * GIB],
    vram_total: [32 * GIB, 32 * GIB],
    deployment_vram: [3 * GIB, 4 * GIB],
    deployment: ["inkling", "inkling"],
    holdings: [{ "inkling-2-mini.basalt.256k": 3 * GIB, "inkling-2-mini-3d-coder.llama.cpp.64k": 2 * GIB }, null],
  });
  assert.equal(rows[0].dep, 5 * GIB);
  assert.equal(rows[1].dep, 4 * GIB);
  const cols = vramData(rows, MODELS);
  assert.deepEqual(cols[3], [3, 4]);
  assert.deepEqual(cols[4], [2, null]);
});
