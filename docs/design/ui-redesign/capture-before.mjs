// Captures the current web UI (the baseline of the redesign) from the dev server, 1440 and 390 wide, dark and light.
//   node docs/design/ui-redesign/capture-before.mjs PAIR_URL EMPTY_URL CLAIM_URL OUT_DIR
// PAIR_URL, EMPTY_URL, CLAIM_URL are the pairing URLs of dev servers started with -fixture full, -fixture empty and
// -fixture full -claim-at 1s -claim-for 1h (see AGENTS.md, "Web UI dev server"). ONLY=name,name and SCHEMES=dark|light
// limit the run; the same script captures the "after" images of the implementation.
import { pathToFileURL } from "node:url";
import { mkdirSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
import path from "node:path";
const [full, empty, claim, out] = process.argv.slice(2);
const pw = process.env.PW_CORE ?? `${homedir()}/.cache/vesta-uicheck/node_modules/playwright-core/index.mjs`;
const cd = `${homedir()}/.cache/ms-playwright`;
const chrome = process.env.CHROME ?? readdirSync(cd).filter((d) => d.startsWith("chromium-")).sort().reverse().map((d) => `${cd}/${d}/chrome-linux64/chrome`)[0];
const { chromium } = await import(pathToFileURL(pw).href);
mkdirSync(out, { recursive: true });
const only = process.env.ONLY?.split(",");
const schemes = (process.env.SCHEMES ?? "dark,light").split(",");
const browser = await chromium.launch({ executablePath: chrome });
const sizes = { desktop: { width: 1440, height: 900 }, phone: { width: 390, height: 844 } };

async function pair(url) {
  const ctx = await browser.newContext({ viewport: sizes.desktop });
  const p = await ctx.newPage();
  await p.goto(url);
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  const state = await ctx.storageState();
  await ctx.close();
  return state;
}
const states = { full: await pair(full), empty: await pair(empty), claim: await pair(claim) };

// Each screen: name, server, hash, an optional action after load.
const screens = [
  ["telemetry", "full", "", async (p) => { await p.locator("#vram-chart canvas").waitFor(); await p.waitForTimeout(800); }],
  ["models", "full", "#view=models", async (p) => { await p.locator('#mlist [data-pick="inkling-2-mini"]').click(); await p.waitForTimeout(500); }],
  ["models-draft", "full", "#view=models", async (p) => {
    await p.locator('#mlist [data-pick="inkling-2-mini"]').click();
    await p.locator('[data-edit="dev/inkling-2-mini.dev.256k"]').click();
    await p.locator("#pv-argv").getByText("--ctx").waitFor();
  }],
  ["roles", "full", "#view=roles", async (p) => { await p.locator(".plans-table").waitFor(); }],
  ["fleet", "full", "#host=fleet", async (p) => { await p.locator("#fs-tps canvas").waitFor(); await p.waitForTimeout(500); }],
  ["host-switcher", "full", "", async (p) => {
    await p.locator("#vram-chart canvas").waitFor();
    if (await p.locator("#hostbtn").isVisible()) await p.click("#hostbtn");
    await p.waitForTimeout(300);
  }],
  ["peer", "full", "#host=dev-peer", async (p) => { await p.waitForTimeout(1500); }],
  ["host-down", "full", "#host=dev-down", async (p) => { await p.locator("#view-message h2").waitFor({ timeout: 15000 }); }],
  ["empty-telemetry", "empty", "", async (p) => { await p.waitForTimeout(1500); }],
  ["empty-models", "empty", "#view=models", async (p) => { await p.locator("#mlist .empty").waitFor(); }],
  ["empty-roles", "empty", "#view=roles", async (p) => { await p.locator("#view-roles").getByText("No Plans declared").waitFor(); }],
  ["claimed", "claim", "", async (p) => { await p.waitForTimeout(4000); }],
];
for (const scheme of schemes) for (const [sz, vp] of Object.entries(sizes)) {
  for (const [name, server, hash, act] of screens) {
    if (only && !only.includes(name)) continue;
    const url = { full, empty, claim }[server];
    const ctx = await browser.newContext({ storageState: states[server], viewport: vp, colorScheme: scheme });
    const p = await ctx.newPage();
    await p.goto(new URL("/ui/", url).href + hash);
    await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
    await act(p);
    await p.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" })).then(() => p.waitForTimeout(600)); // a tap in an action scrolls; the sticky top bar belongs at the top of the frame
    await p.screenshot({ path: path.join(out, `${name}-${sz}-${scheme}.png`), fullPage: true });
    await ctx.close();
  }
  // The unpaired page: a fresh browser with no cookie.
  if (only && !only.includes("pair")) continue;
  const ctx = await browser.newContext({ viewport: vp, colorScheme: scheme });
  const p = await ctx.newPage();
  await p.goto(new URL("/ui/", full).href);
  await p.locator("#pair-view").waitFor({ state: "visible", timeout: 15000 });
  await p.waitForTimeout(500);
  await p.screenshot({ path: path.join(out, `pair-${sz}-${scheme}.png`), fullPage: true });
  await ctx.close();
}
await browser.close();
