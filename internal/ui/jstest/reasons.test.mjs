import { test } from "node:test";
import assert from "node:assert/strict";
import { EFFECTS, POOL_REASONS, effectText, memberName, poolReasonShort, poolReasonText, poolTag, skipText } from "../assets/reasons.js";

test("every Pool reason the endpoint writes has words", () => {
  assert.deepEqual(Object.keys(POOL_REASONS).sort(), ["context", "first", "ready"]);
  assert.equal(poolReasonText("ready"), "already loaded");
  assert.equal(poolReasonText("context"), "most context");
});

test("poolTag names the Pool and, when there is one, the reason in words; an unknown code stays as it came", () => {
  assert.equal(poolTag("auto", "first"), "auto · first that fits");
  assert.equal(poolTag("auto", ""), "auto");
  assert.equal(poolTag("auto", "newcode"), "auto · newcode");
});

test("every Plan effect has words, and a sentence from the server is not touched", () => {
  assert.deepEqual(Object.keys(EFFECTS).sort(), ["first", "give-way", "none", "out"]);
  assert.equal(effectText("give-way"), "ahead of Pace, so it goes last");
  assert.equal(effectText("out"), "out of quota");
  assert.equal(effectText("plan claude: ahead of Pace by 14 points"), "plan claude: ahead of Pace by 14 points");
});

test("a member is named by its model, and a skip reads as a sentence", () => {
  assert.equal(memberName("claude:claude-opus-4-5"), "claude-opus-4-5");
  assert.equal(memberName("qwen4"), "qwen4");
  assert.equal(skipText({ member: "claude:claude-opus-4-5", why: "give-way" }), "Skipped claude-opus-4-5: ahead of Pace, so it goes last");
  assert.equal(skipText({ member: "qwen4", why: "not loaded on any Host" }), "Skipped qwen4: not loaded on any Host");
});

test("the table's Pool column says each reason in a word or two, and an unknown one as it came", () => {
  for (const code of Object.keys(POOL_REASONS)) assert.ok(poolReasonShort(code).length <= 12, code);
  assert.equal(poolReasonShort("ready"), "loaded");
  assert.equal(poolReasonShort("first"), "first fit");
  assert.equal(poolReasonShort("odd"), "odd");
});
