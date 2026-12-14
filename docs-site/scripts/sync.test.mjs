import assert from "node:assert/strict";
import test from "node:test";
import { anchorMap, escapeAngles, forbidden, glossary, landingTokens, readmePage, rewriteLinks, scrub, section } from "./sync.mjs";

const privacy = {
  aliases: { hostone: "alpaca", hosttwo: "vicuna" },
  addresses: { "100.1.2.3": "hostone" },
  private: ["github.com/gtrias/vesta-cookbook"],
};

test("scrub names no real Host, address or private repository", () => {
  const out = scrub(
    "hostone at 100.1.2.3 and hosttwo (kata ab12); Clone the Cookbook, `https://github.com/gtrias/vesta-cookbook`, here or https://github.com/gtrias/vesta-cookbook",
    privacy,
  );
  assert.equal(out, "alpaca at alpaca and vicuna; Clone the Cookbook (your own git repo), here or your Cookbook repo");
  for (const s of forbidden(privacy)) assert.ok(!out.toLowerCase().includes(s.toLowerCase()), s);
});

test("a link to a repo file becomes text, a link to an ADR or a heading becomes a page of the site", () => {
  const anchors = new Map([["pools", "/docs/guides/pools/"], ["hostjson", "/docs/reference/settings/#hostjson"]]);
  const md =
    "[a](#pools) [b](#hostjson) [c](#commands) [d](docs/adr/0011-x-y.md) [e](0002-z.md#why) [f](docs/superpowers/specs/2026-12-07-plans.md) " +
    "[g](CONTEXT.md) [h](https://example.com/a.md)";
  assert.equal(
    rewriteLinks(md, anchors, "t"),
    "[a](/docs/guides/pools/) [b](/docs/reference/settings/#hostjson) [c](/docs/reference/cli/) [d](/docs/adr/0011-x-y/) " +
      "[e](/docs/adr/0002-z/#why) f [g](/docs/concepts/glossary/) [h](https://example.com/a.md)",
  );
  assert.throws(() => rewriteLinks("[x](#nowhere)", anchors, "t"), /points at no heading/);
});

test("a screenshot becomes a figure at half its pixels; a missing, foreign or unlabelled image fails the page", () => {
  const anchors = new Map();
  const shot = "![The Models view](docs-site/public/shots/models.png)";
  assert.equal(
    rewriteLinks(`text\n\n${shot}\n\nmore`, anchors, "t"),
    'text\n\n<figure class="vesta-shot"><a href="/docs/shots/models.png"><img class="shot" src="/docs/shots/models.png" width="1440" height="900" ' +
      `alt="The Models view" loading="lazy" decoding="async"></a></figure>\n\nmore`,
  );
  assert.match(rewriteLinks(`see ${shot} inline`, anchors, "t"), /^see <img class="shot" [^>]+> inline$/);
  assert.throws(() => rewriteLinks("![gone](docs-site/public/shots/gone.png)", anchors, "t"), /gone\.png is missing/);
  assert.throws(() => rewriteLinks("![logo](site/assets/models-demo.png)", anchors, "t"), /not a screenshot under/);
  assert.throws(() => rewriteLinks("![remote](https://example.com/a.png)", anchors, "t"), /not a screenshot under/);
  assert.throws(() => rewriteLinks("![](docs-site/public/shots/models.png)", anchors, "t"), /no alt text/);
});

test("the docs read the landing page's tokens and fonts, and refuse a landing without them", () => {
  const html =
    '<link href="https://fonts.googleapis.com/css2?family=X&display=swap" rel="stylesheet">\n<style>\n' +
    ":root{--ink:#071d46;--orange:#fd5b08;--ivory:#f6f0df;--line:#c8c0aa;--white:#fffdf6;--display:'Z',serif;--label:'B',sans-serif;--body:'D',sans-serif}a{color:red}\n" +
    ":root{--mono:ui-monospace,monospace;--ink-line:#33456b;--terminal:#04142f}\n.terminal .ok{color:#8be0b0}.terminal .dim{color:#b9c2d3}\n</style>\n" +
    '<style id="vesta-vars">:root { --fit: 1; }</style>';
  const { vars, fonts } = landingTokens(html);
  assert.equal(fonts, "https://fonts.googleapis.com/css2?family=X&display=swap");
  assert.equal(vars["--ink"], "#071d46");
  assert.equal(vars["--display"], "'Z',serif");
  assert.equal(vars["--terminal-ok"], "#8be0b0");
  assert.equal(vars["--fit"], undefined);
  assert.throws(() => landingTokens(html.replace("--orange:#fd5b08;", "")), /sets no --orange/);
  assert.throws(() => landingTokens(html.replace(/<link[^>]*>/, "")), /no Google Fonts/);
});

test("<word> outside code is escaped, inside code and fences it is not", () => {
  const md = 'Show on <host> and `<store>/x`\n```\n<a href="x">\n```\n';
  assert.equal(escapeAngles(md), 'Show on &lt;host> and `<store>/x`\n```\n<a href="x">\n```\n');
});

const readme = [
  "# T", "", "intro", "",
  "## One", "", "text [x](#sub-one) and [self](#one)", "", "### Sub one", "", "```", "# not a heading", "```", "",
  "#### Deep", "", "d", "",
  "## Two", "", "two", "",
  "### Part", "", "p", "",
].join("\n");

test("a section stops at the next heading of its level and ignores # inside fences", () => {
  const body = section(readme, 2, "One").map((l) => l.text);
  assert.ok(body.includes("# not a heading"));
  assert.ok(!body.includes("## Two"));
});

test("a single-section page drops its heading and starts sub-headings at ##; a combined page keeps each at ##", () => {
  const pages = [
    { dir: "g", slug: "one", title: "One", order: 1, from: [[2, "One"]], description: "d" },
    { dir: "g", slug: "both", title: "Both", order: 2, from: [[2, "One"], [2, "Two"]], description: "d" },
  ];
  const anchors = anchorMap(readme, [pages[0]]);
  assert.equal(anchors.get("one"), "/docs/g/one/");
  assert.equal(anchors.get("sub-one"), "/docs/g/one/#sub-one");
  const single = readmePage(readme, pages[0], anchors, privacy);
  assert.match(single, /^title: "One"$/m);
  assert.match(single, /^## Sub one$/m);
  assert.match(single, /^### Deep$/m);
  assert.match(single, /\[x\]\(\/docs\/g\/one\/#sub-one\) and \[self\]\(\/docs\/g\/one\/\)/);
  const both = readmePage(readme, pages[1], anchorMap(readme, [pages[1]]), privacy);
  assert.match(both, /^## One$/m);
  assert.match(both, /^## Two$/m);
  assert.match(both, /^### Sub one$/m);
});

test("the glossary makes each term a heading and its Avoid line a sentence", () => {
  const md = "# V\n\nIntro.\n\n## Language\n\n### Group\n\n**Host**:\nOne machine.\n_Avoid_: node, box\n\n**Fleet**:\nHosts.\n";
  const out = glossary(md, privacy);
  assert.match(out, /^## Group$/m);
  assert.match(out, /^### Host\n\nOne machine\.\n\n\*Avoid:\* node, box$/m);
  assert.match(out, /^### Fleet$/m);
  assert.throws(() => glossary("# V\n\n## Language\n\nstray line\n", privacy), /neither a group, a term nor blank/);
});
