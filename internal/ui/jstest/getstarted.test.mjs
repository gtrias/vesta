import { test } from "node:test";
import assert from "node:assert/strict";
import { sizeWords, startSteps } from "../assets/getstarted.js";

const data = (over = {}) => ({
  doctor: { ok: true, blocking: [], to_fix: [], passed: 9 },
  suggest: { card: "dev", pick: { recipe: "dev/m", model: "m", download: 3 * 1024 ** 3, installed: false, tps: 70 } },
  tools: [{ harness: "omp", found: true, connected: false }, { harness: "other", found: true, connected: true }],
  served: false,
  ...over,
});
const done = (steps) => steps.filter((s) => s.done).map((s) => s.key);

test("a fresh Host has only its health step done", () => {
  assert.deepEqual(startSteps(data(), false).map((s) => s.key), ["host", "model", "tool", "request"]);
  assert.deepEqual(done(startSteps(data(), false)), ["host"]);
});

test("a blocking finding keeps the Host step open", () => {
  const d = data({ doctor: { ok: false, blocking: [{ check: "gpu", message: "m", fix: "f" }], to_fix: [], passed: 3 } });
  assert.deepEqual(done(startSteps(d, false)), []);
});

test("the model step is done when the suggestion is installed or the Host has a model with an alias", () => {
  const installed = data({ suggest: { card: "dev", pick: { recipe: "dev/m", model: "m", installed: true } } });
  assert.ok(done(startSteps(installed, false)).includes("model"));
  assert.ok(done(startSteps(data(), true)).includes("model"));
  assert.ok(!done(startSteps(data({ suggest: { card: "dev", why: "none fits" } }), false)).includes("model"));
});

test("the plain key `other` does not count as a connected tool; a Harness's Client does", () => {
  assert.ok(!done(startSteps(data(), false)).includes("tool"));
  const d = data({ tools: [{ harness: "omp", found: true, connected: true }] });
  assert.ok(done(startSteps(d, false)).includes("tool"));
});

test("the request step is done once the Host has served one", () => {
  assert.deepEqual(done(startSteps(data({ served: true }), true)), ["host", "model", "request"]);
});

test("sizeWords says what is left to download", () => {
  assert.equal(sizeWords({ installed: false, download: 5.5 * 1024 ** 3 }), "5.5 GiB to download");
  assert.equal(sizeWords({ installed: true, download: 0 }), "installed");
  assert.equal(sizeWords({ installed: false, download: 0 }), "installed");
});
