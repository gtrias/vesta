// Checks the built site in dist/ before it can be published:
//
// - no built file names what the landing page is checked against (scripts/landing/config.json): the real Host names,
//   their tailnet addresses, the owner's private repositories. The docs are public, and so is everything in dist/;
// - every image a built page shows (<img src>, srcset) is a file of the site, so no page ships a broken picture.
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { BASE, forbidden, loadPrivacy } from "./sync.mjs";

const dist = resolve(dirname(fileURLToPath(import.meta.url)), "../dist");
const bad = forbidden(loadPrivacy()).map((s) => s.toLowerCase());
const textual = /\.(html|xml|txt|md|json|svg|css|js)$/;
const hits = [];
const broken = [];
let files = 0;
let images = 0;

/** Whether the image `ref` on the page at `page` is not a file of the site; another site's image is not checked. */
function missing(ref, page) {
  if (/^(https?:|data:)/.test(ref) || ref.startsWith("//")) return false;
  const path = decodeURI(ref.split(/[?#]/)[0]);
  if (path.startsWith("/")) return !path.startsWith(`${BASE}/`) || !existsSync(join(dist, path.slice(BASE.length)));
  return !existsSync(resolve(dirname(page), path));
}

const walk = (dir) => {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, e.name);
    if (e.isDirectory()) {
      if (e.name !== "pagefind") walk(path); // the search index is compressed fragments of the pages checked here
    } else if (textual.test(e.name)) {
      files++;
      const raw = readFileSync(path, "utf8");
      const text = raw.toLowerCase();
      for (const s of bad) if (text.includes(s)) hits.push(`${path.slice(dist.length + 1)}: "${s}"`);
      if (!e.name.endsWith(".html")) continue;
      for (const [tag] of raw.matchAll(/<img\b[^>]*>/g)) {
        const refs = [/\ssrc="([^"]+)"/.exec(tag)?.[1], ...(/\ssrcset="([^"]+)"/.exec(tag)?.[1].split(",").map((s) => s.trim().split(/\s+/)[0]) ?? [])];
        for (const ref of refs.filter(Boolean)) {
          images++;
          if (missing(ref, path)) broken.push(`${path.slice(dist.length + 1)}: ${ref}`);
        }
      }
    }
  }
};

walk(dist);
if (hits.length) console.error(`check-dist: the built docs name something private:\n  ${hits.join("\n  ")}`);
if (broken.length) console.error(`check-dist: a built page shows an image the site does not have:\n  ${broken.join("\n  ")}`);
if (hits.length || broken.length) process.exit(1);
console.log(`check-dist: ${files} files, nothing private; ${images} images, none missing`);
