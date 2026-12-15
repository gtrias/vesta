import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { lint } from "./textlint.mjs";
import { checkTree, escapeAngles, forbidden, glossary, landingTokens, rewriteLinks, scrub, skillPage } from "./sync.mjs";

const privacy = {
  aliases: { hostone: "alpaca", hosttwo: "vicuna" },
  addresses: { "100.1.2.3": "hostone" },
  private: ["github.com/example/private-cookbook"],
};

test("scrub names no real Host or address", () => {
  const out = scrub("hostone at 100.1.2.3 and hosttwo", privacy);
  assert.equal(out, "alpaca at alpaca and vicuna");
  for (const s of forbidden(privacy)) assert.ok(!out.toLowerCase().includes(s.toLowerCase()), s);
});

test("the owner's handles, internal references and the private list are forbidden in every page", () => {
  const bad = forbidden(privacy);
  for (const s of ["gtrias", "genartr", "docs/superpowers", "kata ", "github.com/example/private-cookbook", "hostone", "100.1.2.3"]) {
    assert.ok(bad.includes(s), s);
  }
});

test("a page written by hand is checked too: a file under the content tree that names something forbidden fails", () => {
  const dir = mkdtempSync(join(tmpdir(), "vesta-docs-"));
  try {
    mkdirSync(join(dir, "guides"));
    writeFileSync(join(dir, "guides/ok.md"), "Clone your Cookbook repo.\n");
    checkTree(dir, forbidden(privacy));
    writeFileSync(join(dir, "guides/bad.md"), "Clone github.com/gtrias/anything.\n");
    assert.throws(() => checkTree(dir, forbidden(privacy)), /bad\.md contains "gtrias"/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("a link to a repo file becomes text, a link to an ADR or CONTEXT.md becomes a page of the site", () => {
  const md =
    "[d](docs/adr/0011-x-y.md) [e](0002-z.md#why) [f](docs/superpowers/specs/2026-12-07-plans.md) " +
    "[g](CONTEXT.md) [h](https://example.com/a.md)";
  assert.equal(
    rewriteLinks(md, "t"),
    "[d](/docs/adr/0011-x-y/) [e](/docs/adr/0002-z/#why) f [g](/docs/concepts/glossary/) [h](https://example.com/a.md)",
  );
  assert.throws(() => rewriteLinks("[x](#nowhere)", "t"), /points at no page/);
  assert.throws(() => rewriteLinks("![x](a.png)", "t"), /not supported/);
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

test("the glossary makes each term a heading and its Avoid line a sentence", () => {
  const md = "# V\n\nIntro.\n\n## Language\n\n### Group\n\n**Host**:\nOne machine.\n_Avoid_: node, box\n\n**Fleet**:\nHosts.\n";
  const out = glossary(md, privacy);
  assert.match(out, /^## Group$/m);
  assert.match(out, /^### Host\n\nOne machine\.\n\n\*Avoid:\* node, box$/m);
  assert.match(out, /^### Fleet$/m);
  assert.throws(() => glossary("# V\n\n## Language\n\nstray line\n", privacy), /neither a group, a term nor blank/);
});

test("the skill page is its introduction followed by the text of SKILL.md in a fence longer than any inside it", () => {
  const out = skillPage("# Skill\n\n```sh\nvesta ps\n```\n", "---\ntitle: \"S\"\n---\n\nIntro.\n");
  assert.match(out, /^---\ntitle: "S"\n---\n\nIntro\.\n\n## The text of SKILL\.md\n/);
  assert.match(out, /````markdown title="SKILL\.md" wrap\n# Skill\n\n```sh\nvesta ps\n```\n````\n$/);
});

test("the text lint refuses the old name and screenshot-making labels where they are not the subject", () => {
  assert.deepEqual(lint("guides/run-models.md", "Fine text.\n"), []);
  assert.match(lint("guides/run-models.md", "a\nmove from llos.service")[0], /^guides\/run-models\.md:2: the old name/);
  assert.match(lint("site/index.html", "<img alt=\"A screen, using demo data.\">")[0], /demo data/);
  assert.match(lint("README.md", "the fixture hosts")[0], /fixture/);
  assert.match(lint("guides/x.md", "the games schematic")[0], /schematic/);
  assert.deepEqual(lint("adr/0014-the-project-is-called-vesta.md", "llamOS and llos, fixture data"), []);
  assert.deepEqual(lint("reference/cli.md", "Moves a Host from llamOS"), []);
});
