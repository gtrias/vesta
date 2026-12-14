import { test } from "node:test";
import assert from "node:assert/strict";
import { actionFor, again, catalogNotice, causeText, freeMode, keptLabels, meterParts, stateView, unitText } from "../assets/sidebar.js";

const GB = 1024 ** 3;

test("stateView labels a ready model as Running", () => {
  assert.deepEqual(stateView({ state: "ready" }, 0), { label: "Running", tone: "ok" });
});

test("stateView counts the seconds a model has been starting", () => {
  const model = { state: "starting", since: "2026-12-01T10:00:00Z" };
  assert.deepEqual(stateView(model, 1796119200 + 12), { label: "Starting · 12 s", tone: "info" });
});

test("stateView maps drained, failed and stopped", () => {
  assert.deepEqual(stateView({ state: "drained" }, 0), { label: "Draining", tone: "warn" });
  assert.deepEqual(stateView({ state: "failed" }, 0), { label: "Failed", tone: "bad" });
  assert.deepEqual(stateView({ state: "stopped" }, 0), { label: "Stopped", tone: "" });
});

test("actionFor offers Stop while running or starting, Start when stopped or failed, none while draining", () => {
  assert.equal(actionFor({ state: "ready" }), "stop");
  assert.equal(actionFor({ state: "starting" }), "stop");
  assert.equal(actionFor({ state: "stopped" }), "start");
  assert.equal(actionFor({ state: "failed" }), "start");
  assert.equal(actionFor({ state: "drained" }), "none");
});

test("actionFor disables Start while the cards are held, but still offers Stop", () => {
  assert.equal(actionFor({ state: "stopped" }, true), "held");
  assert.equal(actionFor({ state: "failed" }, true), "held");
  assert.equal(actionFor({ state: "ready" }, true), "stop");
});

test("freeMode is release while held, free while something runs, none otherwise", () => {
  assert.equal(freeMode({ held: true, models: [] }), "release");
  assert.equal(freeMode({ held: false, models: [{ state: "ready" }] }), "free");
  assert.equal(freeMode({ held: false, models: [{ state: "stopped" }] }), "none");
});

test("meterParts splits used VRAM into vesta models, other processes and free", () => {
  const p = meterParts({ vram_used: 30 * GB, vram_total: 32 * GB, deployment_vram: 20 * GB });
  assert.equal(p.model, 20 * GB);
  assert.equal(p.other, 10 * GB);
  assert.equal(p.free, 2 * GB);
  assert.equal(p.modelPct, 62.5);
  assert.equal(p.otherPct, 31.25);
});

test("meterParts clamps the model share to the used total", () => {
  const p = meterParts({ vram_used: 10 * GB, vram_total: 32 * GB, deployment_vram: 20 * GB });
  assert.equal(p.model, 10 * GB);
  assert.equal(p.other, 0);
});

test("meterParts returns null when the card total is unknown", () => {
  assert.equal(meterParts({ vram_used: 1, vram_total: 0, deployment_vram: 0 }), null);
});

test("causeText puts a failure's cause token in words", () => {
  assert.equal(causeText("start"), "Could not start");
  assert.equal(causeText("oom"), "Ran out of GPU memory");
  assert.equal(causeText("timeout"), "Not ready in time");
  assert.equal(causeText("gpu-lost"), "A GPU fell off the bus");
  assert.equal(causeText("gpu-unusable"), "The GPU driver does not work");
  assert.equal(causeText("stop"), "The engine would not stop");
  assert.equal(causeText("switch"), "Another model took the card");
  assert.equal(causeText("claim:steam-game"), "A claim (steam-game) took the cards");
  assert.equal(causeText("exit:137"), "Engine exited with code 137");
  assert.equal(causeText("exit:0"), "Engine stopped");
  assert.equal(causeText(""), "Failed");
  assert.equal(causeText("something-new"), "something-new");
});

test("again asks for a tap on a touch screen and a click elsewhere", () => {
  assert.equal(again(true), "Tap again");
  assert.equal(again(false), "Click again");
});

test("catalogNotice is null while nothing is refused", () => {
  assert.equal(catalogNotice(null), null);
  assert.equal(catalogNotice(undefined), null);
});

test("catalogNotice shows the first problem, counts the rest and says what is served", () => {
  const notice = catalogNotice({
    error: "cookbook check failed: alias \"ghost\" points at nothing\nalias \"x\" points at nothing",
    serving: "the last good Catalog (cookbook 1a2b3c4)",
  });
  assert.equal(notice.title, "Cookbook refused");
  assert.match(notice.detail, /^cookbook check failed: alias "ghost" points at nothing \(and 1 more\)\./);
  assert.match(notice.detail, /Serving the last good Catalog \(cookbook 1a2b3c4\)\./);
  assert.match(notice.detail, /vesta cookbook check/);
});

test("actionFor disables Start while a unit is pinned with Keep, held stays stronger, and Stop still shows", () => {
  assert.equal(actionFor({ state: "stopped" }, false, true), "kept");
  assert.equal(actionFor({ state: "failed" }, false, true), "kept");
  assert.equal(actionFor({ state: "stopped" }, true, true), "held");
  assert.equal(actionFor({ state: "ready" }, false, true), "stop");
});

test("keptLabels names the pinned units, and an absent units list names none", () => {
  const units = [
    { unit: "idol-demo.service", active: true, kept: { unit: "idol-demo.service", at: "2026-12-01T10:00:00Z", until: null, note: "" } },
    { unit: "other.service", active: false, kept: null },
  ];
  assert.deepEqual(keptLabels(units), ["idol-demo"]);
  assert.deepEqual(keptLabels(undefined), []);
});

test("unitText says a pinned unit's terms, note and line; an unpinned one says what vesta does with it", () => {
  const since = unitText({ unit: "idol-demo.service", active: true, kept: { at: "2026-12-01T10:00:00Z", until: null, note: "assets" } });
  assert.equal(since.label, "idol-demo");
  assert.equal(since.pinned, true);
  assert.match(since.terms, /^Kept for you since \d{2}:\d{2}$/);
  assert.equal(since.note, "assets");
  assert.equal(since.line, "vesta will not start models or stop this unit");

  const until = unitText({ unit: "idol-demo.service", active: true, kept: { at: "2026-12-01T10:00:00Z", until: "2026-12-01T18:00:00Z", note: "" } });
  assert.match(until.terms, /^Kept until \d{2}:\d{2}$/);
  assert.equal(until.note, "");

  assert.deepEqual(unitText({ unit: "idol-demo.service", active: true, kept: null }), {
    label: "idol-demo", pinned: false, terms: "", note: "", line: "vesta stops this when a model needs the card",
  });
  assert.equal(unitText({ unit: "idol-demo.service", active: false, kept: null }).line, "");
});
