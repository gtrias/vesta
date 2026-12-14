import { test } from "node:test";
import assert from "node:assert/strict";
import { WINDOW_SECONDS, ago, axisLabels, clock, compact, ctxK, esc, gib, isoDay, num, percent, seconds, stamp, tps, unixSec, until } from "../assets/format.js";

test("esc escapes HTML metacharacters", () => {
  assert.equal(esc(`<b a="1">'&'</b>`), "&lt;b a=&quot;1&quot;&gt;&#39;&amp;&#39;&lt;/b&gt;");
});

test("esc renders null and undefined as empty", () => {
  assert.equal(esc(null), "");
  assert.equal(esc(undefined), "");
});

test("gib converts bytes to GiB with one decimal", () => {
  assert.equal(gib(32 * 1024 ** 3), "32.0");
  assert.equal(gib(9.5 * 1024 ** 3), "9.5");
  assert.equal(gib(null), "—");
  assert.equal(gib(undefined), "—");
});

test("unixSec converts RFC 3339 to unix seconds", () => {
  assert.equal(unixSec("2026-12-01T10:00:00Z"), 1796119200);
});

test("stamp writes one English format whatever the browser locale", () => {
  const sec = new Date(2026, 11, 8, 1, 20, 5).getTime() / 1000;
  assert.equal(stamp(sec, "24h"), "8 Dec, 01:20");
  assert.equal(stamp(sec, "7d"), "8 Dec, 01:20");
  assert.equal(stamp(sec, "1h"), "01:20:05");
  assert.equal(clock(new Date(2026, 11, 8, 13, 5).getTime()), "13:05");
});

test("axisLabels names days for day-sized ticks and midnights, clock times otherwise", () => {
  const at = (d, h, m = 0) => new Date(2026, 11, d, h, m).getTime() / 1000;
  assert.deepEqual(axisLabels([at(7, 0), at(8, 0)], 86400), ["7 Dec", "8 Dec"]);
  assert.deepEqual(axisLabels([at(7, 22), at(8, 0), at(8, 2)], 7200), ["22:00", "8 Dec", "02:00"]);
  assert.deepEqual(axisLabels([at(8, 1, 20), at(8, 1, 25)], 300), ["01:20", "01:25"]);
  assert.deepEqual(axisLabels([null], 300), [null]);
});

test("numbers read short, grouped and with an em dash when absent", () => {
  assert.equal(num(1234.5, 1), "1,234.5");
  assert.equal(num(42), "42");
  assert.equal(num(undefined), "—");
  assert.equal(num(NaN, 1), "—");
  assert.equal(compact(4720763), "4.7M");
  assert.equal(compact(12000000), "12M");
  assert.equal(compact(198253), "198k");
  assert.equal(compact(950), "950");
  assert.equal(ctxK(131072), "128k");
  assert.equal(tps(342.25), "342.3");
  assert.equal(tps(1234.5), "1,235");
});

test("a share of percent has no space before the sign", () => {
  assert.equal(percent(63.6), "64%");
  assert.equal(percent(0), "0%");
  assert.equal(percent(null), "—");
  assert.equal(percent(NaN), "—");
});

test("seconds write seconds with the digits asked", () => {
  assert.equal(seconds(8.42), "8.4 s");
  assert.equal(seconds(0.5, 2), "0.50 s");
  assert.equal(seconds(undefined), "—");
  assert.equal(seconds(NaN), "—");
});

test("windows are as many seconds as their name says", () => {
  assert.deepEqual(WINDOW_SECONDS, { "1h": 3600, "24h": 86400, "7d": 604800 });
});

test("a calendar date reads short whatever the time zone", () => {
  assert.equal(isoDay("2026-11-23"), "23 Nov");
  assert.equal(isoDay("2026-08-05", true), "5 Aug 2026");
  assert.equal(isoDay("2026-08-05T23:59:00Z"), "5 Aug");
  assert.equal(isoDay(""), "");
});

test("the time to a moment keeps the two units that matter", () => {
  const NOW = Date.parse("2026-12-08T10:00:00Z");
  assert.equal(until(NOW + 84 * 3600e3, NOW), "in 3 d 12 h");
  assert.equal(until(NOW + 200 * 60e3, NOW), "in 3 h 20 min");
  assert.equal(until(NOW + 12 * 60e3, NOW), "in 12 min");
  assert.equal(until(NOW + 120 * 60e3, NOW), "in 2 h");
  assert.equal(until(NOW + 96 * 3600e3, NOW), "in 4 d");
  assert.equal(until(NOW - 1000, NOW), "now");
});

test("the time since a moment is in the one unit that fits", () => {
  const NOW = Date.parse("2026-12-08T10:00:00Z");
  assert.equal(ago(NOW - 10e3, NOW), "just now");
  assert.equal(ago(NOW + 60e3, NOW), "just now");
  assert.equal(ago(NOW - 18 * 60e3, NOW), "18 min ago");
  assert.equal(ago(NOW - 9 * 3600e3, NOW), "9 h ago");
  assert.equal(ago(NOW - 3 * 86400e3, NOW), "3 d ago");
});
