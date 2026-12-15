import { test } from "node:test";
import assert from "node:assert/strict";
import { ApiError } from "../assets/api.js";
import { installWords, plainError, reportStartFailure, runWords, startFailure } from "../assets/hints.js";

test("plainError drops the start prefix and the repeated name, and keeps any other message", () => {
  assert.equal(plainError("start a.b: a.b: out of memory"), "out of memory");
  assert.equal(plainError("start a.b: this Host lacks 24 GiB of RAM"), "this Host lacks 24 GiB of RAM");
  assert.equal(plainError("stop a.b: refused"), "refused");
  assert.equal(plainError("pairing code is unknown"), "pairing code is unknown");
});

const failure = (message, hint) => new ApiError(409, message, "", hint);

test("a start refused for room offers Start anyway, forced, and keeps the CLI's command out of the words", () => {
  const err = failure(
    "start big: needs 55 GiB RAM; gpu-a has 31 GiB; pick a smaller recipe (vesta models --here), or vesta up --force big to try anyway",
    { kind: "no-room", model: "big", reason: "needs 55 GiB RAM; gpu-a has 31 GiB" },
  );
  const f = startFailure(err, "big-alias");
  assert.equal(f.message, "Needs 55 GiB RAM; gpu-a has 31 GiB.");
  assert.deepEqual(f.action, { label: "Start anyway", path: "/up", body: { model: "big-alias", force: true } });
});

test("an image outside images.allow offers Start anyway with allow_image, not force", () => {
  const f = startFailure(failure("x", { kind: "image", model: "big", reason: "the Registry recipe runs image a/b, which images.allow does not list", allow_image: true }), "big");
  assert.deepEqual(f.action, { label: "Start anyway", path: "/up", body: { model: "big", allow_image: true } });
});

test("a contested card, a card that cannot be read and an oom refusal offer Start anyway too", () => {
  for (const kind of ["card-contested", "no-gpu-sample", "oom"]) {
    const f = startFailure(failure("x", { kind, model: "big", reason: "something" }), "big");
    assert.equal(f.action?.label, "Start anyway", kind);
    assert.equal(f.action.body.force, true, kind);
  }
});

test("the hint's force decides Start anyway, and a hint without it falls back to the kinds an older daemon forced", () => {
  const forced = startFailure(failure("x", { kind: "retry", model: "big", reason: "something", force: true }), "big");
  assert.equal(forced.action?.label, "Start anyway");
  const refused = startFailure(failure("x", { kind: "oom", model: "big", reason: "something", force: false }), "big");
  assert.equal(refused.action, null);
});

test("held cards offer Release the cards, which releases and does not start", () => {
  const f = startFailure(failure("cards are held", { kind: "held", reason: "the cards are held by Free the GPU" }), "big");
  assert.equal(f.message, "The cards are held by Free the GPU.");
  assert.deepEqual(f.action, { label: "Release the cards", path: "/free", body: { release: true } });
});

test("a start refused because no card can be used says why and offers no button", () => {
  const f = startFailure(failure("x", { kind: "gpu-unusable", model: "big", reason: "NVML does not start: reboot, or reload the nvidia module" }), "big");
  assert.equal(f.message, "The GPU driver does not work: NVML does not start: reboot, or reload the nvidia module.");
  assert.equal(f.action, null);
});

test("a failed Deployment says which button tries again", () => {
  const retry = startFailure(failure("x", { kind: "retry", reason: "exit:3: bad flag" }), "big");
  assert.equal(retry.message, "exit:3: bad flag. Press Start to try again.");
  assert.equal(retry.action, null);
  const stuck = startFailure(failure("x", { kind: "stuck", reason: "the engine would not stop" }), "big");
  assert.equal(stuck.message, "the engine would not stop. Press Stop to try again.");
});

