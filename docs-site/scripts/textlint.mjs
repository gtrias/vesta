// The house words that must not come back into public text: the old name, and labels that describe how a screenshot
// was made instead of what it shows. Run by sync.mjs over the documentation (every page, written by hand or generated)
// and the README, and by scripts/landing/landing.mjs check over the landing page.

/**
 * Each rule: what it catches, the pattern, and `allow`, the paths (from the content root of the docs, or from the repo
 * root for the README and the landing page) where the word is the subject and so stays.
 */
export const rules = [
  {
    name: "the old name (llamOS, llos)",
    re: /\bllamos\b|\bllos\b/i,
    // The decisions keep the name of their time, the glossary says once what the project was called, the CLI reference
    // documents `vesta migrate` and `vesta clients rename-roles`, which work on the old names.
    allow: [/^adr\//, /^concepts\/glossary\.md$/, /^reference\/cli\.md$/],
  },
  {
    name: "a label about how a screenshot was made (demo data, fixture, schematic, real output)",
    re: /\bdemo data\b|\bfixtures?\b|\bschematic\b|\breal output\b/i,
    allow: [/^adr\//],
  },
];

/** The problems of one file: `path` is relative to the root the rules' `allow` patterns are written against. */
export function lint(path, text) {
  const problems = [];
  for (const rule of rules) {
    if (rule.allow.some((a) => a.test(path))) continue;
    text.split("\n").forEach((raw, i) => {
      // A link target is a file name, and the ADRs' file names keep the name of their time.
      const line = raw.replace(/\]\([^)]*\)/g, "]");
      const m = rule.re.exec(line);
      if (m) problems.push(`${path}:${i + 1}: ${rule.name}: "${m[0]}"`);
    });
  }
  return problems;
}
