import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ordered,
  cardLabel, chipOf, hostGroups, iqWidth, installNote, lowBits, noModelsWords, modelMatches, recipeLabel, replayable, replayFrom, shortTag,
} from "../assets/models.js";

test("iqWidth scales to the best index and never draws an empty bar", () => {
  assert.equal(iqWidth(41.8, 41.8), 100);
  assert.equal(iqWidth(27.6, 41.8), 66);
  assert.equal(iqWidth(0.5, 41.8), 4);
  assert.equal(iqWidth(10, 0), 0);
});

test("recipeLabel shows engine, context and the rest of the file name", () => {
  const label = (name, engine, ctx) => recipeLabel({ name, engine, ctx }, "inkling-2-mini");
  assert.deepEqual(label("inkling-2-mini.basalt.256k", "basalt", 262144), { engine: "Basalt", ctx: "256k", variant: "" });
  assert.deepEqual(label("inkling-2-mini.llama.cpp.256k.nodraft", "llama.cpp", 262144),
    { engine: "llama.cpp", ctx: "256k", variant: "nodraft" });
  assert.deepEqual(label("inkling-2-mini.exllamav3-nvme-b70.128k", "exllamav3-nvme-b70", 131072),
    { engine: "ExLlamaV3", ctx: "128k", variant: "nvme-b70" });
  assert.deepEqual(label("inkling-2-mini.oculus.512", "oculus", 512), { engine: "oculus", ctx: "512", variant: "" });
});

test("cards read as their product name and memory", () => {
  assert.deepEqual(cardLabel("rtx-5090-32gb"), { name: "RTX 5090", mem: "32 GB" });
  assert.deepEqual(cardLabel("rtx-pro-6000-96gb"), { name: "RTX PRO 6000", mem: "96 GB" });
  assert.equal(chipOf("rtx-3090-24gb"), "3090");
  assert.equal(chipOf("m4-max"), "M4");
});

test("modelMatches looks at name, family, use and engine names, ignoring case", () => {
  const m = { id: "qwen3.8-27b", name: "Qwen3.8-27B", family: "Qwen", good_for: "Coding agents",
    recipes: [{ engine: "exllamav3-nvme" }] };
  for (const q of ["", "QWEN3.8", "coding", "exllamav3"]) assert.ok(modelMatches(m, q), q);
  assert.ok(!modelMatches(m, "gemma"));
});

test("hostGroups keeps the Fleet's order and drops Hosts without recipes", () => {
  const hosts = [{ name: "alpaca" }, { name: "vicuna" }, { name: "idle" }];
  const m = { recipes: [{ id: "a", host: "vicuna" }, { id: "b", host: "alpaca" }, { id: "c", host: "vicuna" }] };
  const got = hostGroups(m, hosts).map((g) => [g.host.name, g.recipes.map((r) => r.id)]);
  assert.deepEqual(got, [["alpaca", ["b"]], ["vicuna", ["a", "c"]]]);
});

test("lowBits marks what the Fleet runs under 4 bits only", () => {
  assert.equal(lowBits({ label: "Q2_0", bits: 2 }), "2-bit");
  assert.equal(lowBits({ label: "3.05 bpw", bits: 3.05 }), "3-bit");
  assert.equal(lowBits({ label: "IQ1_M", bits: 1 }), "1-bit");
  assert.equal(lowBits({ label: "Q4_K_M", bits: 4 }), "");
  assert.equal(lowBits(undefined), "");
});

test("shortTag shortens a Host's room verdict for a tag", () => {
  assert.equal(shortTag("needs 55 GiB RAM; alpaca has 31 GiB"), "Needs 55 GiB RAM, has 31");
  assert.equal(shortTag("needs 85.1 GiB disk for its weights; vicuna has 40.2 GiB free"), "Needs 85.1 GiB disk, has 40.2 free");
  assert.equal(shortTag("vicuna does not have this recipe"), "Not on vicuna");
  assert.equal(shortTag("not installed on vicuna: run vesta install qwen3.8-flash-next.strata-q2.128k.nix"), "Not installed");
  assert.equal(shortTag("something else"), "Something else");
});

test("installNote reads the Host and command out of a not-installed verdict", () => {
  assert.deepEqual(installNote("not installed on vicuna: run vesta install inkling.q4"), { host: "vicuna", command: "vesta install inkling.q4" });
  assert.equal(installNote("vicuna does not have this recipe"), null);
  assert.equal(installNote(""), null);
});

test("a reversed list turns the ranked models around and keeps the unranked ones last", () => {
  const m = (id, extra) => ({ id, runnable: true, ...extra });
  const list = [m("a", { intelligence: { index: 40 } }), m("b", { intelligence: { index: 20 } }), m("c"), { id: "d", runnable: false, intelligence: { index: 50 } }];
  assert.deepEqual(ordered(list, "smartest", false).map((x) => x.id), ["a", "b", "c", "d"]);
  assert.deepEqual(ordered(list, "smartest", true).map((x) => x.id), ["b", "a", "c", "d"]);
  assert.deepEqual(ordered(list, "used", true).map((x) => x.id), ["c", "b", "a", "d"]);
});

test("only a speed Vesta measured can be replayed", () => {
  assert.ok(replayable({ source: "measured", decode_tps: 70, runs: 86 }));
  assert.ok(!replayable({ source: "lab", decode_tps: 95, runs: 1 }), "a lab proof was not measured on this Fleet");
  assert.ok(!replayable({ source: "measured", decode_tps: 0, runs: 3 }));
  assert.ok(!replayable(null));
});

test("replayFrom names the Host, the answers behind the median and the first token", () => {
  const r = { host: "alpaca", speed: { source: "measured", decode_tps: 372.2, runs: 86, ttft_ms: 450, at: "2026-12-14" } };
  assert.equal(replayFrom(r),
    "Measured by Vesta on alpaca: the median of 86 answers in the last 30 days, the latest on 14 Dec 2026. First token after 0.45 s, also a median.");
  r.speed = { source: "measured", decode_tps: 50, runs: 1, at: "2026-12-14" };
  assert.ok(replayFrom(r).includes("the median of 1 answer in") && !replayFrom(r).includes("First token"));
});

test("an empty Models list names the Host's cards and the closest cards with recipes", () => {
  assert.equal(noModelsWords({ cards: ["rtx-4060-8gb"], closest: ["rtx-3060-12gb", "rtx-4070-12gb"] }),
    "No Registry recipe is proven on rtx-4060-8gb. The closest cards with recipes: rtx-3060-12gb, rtx-4070-12gb. Run vesta doctor on a Host to see what is missing.");
  assert.match(noModelsWords({ cards: [], closest: [] }), /^No Registry recipe is proven on this Host, which has no GPU card\. Run vesta doctor/);
  assert.match(noModelsWords(undefined), /^No recipe in the Cookbook or the Registry runs on your Fleet's cards\./);
});
