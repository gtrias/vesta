import { test } from "node:test";
import assert from "node:assert/strict";
import { ageText, ceilingHTML, effectHTML, paceText, planRowHTML, plansTableHTML, quotaHTML, resetHTML, usedText, windowName } from "../assets/plans.js";

const NOW = Date.parse("2026-12-08T10:00:00Z");
const at = (min) => new Date(NOW + min * 60000).toISOString();
const reading = (o = {}) => ({ host: "alpaca", provider: "anthropic", limit: "anthropic:7d", used: 0.64, status: "ok", resets_at: at(84 * 60), recorded_at: at(-3), ...o });
const quota = (o = {}) => ({ limit: "anthropic:7d", reading: reading(), stale: false, elapsed: 0.5, pace: 14, surplus: 0, reserved: false, ...o });
const plan = (o = {}) => ({ name: "claude", provider: "anthropic", kind: "subscription", quota: quota(), ceiling: null, effect: "give-way", why: "ahead of Pace by 14 points", ...o });

test("a limit id is shown as its window", () => {
  assert.equal(windowName("anthropic:7d"), "7d");
  assert.equal(windowName("weekly"), "weekly");
});

test("Pace reads in points with its sign, and is an em dash when there is none to give", () => {
  assert.equal(paceText(quota()), "+14 pts");
  assert.equal(paceText(quota({ pace: -40.4 })), "\u221240 pts");
  assert.equal(paceText(quota({ pace: 0.2 })), "0 pts");
  assert.equal(paceText(quota({ stale: true })), "\u2014");
  assert.equal(paceText({ limit: "x", reading: null }), "\u2014");
  assert.equal(paceText(null), "\u2014");
});

test("a reading says which Host read it and how long ago", () => {
  assert.equal(usedText(reading()), "64% used");
  assert.equal(ageText(reading(), NOW), "read by alpaca 3 min ago");
  assert.equal(ageText(reading({ recorded_at: at(-9 * 60) }), NOW), "read by alpaca 9 h ago");
  assert.equal(ageText(reading({ recorded_at: at(-3 * 1440) }), NOW), "read by alpaca 3 d ago");
});

test("a stale quota is marked and shows no gauge", () => {
  const live = quotaHTML(quota(), NOW);
  assert.ok(live.includes("7d · 64% used") && live.includes("pace-tick") && !live.includes("stale"));
  const old = quotaHTML(quota({ stale: true, reading: reading({ recorded_at: at(-540) }) }), NOW);
  assert.ok(old.includes("stale") && !old.includes("pace-tick"));
  assert.ok(quotaHTML(null, NOW).includes("no quota window"));
  assert.ok(quotaHTML({ limit: "zai:30d", reading: null }, NOW).includes("no reading"));
});

test("a reset is a time and how far off it is, or why there is none", () => {
  assert.ok(resetHTML(quota(), NOW).includes("in 3 d 12 h"));
  assert.ok(resetHTML(quota({ reading: reading({ resets_at: "0001-01-01T00:00:00Z" }) }), NOW).includes("unknown"));
  assert.ok(resetHTML(quota({ reading: reading({ resets_at: at(-5) }) }), NOW).includes("renewed since the reading"));
  assert.ok(resetHTML(null, NOW).includes("\u2014"));
});

test("a ceiling that is full is marked, and a stale one says it no longer counts", () => {
  const c = { limit: "anthropic:5h", reading: reading({ limit: "anthropic:5h", used: 0.97, resets_at: at(90) }), stale: false, full: true };
  const full = ceilingHTML(c, NOW);
  assert.ok(full.includes("5h · 97% used") && full.includes("full") && full.includes("resets in 1 h 30 min"));
  const stale = ceilingHTML({ ...c, stale: true }, NOW);
  assert.ok(stale.includes("stale") && !stale.includes("full"));
  assert.ok(ceilingHTML(null, NOW).includes("\u2014"));
});

test("the effect is in plain words, with the server's reason under it; unsafe text is escaped", () => {
  const give = effectHTML(plan());
  assert.ok(give.includes("ahead of Pace, so it goes last") && give.includes("ahead of Pace by 14 points"));
  const none = effectHTML(plan({ effect: "none", why: "on <Pace>" }));
  assert.ok(none.includes("nothing moves") && none.includes("on &lt;Pace&gt;") && !none.includes("tag"));
});

test("a Plan with a stale reading is a muted row", () => {
  assert.ok(planRowHTML(plan({ quota: quota({ stale: true }) }), NOW).startsWith(`<tr class="stale">`));
  assert.ok(planRowHTML(plan(), NOW).startsWith("<tr>"));
});

test("no Plans is an empty state that names vesta/plans.json", () => {
  const html = plansTableHTML([], NOW);
  assert.ok(html.includes("vesta/plans.json") && html.includes("No Plans declared") && !html.includes("<table"));
  const table = plansTableHTML([plan(), plan({ name: "payg", quota: null, effect: "none", why: "pays per token: no quota" })], NOW);
  assert.equal(table.match(/<tr/g).length, 3);
});
