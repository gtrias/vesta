import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { CHOICES, THEME_KEY, choiceOf, loadChoice, next, resolve, saveChoice } from "../assets/theme.js";

const memory = () => {
  const m = new Map();
  return { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => m.set(k, v), removeItem: (k) => m.delete(k), m };
};
const refusing = { getItem() { throw new Error("denied"); }, setItem() { throw new Error("denied"); }, removeItem() { throw new Error("denied"); } };

test("a stored value that is not Dark or Light is Auto", () => {
  assert.deepEqual(CHOICES, ["auto", "dark", "light"]);
  assert.equal(choiceOf("dark"), "dark");
  assert.equal(choiceOf("light"), "light");
  for (const v of [null, "", "auto", "LIGHT", "sepia"]) assert.equal(choiceOf(v), "auto");
});

test("Auto shows the OS's theme; a pick shows itself whatever the OS says", () => {
  assert.equal(resolve("auto", true), "light");
  assert.equal(resolve("auto", false), "dark");
  assert.equal(resolve("dark", true), "dark");
  assert.equal(resolve("light", false), "light");
});

test("the theme button goes Auto, Dark, Light and round again", () => {
  assert.deepEqual(["auto", "dark", "light"].map(next), ["dark", "light", "auto"]);
});

test("a pick is kept and Auto is the absence of a key", () => {
  const s = memory();
  saveChoice(s, "light");
  assert.equal(s.m.get(THEME_KEY), "light");
  assert.equal(loadChoice(s), "light");
  saveChoice(s, "auto");
  assert.equal(s.m.has(THEME_KEY), false);
  assert.equal(loadChoice(s), "auto");
});

test("a browser that refuses storage has Auto and does not throw", () => {
  assert.equal(loadChoice(refusing), "auto");
  assert.doesNotThrow(() => saveChoice(refusing, "dark"));
});

test("the inline script in index.html reads the key theme.js writes, before the stylesheet", () => {
  const html = readFileSync(new URL("../assets/index.html", import.meta.url), "utf8");
  const script = html.indexOf(`localStorage.getItem("${THEME_KEY}")`);
  assert.ok(script > 0, "index.html does not read the theme key");
  assert.ok(script < html.indexOf('href="style.css"'), "the theme is set after the stylesheet is requested");
});
