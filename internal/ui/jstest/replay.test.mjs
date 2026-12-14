import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { ANSWER, answerHTML, replayMs, replayNote, shownCount, startReplay, tokenize } from "../assets/replay.js";

test("tokenize cuts the answer into pieces that join back to it, none long", () => {
  const tokens = tokenize(ANSWER);
  assert.equal(tokens.join(""), ANSWER);
  assert.ok(tokens.length > 100 && tokens.length < 400, `${tokens.length} tokens`);
  assert.ok(tokens.every((t) => t.length <= 8), "no piece longer than a word's worth");
  assert.ok(tokens.includes("```"), "a code fence is one piece, so a half fence never shows");
});

test("shownCount waits for the first token, then writes tps tokens a second", () => {
  assert.equal(shownCount(0, 100, 500, 200), 0);
  assert.equal(shownCount(499, 100, 500, 200), 0);
  assert.equal(shownCount(500, 100, 500, 200), 0);
  assert.equal(shownCount(510, 100, 500, 200), 1);
  assert.equal(shownCount(1500, 100, 500, 200), 100);
  assert.equal(shownCount(1500, 372.2, 0, 1000), 558);
  assert.equal(shownCount(60000, 100, 500, 200), 200, "never more than the answer");
});

test("replayMs is the wait for the first token plus the tokens at the speed", () => {
  assert.equal(replayMs(200, 100, 500), 2500);
  assert.equal(replayMs(150, 75, 0), 2000);
});

// A clock and a frame scheduler the test drives by hand.
function fakeLoop() {
  const loop = { t: 1000, queue: new Map(), next: 1, frames: [] };
  loop.now = () => loop.t;
  loop.schedule = (f) => { const id = loop.next++; loop.queue.set(id, f); return id; };
  loop.cancel = (id) => loop.queue.delete(id);
  loop.advance = (ms) => {
    loop.t += ms;
    const run = [...loop.queue.values()];
    loop.queue.clear();
    for (const f of run) f();
  };
  return loop;
}

test("startReplay waits, writes at the measured speed and says when it is done", () => {
  const loop = fakeLoop();
  const tokens = Array.from({ length: 50 }, (_, i) => `t${i} `);
  startReplay({ tokens, tps: 100, ttftMs: 300, onFrame: (f) => loop.frames.push(f), now: loop.now, schedule: loop.schedule, cancel: loop.cancel });
  assert.deepEqual(loop.frames.at(-1), { shown: 0, phase: "waiting" });
  loop.advance(299);
  assert.deepEqual(loop.frames.at(-1), { shown: 0, phase: "waiting" });
  loop.advance(111); // 410 ms in: 110 ms after the first token
  assert.deepEqual(loop.frames.at(-1), { shown: 11, phase: "writing" });
  loop.advance(200);
  assert.deepEqual(loop.frames.at(-1), { shown: 31, phase: "writing" });
  loop.advance(190); // 800 ms in: 50 tokens would have been written at 500 ms
  assert.deepEqual(loop.frames.at(-1), { shown: 50, phase: "done" });
  assert.equal(loop.queue.size, 0, "no frame is scheduled after the last");
  assert.equal(loop.frames.filter((f) => f.phase === "done").length, 1);
});

test("a slow frame does not slow the answer: tokens follow the clock", () => {
  const loop = fakeLoop();
  const tokens = Array.from({ length: 400 }, () => "x");
  startReplay({ tokens, tps: 40, ttftMs: 0, onFrame: (f) => loop.frames.push(f), now: loop.now, schedule: loop.schedule, cancel: loop.cancel });
  loop.advance(2000);
  assert.equal(loop.frames.at(-1).shown, 80);
});

test("stop ends the replay with no frame after it", () => {
  const loop = fakeLoop();
  const stop = startReplay({ tokens: ["a", "b", "c"], tps: 1, ttftMs: 0, onFrame: (f) => loop.frames.push(f), now: loop.now, schedule: loop.schedule, cancel: loop.cancel });
  loop.advance(1000);
  const seen = loop.frames.length;
  stop();
  loop.advance(5000);
  assert.equal(loop.frames.length, seen);
  assert.equal(loop.queue.size, 0);
});

test("with reduced motion the whole answer is there at once, with no wait and no frames", () => {
  const loop = fakeLoop();
  const tokens = tokenize(ANSWER);
  startReplay({ tokens, tps: 20, ttftMs: 5000, reduced: true, onFrame: (f) => loop.frames.push(f), now: loop.now, schedule: loop.schedule, cancel: loop.cancel });
  assert.deepEqual(loop.frames, [{ shown: tokens.length, phase: "done" }]);
  assert.equal(loop.queue.size, 0);
});

test("answerHTML turns the text so far into prose and code, escaped, and shows an open block as code", () => {
  assert.equal(answerHTML(""), "");
  assert.equal(answerHTML("Use a < b & c"), "<p>Use a &lt; b &amp; c</p>");
  assert.equal(answerHTML("Intro\n\n```pyth"), "<p>Intro</p><pre><code></code></pre>", "the language line is never shown");
  assert.equal(answerHTML("Intro\n\n```python\nx = [1]\ny"), "<p>Intro</p><pre><code>x = [1]\ny</code></pre>");
  const whole = answerHTML(ANSWER);
  assert.equal((whole.match(/<pre>/g) || []).length, 1);
  assert.ok(whole.includes("O(n log n)") && whole.includes("def merge(intervals):"));
});

test("replayNote says the speed and that the answer is not a model's", () => {
  assert.equal(replayNote(372.2), "A fixed answer shown at 372.2 tok/s, not live model output.");
});

// The landing page is one static file with no build step, so it carries a copy of the code between the markers.
test("the landing page's copy of the replay code is replay.js, without its exports", () => {
  const between = (text) => text.slice(text.indexOf("// replay:begin"), text.indexOf("// replay:end"));
  const source = between(readFileSync(new URL("../assets/replay.js", import.meta.url), "utf8")).replaceAll("export ", "");
  const landing = between(readFileSync(new URL("../../../site/index.html", import.meta.url), "utf8"));
  assert.ok(source.length > 1000);
  assert.equal(landing, source);
});
