import { test } from "node:test";
import assert from "node:assert/strict";
import { RESUME_SECONDS, STALE_SECONDS, createHold, mergeCursor, needsLoad, quietSeconds, resumeFrom, rowsCursor, staleStep } from "../assets/liveness.js";

test("a stream is quiet since its last message, or since it was opened when that is later", () => {
  assert.equal(quietSeconds(50_000, 20_000, 0), 30);
  assert.equal(quietSeconds(50_000, 20_000, 45_000), 5);
  assert.equal(quietSeconds(50_000, 0, 0), 50);
});

test("a stream quiet past the threshold is reopened once, then given up", () => {
  assert.equal(staleStep(STALE_SECONDS, false), "");
  assert.equal(staleStep(STALE_SECONDS + 1, false), "reopen");
  assert.equal(staleStep(STALE_SECONDS + 1, true), "give up");
  assert.equal(staleStep(0, true), "");
});

test("a reopened stream gets its own 35 s: opening it resets the quiet time", () => {
  const last = 0;
  const reopenedAt = 36_000;
  assert.equal(staleStep(quietSeconds(36_001, last, 0), false), "reopen");
  assert.equal(staleStep(quietSeconds(36_001, last, reopenedAt), true), "");
  assert.equal(staleStep(quietSeconds(reopenedAt + 36_000, last, reopenedAt), true), "give up");
});

test("a stream continues from the cursor after a short outage and starts over after a long one", () => {
  assert.equal(resumeFrom("4.9", 100_000, 100_000 + RESUME_SECONDS * 1000), "4.9");
  assert.equal(resumeFrom("4.9", 100_000, 100_001 + RESUME_SECONDS * 1000), "");
  assert.equal(resumeFrom("", 100_000, 101_000), "", "no fetch was shown, so there is nothing to continue");
  assert.equal(resumeFrom("4.9", 0, 101_000), "", "the stream never went down");
});

test("a cursor covers the newest event and the newest request seen", () => {
  assert.equal(mergeCursor("", "3.8"), "3.8");
  assert.equal(mergeCursor("5.2", "3.8"), "5.8");
  assert.equal(mergeCursor("5.2", ""), "5.2");
  assert.equal(rowsCursor([{ id: 2 }, { id: 7 }], [{ id: 11 }, { id: 4 }]), "7.11");
  assert.equal(rowsCursor([], []), "0.0");
});

test("messages held while the page fetches run once, in order, after the release", () => {
  const hold = createHold();
  const ran = [];
  hold.run(() => ran.push("before"));
  hold.start();
  assert.equal(hold.active(), true);
  hold.run(() => ran.push("a"));
  hold.run(() => ran.push("b"));
  assert.deepEqual(ran, ["before"]);
  hold.release();
  hold.run(() => ran.push("after"));
  assert.deepEqual(ran, ["before", "a", "b", "after"]);
  assert.equal(hold.active(), false);
  hold.release();
  assert.deepEqual(ran, ["before", "a", "b", "after"], "a second release runs nothing again");
});

test("dropping a hold discards what it kept", () => {
  const hold = createHold();
  const ran = [];
  hold.start();
  hold.run(() => ran.push("old"));
  hold.drop();
  hold.start();
  hold.run(() => ran.push("new"));
  hold.release();
  assert.deepEqual(ran, ["new"]);
});

test("a stream reopened while a resync is pending starts at the newest rows, so the fetch covers the outage", () => {
  assert.equal(resumeFrom("4.9", 100_000, 101_000, false), "4.9");
  assert.equal(resumeFrom("4.9", 100_000, 101_000, true), "", "the cursor covers held rows the page never drew");
});

test("the Fleet view loads again a Host that was ok or loading and has no stream", () => {
  assert.equal(needsLoad("ok", false), true);
  assert.equal(needsLoad("loading", false), true, "a load that ended while hidden opened no stream");
  assert.equal(needsLoad("ok", true), false);
  assert.equal(needsLoad("loading", true), false);
  assert.equal(needsLoad("outdated", false), false);
  assert.equal(needsLoad("refused", false), false);
  assert.equal(needsLoad("down", false), false);
});
