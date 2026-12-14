import { test, mock } from "node:test";
import assert from "node:assert/strict";
import {
  adapterOf, argvHTML, blockedText, fieldProblem, argvLines, argvOf, changedKeys, changedLines, debounce, engineParts, fieldGroups, fieldKind, readField,
  shellWord, splitAbout, tokensShort,
} from "../assets/editor.js";

test("fieldKind follows the default's JSON type", () => {
  assert.equal(fieldKind(true), "bool");
  assert.equal(fieldKind(262144), "number");
  assert.equal(fieldKind(0.92), "number");
  assert.equal(fieldKind("fp8"), "text");
  assert.equal(fieldKind(null), "text");
});

test("changedKeys compares exactly, in the defaults' order", () => {
  const defaults = { ctx: 262144, kv: "fp8", mem: 0.8, vision: true };
  const values = { vision: false, ctx: 262144, kv: "int8", mem: "0.8" };
  assert.deepEqual(changedKeys(values, defaults), ["kv", "mem", "vision"]);
  assert.deepEqual(changedKeys({}, defaults), []);
});

test("readField reads numbers strictly and leaves text alone", () => {
  assert.equal(readField("number", { value: " 131072 " }), 131072);
  assert.equal(readField("number", { value: "0.93" }), 0.93);
  assert.equal(readField("number", { value: "128k" }), undefined);
  assert.equal(readField("number", { value: "" }), undefined);
  assert.equal(readField("text", { value: " --x 1 " }), " --x 1 ");
  assert.equal(readField("bool", { checked: false }), false);
});

test("fieldProblem hints at a number field that cannot be saved, and only at that", () => {
  assert.equal(fieldProblem("number", { value: "131072" }), "");
  assert.match(fieldProblem("number", { value: "abc" }), /plain number/);
  assert.match(fieldProblem("number", { value: "  " }), /Enter a number/);
  assert.equal(fieldProblem("text", { value: "abc" }), "");
  assert.equal(fieldProblem("bool", { checked: true }), "");
});

test("blockedText counts the settings that block Save", () => {
  assert.equal(blockedText(1), "Fix the setting marked invalid before saving.");
  assert.equal(blockedText(3), "Fix the 3 settings marked invalid before saving.");
});

test("shellWord quotes only what a shell would split or expand", () => {
  assert.equal(shellWord("--max-context"), "--max-context");
  assert.equal(shellWord("/models/coder/gguf/x.gguf"), "/models/coder/gguf/x.gguf");
  assert.equal(shellWord('{"method":"mtp"}'), `'{"method":"mtp"}'`);
  assert.equal(shellWord("it's"), `'it'"'"'s'`);
  assert.equal(shellWord(""), "''");
});

test("argvOf reads a host command, or a container's entrypoint and arguments", () => {
  assert.deepEqual(argvOf({ kind: "host", command: ["/opt/basalt", "serve"] }), ["/opt/basalt", "serve"]);
  assert.deepEqual(argvOf({ kind: "", entrypoint: ["vllm"], args: ["serve", "--x"] }), ["vllm", "serve", "--x"]);
  assert.deepEqual(argvOf(undefined), []);
});

test("argvLines puts each flag on a line with its values", () => {
  assert.deepEqual(argvLines(["/app/llama-server", "-m", "/m.gguf", "-c", "65536", "--jinja", "--port", "8080"]), [
    ["/app/llama-server"], ["-m", "/m.gguf"], ["-c", "65536"], ["--jinja"], ["--port", "8080"],
  ]);
});

test("changedLines marks the lines the base lacks, matching repeated lines once each", () => {
  const base = argvLines(["b", "--kv", "fp8", "--x", "--x", "--max-context", "262144"]);
  const now = argvLines(["b", "--kv", "fp8", "--x", "--x", "--x", "--max-context", "131072"]);
  assert.deepEqual(changedLines(now, base), [false, false, false, false, true, true]);
});

test("argvHTML escapes, quotes, continues lines and marks changes", () => {
  const html = argvHTML(["b", "--kw", '{"a":1}', "--n", "2"], ["b", "--kw", '{"a":1}', "--n", "1"]);
  assert.equal(html,
    `<span class="cl first">b \\</span><span class="cl">--kw &#39;{&quot;a&quot;:1}&#39; \\</span><span class="cl"><mark>--n 2</mark></span>`);
  assert.ok(!argvHTML(["b", "--n", "2"]).includes("<mark>"));
});

test("splitAbout keeps short notes whole and puts the tail of long ones behind More", () => {
  assert.deepEqual(splitAbout("Short note."), { lead: "Short note.", more: "" });
  const long = `${"First part of the note, long enough to keep. ".repeat(4)}Then the measurements. ${"x ".repeat(200)}`;
  const { lead, more } = splitAbout(long);
  assert.ok(lead.length <= 281 && lead.endsWith(".") && more.length > 0);
  assert.equal(`${lead} ${more}`, long.trim());
});

test("fieldGroups orders settings into groups and sends unknown ones to Launch", () => {
  const groups = fieldGroups({ extra: "", vision: true, kv: "fp8", ctx: 1, ready: "4s", think: "qwen3" });
  assert.deepEqual(groups, [
    { title: "Context and memory", keys: ["ctx", "kv"] },
    { title: "Vision", keys: ["vision"] },
    { title: "Parsers", keys: ["think"] },
    { title: "Launch", keys: ["ready", "extra"] },
  ]);
});

test("engineParts names known engines and keeps the variant after them", () => {
  assert.deepEqual(engineParts("exllamav3-nvme-b70"), { name: "ExLlamaV3", variant: "nvme-b70" });
  assert.deepEqual(engineParts("llama.cpp"), { name: "llama.cpp", variant: "" });
  assert.deepEqual(engineParts("maya-ik2"), { name: "maya-ik2", variant: "" });
});

test("tokensShort writes whole thousands of tokens as k", () => {
  assert.equal(tokensShort(196608), "192k");
  assert.equal(tokensShort(150000), "");
  assert.equal(tokensShort(1), "");
  assert.equal(tokensShort("fp8"), "");
});

test("debounce runs once, after the last call of a burst", () => {
  mock.timers.enable({ apis: ["setTimeout"] });
  try {
    const calls = [];
    const d = debounce((v) => calls.push(v), 300);
    d(1);
    mock.timers.tick(200);
    d(2);
    mock.timers.tick(299);
    assert.deepEqual(calls, []);
    mock.timers.tick(1);
    assert.deepEqual(calls, [2]);
  } finally {
    mock.timers.reset();
  }
});

test("adapterOf sends no adapter for empty fields and trims typed ones", () => {
  assert.equal(adapterOf({ weights: "", path: "  " }), null);
  assert.deepEqual(adapterOf({ weights: " org/lora@abc ", path: "lora.gguf\n" }), { weights: "org/lora@abc", path: "lora.gguf" });
  assert.deepEqual(adapterOf({ weights: "", path: "lora.gguf" }), { weights: "", path: "lora.gguf" });
});
