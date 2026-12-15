// Every inline copy of the logo in the HTML files matches the shapes of its brand/ source, byte for byte.
// An inline svg is a copy when it holds a brand file's evenodd path; its shapes are what follows the opening tag.
import { readFileSync, readdirSync } from 'node:fs';

const inner = (s) => s.slice(s.indexOf('>') + 1, s.lastIndexOf('</svg>')).trim();
const brand = readdirSync('brand').filter((f) => /^vesta-(mark|mark-small|lockup)\.svg$/.test(f))
  .map((f) => ({ f, shapes: inner(readFileSync(`brand/${f}`, 'utf8')) }));
const pathOf = (s) => /<path fill-rule="evenodd" d="[^"]*"/.exec(s)?.[0];
const files = ['site/index.html', 'internal/ui/assets/index.html'];
let bad = 0, seen = 0;
for (const file of files) {
  for (const m of readFileSync(file, 'utf8').matchAll(/<svg\b[^>]*>(?:(?!<\/svg>)[\s\S])*<\/svg>/g)) {
    const p = pathOf(m[0]);
    if (!p) continue;
    const src = brand.find((b) => pathOf(b.shapes) === p);
    seen++;
    if (!src) { console.log(`${file}: inline logo matches no brand/ file's outline`); bad = 1; continue; }
    if (inner(m[0]) !== src.shapes) { console.log(`${file}: inline logo differs from brand/${src.f}`); bad = 1; }
  }
}
if (!seen) { console.log('no inline logo found'); bad = 1; }
process.exit(bad);
