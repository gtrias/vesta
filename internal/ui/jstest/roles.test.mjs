import { test } from "node:test";
import assert from "node:assert/strict";
import {
  auditionHTML, auditionsByRole, choiceRowHTML, examHTML, groupRows, harnessesOf, judgePath, judgeTitle, pairHTML, pairText,
  isUndoKey, pctText, pickOfKey, saveConfirmText, saveNoteHTML, saveReasons, undoLabel, tallyText, tieOrWin, unpricedNote, unreachableText, usdText, verdictBody,
} from "../assets/roles.js";
import { seconds } from "../assets/format.js";

const audition = {
  role: "default", candidate: "anthropic/claude-sonnet", reference: "anthropic/claude-opus", n: 20, win: 6, tie: 9,
  loss: 5, groups: { "tool-short": { n: 8, win: 2, tie: 4, loss: 2 }, "after-switch": { n: 3, win: 0, tie: 0, loss: 3 } },
  median_s: { candidate: 8.42, reference: 12.1 }, cost_usd: { candidate: 0.0123, reference: 0.4 }, stale: false,
  saved: false, left: 4,
};

test("tie-or-win counts ties as not worse and rounds to whole percent", () => {
  assert.equal(tieOrWin(audition), 75);
  assert.equal(tieOrWin({ n: 3, win: 1, tie: 0, loss: 2 }), 33);
  assert.equal(tieOrWin({ n: 0, win: 0, tie: 0, loss: 0 }), null);
  assert.equal(pctText({ n: 0, win: 0, tie: 0, loss: 0 }), "—");
  assert.equal(tallyText(audition), "6 W · 9 T · 5 L");
});

test("group rows are sorted by name and carry their own share", () => {
  const rows = groupRows(audition.groups);
  assert.deepEqual(rows.map((r) => [r.group, r.pct]), [["after-switch", 0], ["tool-short", 75]]);
  assert.deepEqual(groupRows(undefined), []);
});

test("times and costs keep the precision their size needs", () => {
  assert.equal(usdText(0.0123), "$0.012");
  assert.equal(usdText(0.00042), "$0.0004");
  assert.equal(usdText(12.345), "$12.35");
  assert.equal(usdText(0), "$0");
  assert.equal(pairText(audition.cost_usd, usdText), "$0.012 / $0.400");
  assert.equal(pairText(undefined, seconds), "— / —");
});

test("a card shows how many steps are unpriced only when some are", () => {
  assert.equal(unpricedNote(audition), "");
  assert.equal(unpricedNote({ ...audition, unpriced: 0 }), "");
  assert.ok(unpricedNote({ ...audition, unpriced: 3 }).includes("3 unpriced"));
  assert.ok(!auditionHTML(audition).includes("unpriced"));
  assert.ok(auditionHTML({ ...audition, unpriced: 3 }).includes("3 unpriced"));
});

test("keys 1, 2 and 3 pick A, the tie and B; others pick nothing", () => {
  assert.equal(pickOfKey("1"), "A");
  assert.equal(pickOfKey("2"), "tie");
  assert.equal(pickOfKey("3"), "B");
  assert.equal(pickOfKey("4"), "");
  assert.equal(pickOfKey("Enter"), "");
});

test("the verdict names the sample and the candidate, with the trimmed note", () => {
  const next = { sample: { id: "ab12cd34ef" }, candidate: "x/y" };
  assert.deepEqual(verdictBody(next, "tie", "  both fine \n"), { sample: "ab12cd34ef", candidate: "x/y", pick: "tie", note: "both fine" });
});

test("the next-pair path carries only the filters that are set, escaped", () => {
  assert.equal(judgePath({ role: "", candidate: "" }), "/auditions/next");
  assert.equal(judgePath({ role: "task", candidate: "" }), "/auditions/next?role=task");
  assert.equal(judgePath({ role: "default", candidate: "a/b c" }), "/auditions/next?role=default&candidate=a%2Fb+c");
  assert.equal(judgeTitle({ role: "task", candidate: "a/b" }), "task · a/b");
  assert.equal(judgeTitle({ role: "", candidate: "" }), "all Auditions");
});

test("Auditions group by Role and Choices by Harness, in order", () => {
  const roles = auditionsByRole([{ role: "task", candidate: "a" }, { role: "default", candidate: "b" }, { role: "task", candidate: "c" }]);
  assert.deepEqual([...roles.keys()], ["default", "task"]);
  assert.deepEqual(roles.get("task").map((a) => a.candidate), ["a", "c"]);
  const hs = harnessesOf([{ harness: "omp", role: "default" }, { harness: "claude-code", role: "opus" }, { harness: "omp", role: "task" }]);
  assert.deepEqual([...hs.keys()], ["omp", "claude-code"]);
  assert.equal(hs.get("omp").length, 2);
});

