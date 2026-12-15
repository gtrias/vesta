import { test } from "node:test";
import assert from "node:assert/strict";
import { DEDICATED, barHTML, barParts, isNone, lockedTip, memoryOf } from "../assets/memory.js";

const GB = 2 ** 30;
const mac = { kind: "unified", label: "GPU memory", limit: 21 * GB, ram: 32 * GB };
const sample = { vram_used: 10 * GB, vram_total: 21 * GB, deployment_vram: 6 * GB };

test("memoryOf falls back to VRAM for a Host that says nothing", () => {
  assert.equal(memoryOf({}), DEDICATED);
  assert.equal(memoryOf({ memory: { kind: "dedicated", label: "VRAM" } }).label, "VRAM");
  assert.deepEqual(memoryOf({ memory: { kind: "unified", label: "GPU memory", limit: 1, ram: 2 } }), { kind: "unified", label: "GPU memory", limit: 1, ram: 2 });
});

test("barParts draws a unified Host's RAM, with the part above the limit locked", () => {
  const p = barParts(sample, mac);
  assert.equal(p.modelPct, (6 / 32) * 100);
  assert.equal(p.otherPct, (4 / 32) * 100);
  assert.equal(p.lockedPct, (11 / 32) * 100);
  assert.equal(p.locked, 11 * GB);
});

test("barParts has no locked part on a dedicated Host", () => {
  const p = barParts(sample, DEDICATED);
  assert.equal(p.lockedPct, 0);
  assert.equal(p.modelPct, (6 / 21) * 100);
  assert.equal(barParts({ vram_used: 1, vram_total: 0 }, mac), null);
});

test("the locked segment names the limit and the sysctl once", () => {
  const html = barHTML(barParts(sample, mac), mac, "mini");
  assert.match(html, /seg-locked/);
  assert.match(html, /aria-label="GPU memory on mini"/);
  assert.match(lockedTip(mac), /21\.0 GiB of the 32\.0 GiB.*iogpu\.wired_limit_mb/);
  assert.doesNotMatch(barHTML(barParts(sample, DEDICATED), DEDICATED, "x"), /seg-locked/);
});

test("a Host with no GPU is told from one with a card", () => {
  assert.equal(isNone(memoryOf({ memory: { kind: "none", label: "memory" } })), true);
  assert.equal(isNone(memoryOf({ memory: { kind: "dedicated", label: "VRAM" } })), false);
  assert.equal(isNone(memoryOf({})), false);
});