test("an error without a hint, or with a kind the UI has no step for, keeps the server's text", () => {
  assert.deepEqual(startFailure(new ApiError(500, "start a.b: a.b: out of memory"), "a.b"), { message: "out of memory", action: null });
  const f = startFailure(failure("start big: something new: run vesta fix big", { kind: "from-the-future", reason: "something new" }), "big");
  assert.deepEqual(f, { message: "something new: run vesta fix big", action: null });
});

test("reportStartFailure names the model and the peer, and passes the button to the toast", () => {
  const toasts = [];
  const toast = { notify: (message, action) => toasts.push({ kind: "notify", message, action }), fail: (message, action) => toasts.push({ kind: "fail", message, action }) };
  reportStartFailure(toast, failure("x", { kind: "no-room", reason: "needs 55 GiB RAM" }), "big", "vicuna");
  assert.equal(toasts.length, 1);
  assert.equal(toasts[0].kind, "fail");
  assert.equal(toasts[0].message, "big on vicuna: Needs 55 GiB RAM.");
  assert.equal(toasts[0].action.label, "Start anyway");
  assert.equal(typeof toasts[0].action.run, "function");
  reportStartFailure(toast, new ApiError(0, "Cannot reach vesta"), "big", "");
  assert.deepEqual(toasts[1], { kind: "fail", message: "big: Cannot reach vesta", action: undefined });
});