test("the pair page escapes every text a session or a model wrote", () => {
  const evil = `<img src=x onerror="alert(1)">&'`;
  const html = pairHTML({
    sample: { id: "1", group: "tool-short", project: evil, context_tokens: 198253, thinking: evil, tools: evil, task: evil, start: evil, tail: evil },
    a: evil, b: `</pre><script>alert(2)</script>`, candidate: "x/y", done: 1, total: 3,
  });
  assert.ok(!html.includes("<img"), "an element from a text reached the page");
  assert.ok(!html.includes("<script"), "a script from an answer reached the page");
  assert.ok(html.includes("&lt;img src=x onerror=&quot;alert(1)&quot;&gt;&amp;&#39;"));
  assert.ok(html.includes("198k tokens of context"));
});

test("an empty task opens the session start and says no message followed it", () => {
  const sample = { id: "1", group: "g", project: "p", context_tokens: 0, task: "", start: "S", tail: "T" };
  const none = pairHTML({ sample, a: "x", b: "y" });
  assert.ok(none.includes("(none since the start of the session)"));
  assert.match(none, /<details class="ctx" open><summary>Start of the session/);
  assert.match(none, /<details class="ctx"><summary>Last turns/);
  const some = pairHTML({ sample: { ...sample, task: "do it" }, a: "x", b: "y" });
  assert.ok(!some.includes("(none since"));
  assert.match(some, /<details class="ctx"><summary>Start of the session/);
});

test("answers sit side by side as A and B, and nothing reveals the candidate", () => {
  const html = pairHTML({ sample: { id: "1", task: "t" }, a: "first", b: "second", candidate: "secret/model" });
  assert.match(html, /<h3 id="ans-A">A<\/h3><pre [^>]*>first<\/pre>/);
  assert.match(html, /<h3 id="ans-B">B<\/h3><pre [^>]*>second<\/pre>/);
  assert.ok(!html.includes("secret/model"));
});

test("an Audition card shows its tallies and disables what cannot be done", () => {
  const html = auditionHTML(audition);
  assert.ok(html.includes("75%") && html.includes("6 W · 9 T · 5 L") && html.includes("8.4 s / 12.1 s"));
  assert.ok(html.includes("4 pairs left"));
  assert.match(html, /<button class="btn sm primary" type="button" data-judge [^>]*>Judge</);
  assert.ok(html.includes(">Save to Cookbook<"));
  const done = auditionHTML({ ...audition, left: 0, saved: true, stale: true });
  assert.match(done, /data-judge [^>]* disabled>Judge/);
  assert.ok(done.includes("Saved to Cookbook</button>") && done.includes("disabled>Saved to Cookbook"));
  assert.ok(done.includes(">stale<") && done.includes(">saved<") && done.includes("all judged"));
});

test("an Audition with nothing judged has no share and no group table", () => {
  const html = auditionHTML({ ...audition, n: 0, win: 0, tie: 0, loss: 0, groups: {}, median_s: undefined, cost_usd: undefined });
  assert.ok(html.includes('<dd class="big">—</dd>'));
  assert.ok(!html.includes("By group"));
});

test("candidate names are escaped in cards and in the data the buttons carry", () => {
  const html = auditionHTML({ ...audition, candidate: `a"><b>x</b>` });
  assert.ok(!html.includes("<b>x</b>"));
  assert.ok(html.includes('data-candidate="a&quot;&gt;&lt;b&gt;x&lt;/b&gt;"'));
});

test("a partial or stale Audition asks before it is saved, and says why in plain text", () => {
  assert.deepEqual(saveReasons({ ...audition, left: 0 }), []);
  assert.equal(saveConfirmText(audition), "4 pairs not judged yet; save anyway?");
  assert.equal(saveConfirmText({ ...audition, left: 1 }), "1 pair not judged yet; save anyway?");
  assert.equal(saveConfirmText({ ...audition, left: 0, stale: true }), "The reference is stale; save anyway?");
  assert.equal(saveConfirmText({ ...audition, stale: true }), "4 pairs not judged yet; the reference is stale; save anyway?");
  const ask = auditionHTML(audition, undefined, true);
  assert.ok(ask.includes("4 pairs not judged yet; save anyway?") && ask.includes("data-save-confirm") && ask.includes("data-save-cancel"));
  assert.ok(!ask.includes("data-save ") && !ask.includes("data-judge "));
  assert.ok(!auditionHTML(audition).includes("data-save-confirm"));
  const clean = auditionHTML({ ...audition, left: 0 }, undefined, true);
  assert.ok(!clean.includes("data-save-confirm") && clean.includes("data-save "));
  const weak = { ...audition, left: 0, n: 20, win: 3, tie: 6, loss: 11 };
  assert.deepEqual(saveReasons(weak, 70), ["45% tie or win, under the 70% a result should reach"]);
  assert.deepEqual(saveReasons({ ...weak, win: 6, tie: 8, loss: 6 }, 70), []);
  assert.deepEqual(saveReasons(weak), []);
  assert.deepEqual(saveReasons({ ...weak, n: 0, win: 0, tie: 0, loss: 0 }, 70), []);
  assert.equal(saveConfirmText(weak, 70), "45% tie or win, under the 70% a result should reach; save anyway?");
  assert.ok(auditionHTML(weak, undefined, true, 70).includes("45% tie or win, under the 70% a result should reach; save anyway?"));
  assert.ok(!auditionHTML(weak, undefined, true).includes("data-save-confirm"));
  const stale = auditionHTML({ ...audition, stale: true });
  assert.match(stale, /<p class="aud-stale">The reference is stale: /);
  assert.ok(!auditionHTML(audition).includes("aud-stale"));
});

