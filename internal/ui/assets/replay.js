// Replay: a fixed answer written out at a speed Vesta measured, so a figure in tokens per second can be felt instead of
// read. Everything here is pure or takes its clock and scheduler as arguments, for jstest. The landing page
// (site/index.html) carries a copy of the code between the "replay:begin" and "replay:end" lines, with "export " removed,
// because it is one static file with no build step; jstest/replay.test.mjs fails when the two differ.

// replay:begin
// ANSWER is what every Replay writes: prose around a code block. It is not the output of any model.
export const ANSWER = [
  "Here is a small helper that merges overlapping intervals.",
  "",
  "```python",
  "def merge(intervals):",
  "    out = []",
  "    for lo, hi in sorted(intervals):",
  "        if out and lo <= out[-1][1]:",
  "            out[-1][1] = max(out[-1][1], hi)",
  "        else:",
  "            out.append([lo, hi])",
  "    return out",
  "```",
  "",
  "Sorting first means each interval only has to be compared with the last one kept, so the whole thing runs in",
  "O(n log n).",
].join("\n");

// tokenize cuts text into pieces about the size of a model's tokens: a word with the space before it, a punctuation mark,
// a code fence, a line break with the indent after it. A word longer than seven characters is cut into pieces of six.
// The pieces joined are the text.
export function tokenize(text) {
  const pieces = text.match(/```|\n+[ \t]*|[ \t]?[\p{L}\p{N}_]+|[ \t]?[^\s\p{L}\p{N}_]|[ \t]+/gu) || [];
  return pieces.flatMap((p) => (p.length > 7 ? p.match(/[\s\S]{1,6}/g) : p));
}

// shownCount is how many of total tokens are on screen elapsedMs after the answer was asked for: none until the first
// token has come, ttftMs in, then tps tokens every second.
export function shownCount(elapsedMs, tps, ttftMs, total) {
  if (elapsedMs < ttftMs) return 0;
  return Math.min(total, Math.floor(((elapsedMs - ttftMs) / 1000) * tps));
}

// replayMs is how long the whole answer takes: the wait for the first token, then every token at tps.
export function replayMs(total, tps, ttftMs) {
  return ttftMs + (total / tps) * 1000;
}

// startReplay writes tokens out at tps after a wait of ttftMs, calling onFrame({ shown, phase }) on every frame:
// phase is "waiting" until the first token, "writing" after, "done" with the last (called once). With reduced set (the
// user asked for no motion) the whole answer comes at once. It returns stop, which ends the replay with no more frames.
// now, schedule and cancel are the clock and the frame scheduler; the defaults are the page's.
export function startReplay({ tokens, tps, ttftMs = 0, reduced = false, onFrame, now = () => performance.now(),
  schedule = (f) => requestAnimationFrame(f), cancel = (id) => cancelAnimationFrame(id) }) {
  const total = tokens.length;
  if (reduced) {
    onFrame({ shown: total, phase: "done" });
    return () => {};
  }
  const t0 = now();
  let id = 0;
  let stopped = false;
  const tick = () => {
    const shown = shownCount(now() - t0, tps, ttftMs, total);
    const phase = shown >= total ? "done" : shown > 0 ? "writing" : "waiting";
    onFrame({ shown, phase });
    if (phase !== "done" && !stopped) id = schedule(tick);
  };
  tick();
  return () => {
    stopped = true;
    cancel(id);
  };
}

const escape = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

// answerHTML is the text written so far as HTML: prose in paragraphs and a fenced block as code, whose first line
// (the language) is not shown. A block still open is code up to the end of the text.
export function answerHTML(text) {
  return text.split("```").map((part, i) => {
    if (i % 2 === 0) {
      const prose = part.replace(/^\n+|\n+$/g, "");
      return prose ? `<p>${escape(prose)}</p>` : "";
    }
    const nl = part.indexOf("\n");
    const code = nl < 0 ? "" : part.slice(nl + 1).replace(/\n$/, "");
    return `<pre><code>${escape(code)}</code></pre>`;
  }).join("");
}

// speedWords writes a speed in tokens per second with one decimal.
export function speedWords(tps) {
  return `${tps.toFixed(1)} tok/s`;
}

// replayNote is the line under every Replay: the speed it ran at and that the answer is not a model's.
export function replayNote(tps) {
  return `A fixed answer shown at ${speedWords(tps)}, not live model output.`;
}
// replay:end
