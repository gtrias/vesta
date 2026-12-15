import { test } from "node:test";
import assert from "node:assert/strict";
import {
  costText, diffHTML, solvedText, gradeLines, pct, probeText, progressText, reportRowHTML, reportsByRole, reviewHTML, runBody, statusOf, stepMark, usd, wallText, whyText,
} from "../assets/evidence.js";

const mode = (over) => ({ mode: "strict", attempts: 12, solved: 7.5, partial: 1, completion_rate: 0.625, silent_stop_rate: 0.01,
  median_wall_ms: 64000, cost_per_solved_usd: 0.4, gpu_seconds_per_solved: 120, ...over });
const report = (over) => ({ exam: "main", version: 2, role: "task", candidate: "qwen4", local: true, probe: { pass: true, accuracy: 0.95, silent_stops: 0 },
  modes: [mode({}), mode({ mode: "forgiving" })], stale: "", ...over });

test("the cost per solved task is GPU-seconds for a local model and API-equivalent dollars for a Provider model, never both", () => {
  assert.deepEqual(costText(mode({}), true), { main: "120 GPU-s", note: "no quota spent" });
  assert.equal(costText(mode({ quota_saved_usd: 4.2 }), true).note, "quota saved ≥ $4.20");
  assert.deepEqual(costText(mode({}), false), { main: "$0.400", note: "API-equivalent" });
});

test("nothing solved is an infinite cost, not zero", () => {
  assert.equal(costText(mode({ gpu_seconds_per_solved: null }), true).main, "infinite");
  assert.equal(costText(mode({ cost_per_solved_usd: null }), false).main, "infinite");
});

test("a report's status says why it cannot be relied on", () => {
  assert.equal(statusOf(report({})).text, "fresh");
  assert.equal(statusOf(report({ stale: "the candidate's launch changed" })).text, "stale");
  assert.match(statusOf(report({ stale: "the candidate's launch changed" })).title, /launch changed/);
  assert.equal(statusOf(report({ probe: { pass: false }, stale: "x" })).text, "probe failed");
});

test("solved Attempts show a partial's half without float noise", () => {
  assert.equal(solvedText(7.5), "7.5");
  assert.equal(solvedText(8), "8");
  assert.equal(solvedText(6.959999999999999), "7");
});

test("formatting: shares, durations, dollars, Probe", () => {
  assert.equal(pct(0.625), "63 %");
  assert.equal(pct(null), "—");
  assert.equal(wallText(64000), "64 s");
  assert.equal(wallText(185000), "3 min 5 s");
  assert.equal(wallText(0), "—");
  assert.equal(usd(0), "$0");
  assert.equal(usd(12.345), "$12.35");
  assert.equal(probeText({ pass: false, accuracy: 0.5, silent_stops: 1 }), "failed · 50 % · 1 silent");
  assert.equal(probeText(null), "—");
});

test("a row shows each Harness mode and escapes what a model name could carry", () => {
  const html = reportRowHTML(report({ candidate: "<b>x</b>" }));
  assert.ok(html.includes("&lt;b&gt;x&lt;/b&gt;") && !html.includes("<b>x</b>"));
  assert.equal((html.match(/class="ev-mode"/g) || []).length, 8, "four cells, each with strict and forgiving");
  assert.ok(reportRowHTML(report({ modes: [] })).includes("—"), "a Probe-failed report has no mode to show");
});

test("reports group by Role in name order", () => {
  const g = reportsByRole([report({ role: "task", candidate: "a" }), report({ role: "default", candidate: "b" }), report({ role: "task", candidate: "c" })]);
  assert.deepEqual([...g.keys()], ["default", "task"]);
  assert.deepEqual(g.get("task").map((r) => r.candidate), ["a", "c"]);
});

test("an Attempt's mark is a sign and a word, so colour is never alone", () => {
  assert.deepEqual(stepMark({ solved: 1, stop: "done" }), { sign: "✓", word: "solved", cls: "ok" });
  assert.equal(stepMark({ solved: 0.5, stop: "done" }).word, "partial");
  assert.equal(stepMark({ solved: 0, stop: "wall" }).word, "failed (wall)");
  assert.equal(stepMark({ solved: 0, stop: "done", ungraded: true }).word, "ungraded");
});

test("progress names the phase, then the Exercise and Attempt", () => {
  assert.equal(progressText({ status: "running", phase: "probe", probe: { ran: 7, total: 20 } }), "Probe: 7 turns asked of 20");
  assert.equal(progressText({ status: "running", phase: "attempts", done: 3, planned: 12,
    current: { exercise_n: 2, exercises: 4, attempt: 1, attempts: 3, mode: "strict" } }), "Exercise 2 of 4 · Attempt 1 of 3 (strict) · 3 of 12 done");
  assert.equal(progressText({ status: "done" }), "");
});

test("the run request leaves out what is empty and sends the quota agreement only when given", () => {
  const f = { exam: "main", role: "task", candidate: " m ", reference: "", judge: "anthropic/x", attempts: "2", mode: "both", confirm: false };
  assert.deepEqual(runBody(f), { exam: "main", role: "task", candidate: "m", attempts: 2, mode: "both", judge: "anthropic/x" });
  assert.equal(runBody({ ...f, confirm: true, reference: "r" }).confirm_quota, true);
  assert.equal(runBody({ ...f, attempts: "" }).attempts, 3);
});

test("a diff marks added and removed lines and escapes every line", () => {
  const html = diffHTML("--- a/f\n+++ b/f\n@@ -1 +1 @@\n-<old>\n+<new>\n same");
  assert.ok(html.includes('<span class="d-del">-&lt;old&gt;</span>') && html.includes('<span class="d-add">+&lt;new&gt;</span>'));
  assert.ok(html.includes('class="d-file">--- a/f') && html.includes('class="d-hunk">@@'));
  assert.ok(diffHTML("").includes("(nothing)"));
});

test("the human-check page says why, how it was graded, and shows both diffs", () => {
  assert.match(whyText("tests failed, judge accepted"), /test or the judge is wrong/);
  assert.equal(whyText("something new"), "something new");
  assert.deepEqual(gradeLines({ tests: { passed: false, error: "exit status 1" }, judge: { model: "j", verdict: "accept", reason: "Fine." } }),
    ["The check failed: exit status 1.", "The judge (j) says accept: Fine."]);
  const html = reviewHTML({ exercise: "ex-1", kind: "fix", repo: "r", mode: "strict", attempt: 2, why: "judge-graded sample", instructions: "Do <it>", stop: "done",
    files_changed: ["a.go"], diff: "+cand", reference_diff: "+ref", grade: { judge: { model: "j", verdict: "fail", reason: "No." } } }, 0, 3);
  assert.ok(html.includes("Do &lt;it&gt;") && /Candidate(&#39;|')s change/.test(html));
  assert.ok(html.includes("+cand") && html.includes("+ref") && html.includes("1 of 3") && html.includes("Changed a.go."));
});
