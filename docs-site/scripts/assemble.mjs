// Puts the landing page (../site) and the built docs together in one directory, the way getvesta.app serves them:
//
//   OUT/index.html, OUT/assets/…   the landing page, as committed in site/
//   OUT/docs/…                     this site, built with base /docs
//
// Usage: node docs-site/scripts/assemble.mjs OUT
// It builds the docs first (installing the packages when they are not there), so it needs node and the network once.
import { cpSync, existsSync, mkdirSync, rmSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const site = resolve(root, "../site");

export function assemble(out) {
  const run = (cmd, args) => {
    const r = spawnSync(cmd, args, { cwd: root, stdio: "inherit" });
    if (r.status !== 0) throw new Error(`${cmd} ${args.join(" ")} failed`);
  };
  if (!existsSync(join(root, "node_modules"))) run("npm", ["ci"]);
  run("npm", ["run", "build"]);
  if (existsSync(join(site, "docs"))) throw new Error("site/docs exists: the landing page may not claim /docs");
  rmSync(out, { recursive: true, force: true });
  mkdirSync(out, { recursive: true });
  cpSync(site, out, { recursive: true });
  cpSync(join(root, "dist"), join(out, "docs"), { recursive: true });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const out = process.argv[2];
  if (!out) {
    console.error("usage: assemble.mjs OUT");
    process.exit(2);
  }
  assemble(resolve(out));
  console.log(`assemble: ${resolve(out)} holds the landing page and /docs`);
}
