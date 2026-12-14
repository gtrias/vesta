import { test } from "node:test";
import assert from "node:assert/strict";
import { contourSVG } from "../assets/contours.js";

test("the contour background is one svg of 25 levels, every fifth an index line, and the same every time", () => {
  const svg = contourSVG();
  assert.equal((svg.match(/<path /g) || []).length, 25);
  assert.equal((svg.match(/class="lv ix"/g) || []).length, 5);
  assert.ok(!/NaN|Infinity/.test(svg), "no broken coordinates");
  assert.equal(contourSVG(), svg);
});