test("u takes back the last verdict, named by what it said", () => {
  assert.ok(isUndoKey("u") && isUndoKey("U") && !isUndoKey("1"));
  assert.deepEqual(["A", "tie", "B"].map(undoLabel), ["A better", "Same", "B better"]);
});

test("saving reports the commit, and a failed push is shown as one", () => {
  assert.ok(saveNoteHTML({ commit: "0123456789abcdef", push_error: "" }).includes("<code>0123456</code> and pushed"));
  const bad = saveNoteHTML({ commit: "0123456789", push_error: "rejected <non-ff>" });
  assert.ok(bad.includes("push failed: rejected &lt;non-ff&gt;") && bad.includes("bad"));
  assert.equal(saveNoteHTML(undefined), "");
});

test("a Role row says what is now used, what is recommended, and what was dropped", () => {
  const html = choiceRowHTML({
    harness: "omp", role: "default", current: "anthropic/claude-opus", model: "vesta/inkling", change: true,
    why: "Plan <ahead> of Pace", skipped: [{ member: "claude:claude-opus", why: "give-way" }],
  });
  assert.ok(html.includes("anthropic/claude-opus") && html.includes("vesta/inkling") && html.includes(">change<"));
  assert.ok(html.includes("Plan &lt;ahead&gt; of Pace") && html.includes("Skipped claude-opus: ahead of Pace, so it goes last"));
  assert.ok(html.includes(`class="mono id" title="anthropic/claude-opus"`) && html.includes(`class="idrow"`));
  const bare = choiceRowHTML({ harness: "h", role: "r", current: "", model: "", change: false, why: "w", skipped: [] });
  assert.ok(bare.includes("its own default") && bare.includes("none: every member is out of the running") && !bare.includes("Strateg") && !bare.includes(">change<"));
});

test("unreachableText names each peer with the reason it did not answer", () => {
  assert.equal(
    unreachableText([{ name: "guanaco", reason: "timeout" }, { name: "dev-old", reason: "older vesta" }]),
    "No answer from guanaco (timeout), dev-old (older vesta)",
  );
  assert.equal(unreachableText([{ name: "vicuna", reason: "" }]), "No answer from vicuna");
  // An older vesta seen through the Host switcher answers bare names.
  assert.equal(unreachableText(["guanaco", "vicuna"]), "No answer from guanaco, vicuna");
});

test("each Audition card's buttons say whose they are, starting with their visible words", () => {
  const html = auditionHTML(audition);
  assert.ok(html.includes(`aria-label="Judge ${audition.candidate} for ${audition.role}"`));
  assert.ok(html.includes(`aria-label="Save to Cookbook: ${audition.candidate} for ${audition.role}"`));
  assert.ok(html.includes(`role="group" aria-label="Actions for ${audition.candidate} for ${audition.role}"`));
});

test("a Role an Exam covers shows each Pool member's status and the advice, escaped; one it does not shows nothing", () => {
  assert.equal(examHTML(undefined), "");
  const html = examHTML({
    exam: "main", reference: "anthropic/opus", advice: ["glimmer solves 74 %: add as last member <now>"],
    members: [
      { member: "inkling", candidate: "inkling", in_pool: true, status: "passed", why: "clears the bar" },
      { member: "atlas", candidate: "atlas", in_pool: true, status: "missing", why: "no saved report" },
      { member: "max:sonnet", candidate: "anthropic/sonnet", in_pool: true, status: "failed", why: "completes 20 % <low>" },
      { member: "", candidate: "glimmer", in_pool: false, status: "passed", why: "clears the bar" },
    ],
  });
  assert.ok(html.includes("inkling: exam passed") && html.includes("atlas: exam missing") && html.includes("max:sonnet: exam failed"));
  assert.ok(html.includes(`class="tag need" data-exam-status="failed"`) && html.includes(`class="tag q" data-exam-status="missing"`));
  assert.ok(html.includes("completes 20 % &lt;low&gt;") && html.includes("add as last member &lt;now&gt;"));
  assert.ok(!html.includes("glimmer: exam"), "a candidate outside the Pool has advice, no tag");
  const row = choiceRowHTML({ harness: "omp", role: "default", current: "", model: "", change: false, why: "w", skipped: [],
    exam: { exam: "main", reference: "r", members: [], advice: [] } });
  assert.ok(row.includes(`data-exam="main"`));
});