test("the Start anyway button posts the forced start to the Host that failed, then reports a second failure the same way", async () => {
  const calls = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    calls.push({ url, body: JSON.parse(init.body) });
    return new Response(JSON.stringify({ error: "again", hint: { kind: "oom", reason: "ran out" } }), { status: 409 });
  };
  try {
    const toasts = [];
    const record = (kind) => (message, action) => toasts.push({ kind, message, action });
    reportStartFailure({ notify: record("notify"), fail: record("fail") }, failure("x", { kind: "no-room", reason: "r" }), "big", "vicuna");
    await toasts[0].action.run();
    assert.deepEqual(calls, [{ url: "/ui/api/hosts/vicuna/up", body: { model: "big", force: true } }]);
    assert.deepEqual([toasts[1].kind, toasts[1].message], ["notify", "Starting big on vicuna anyway…"]);
    assert.equal(toasts.at(-1).kind, "fail");
    assert.equal(toasts.at(-1).message, "big on vicuna: Ran out.");
    assert.equal(toasts.at(-1).action.label, "Start anyway");
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("a forced start that frees the cards says so as news, and its release is news too", async () => {
  const realFetch = globalThis.fetch;
  globalThis.fetch = async () => new Response("{}", { status: 200 });
  try {
    const toasts = [];
    const record = (kind) => (message, action) => toasts.push({ kind, message, action });
    reportStartFailure({ notify: record("notify"), fail: record("fail") }, failure("x", { kind: "held", model: "big" }), "big", "");
    assert.equal(toasts[0].kind, "fail");
    await toasts[0].action.run();
    assert.deepEqual(toasts.slice(1).map((t) => [t.kind, t.message]), [["notify", "Releasing the cards…"], ["notify", "GPU released"]]);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("a start refused by a Keep offers Unpin, which releases the unit and does not start", () => {
  const f = startFailure(failure("x", { kind: "kept", unit: "idol-demo.service", reason: "the card is kept for idol-demo.service until 19:04 CEST (assets)" }), "big");
  assert.equal(f.message, "The card is kept for idol-demo.service until 19:04 CEST (assets).");
  assert.deepEqual(f.action, { label: "Unpin idol-demo", path: "/keep", body: { unit: "idol-demo.service", release: true } });
});

test("runWords words each retry's toast: the Keep release, the free, and a forced start", () => {
  assert.deepEqual(runWords({ path: "/keep", body: { unit: "idol-demo.service", release: true } }, "big", ""), { busy: "Unpinning idol-demo…", done: "idol-demo unpinned" });
  assert.deepEqual(runWords({ path: "/free", body: { release: true } }, "big", " on vicuna"), { busy: "Releasing the cards on vicuna…", done: "GPU released on vicuna" });
  assert.deepEqual(runWords({ path: "/up", body: { model: "big", force: true } }, "big", ""), { busy: "Starting big anyway…", done: "" });
});

test("a card whose memory cannot be read says so in the doctor's words, never as a card with 0.0 GiB", () => {
  const sentence = "This Host's GPU memory cannot be read, so Vesta cannot tell whether the model fits. `vesta doctor` says why.";
  for (const hint of [
    { kind: "no-gpu-sample", reason: "no readable GPU sample: run vesta doctor" },
    { kind: "card-contested", reason: "card contested: other processes hold 0.0 GiB; big needs 5.0 GiB free" },
  ]) {
    const f = startFailure(failure("x", hint), "big");
    assert.equal(f.message, sentence, hint.kind);
    assert.deepEqual(f.action, { label: "Start anyway", path: "/up", body: { model: "big", force: true } });
  }
  const real = startFailure(failure("x", { kind: "card-contested", reason: "card contested: other processes hold 9.0 GiB; big needs 5.0 GiB free" }), "big");
  assert.match(real.message, /^Card contested: other processes hold 9\.0 GiB/);
});

test("a start refused as not installed offers Install and start, which installs the recipe and then starts the model", async () => {
  const f = startFailure(failure("x", { kind: "not-installed", model: "big", recipe: "big.fake.32k", reason: "not installed on dev" }), "big");
  assert.equal(f.message, "Not installed on dev.");
  assert.deepEqual(f.action, { label: "Install and start", path: "/install", body: { model: "big.fake.32k" } });
  assert.deepEqual(runWords(f.action, "big", " on vicuna"), { busy: "Installing big on vicuna…", done: "big on vicuna is running" });

  const calls = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    calls.push([init.method, url, init.body && JSON.parse(init.body)]);
    return new Response(JSON.stringify({ phase: "done" }), { status: 200 });
  };
  try {
    const toasts = [];
    const record = (kind) => (message, action) => toasts.push({ kind, message, action });
    reportStartFailure({ notify: record("notify"), fail: record("fail") },
      failure("x", { kind: "not-installed", model: "big", recipe: "big.fake.32k", reason: "not installed on dev" }), "big", "vicuna");
    await toasts[0].action.run();
    assert.deepEqual(calls, [
      ["POST", "/ui/api/hosts/vicuna/install", { model: "big.fake.32k" }],
      ["POST", "/ui/api/hosts/vicuna/up", { model: "big" }],
    ]);
    assert.deepEqual(toasts.map((t) => t.message), ["big on vicuna: Not installed on dev.", "Installing big on vicuna…", "big on vicuna is running"]);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("a failed install is reported with its reason and does not start the model", async () => {
  const calls = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    calls.push(url);
    return new Response(JSON.stringify({ phase: "failed", error: "the disk is full" }), { status: 200 });
  };
  try {
    const toasts = [];
    const record = (kind) => (message, action) => toasts.push({ kind, message, action });
    reportStartFailure({ notify: record("notify"), fail: record("fail") },
      failure("x", { kind: "not-installed", recipe: "big.fake.32k", reason: "not installed on dev" }), "big", "");
    await toasts[0].action.run();
    assert.deepEqual(calls, ["/ui/api/install"]);
    assert.equal(toasts.at(-1).kind, "fail");
    assert.match(toasts.at(-1).message, /Install failed: the disk is full/);
  } finally {
    globalThis.fetch = realFetch;
  }
});

test("installWords says what each phase of an install is doing", () => {
  assert.equal(installWords({ phase: "fetching" }), "Downloading the weights…");
  assert.equal(installWords({ phase: "building" }), "Building the engine…");
  assert.equal(installWords({ phase: "done" }), "Installed");
  assert.equal(installWords({ phase: "failed", error: "no space" }), "Install failed: no space");
  assert.equal(installWords({ phase: "failed" }), "Install failed: no reason given");
});
