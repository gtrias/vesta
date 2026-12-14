// Exports the mockups (OpenDesign sources in docs/design/ui-redesign/src/b.html) as PNGs:
//   node docs/design/ui-redesign/export.mjs            -> docs/design/ui-redesign/b/SCREEN-{desktop,phone}-{dark,light}.png
// Needs playwright-core and Chromium like scripts/uicheck.sh (PW_CORE, CHROME override the defaults).
import { pathToFileURL } from "node:url";
import { mkdirSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
import path from "node:path";
const here = path.dirname(new URL(import.meta.url).pathname);
const pw = process.env.PW_CORE ?? `${homedir()}/.cache/vesta-uicheck/node_modules/playwright-core/index.mjs`;
const cd = `${homedir()}/.cache/ms-playwright`;
const chrome = process.env.CHROME ?? readdirSync(cd).filter((d) => d.startsWith("chromium-")).sort().reverse().map((d) => `${cd}/${d}/chrome-linux64/chrome`)[0];
const { chromium } = await import(pathToFileURL(pw).href);
export const screens = ["telemetry", "models", "replay", "draft", "roles", "fleet", "host-switcher", "peer", "host-down", "claimed", "start-failed", "pair", "clients", "empty-telemetry", "empty-models", "empty-roles"];
const sizes = { desktop: { width: 1440, height: 900 }, phone: { width: 390, height: 844 } };
const browser = await chromium.launch({ executablePath: chrome });
for (const dir of ["b"]) {
  mkdirSync(path.join(here, dir), { recursive: true });
  for (const theme of ["dark", "light"]) for (const [sz, vp] of Object.entries(sizes)) {
    const ctx = await browser.newContext({ viewport: vp, colorScheme: theme });
    const p = await ctx.newPage();
    const errors = [];
    p.on("pageerror", (e) => errors.push(String(e)));
    for (const s of screens) {
      await p.goto(pathToFileURL(path.join(here, "src", `${dir}.html`)).href + `?screen=${s}&theme=${theme}`);
      await p.waitForTimeout(250);
      await p.screenshot({ path: path.join(here, dir, `${s}-${sz}-${theme}.png`), fullPage: true });
    }
    if (errors.length) console.error(dir, theme, sz, errors);
    await ctx.close();
  }
}
await browser.close();
