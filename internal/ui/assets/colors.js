// One colour per model alias for the whole page, the same in every view and on every Host (Fleet telemetry spec,
// decision 4). The aliases are the Cookbook's, which every Host shares; an alias's colour is its place in their sorted
// list, so it does not change with what runs or which Host is on screen.
const TOKENS = [
  "--series-inkling", "--series-coder", "--series-3", "--series-4", "--series-5",
  "--series-6", "--series-7", "--series-8", "--series-9",
];
const OTHER = "--series-other";

let order = [];

// setAliases takes the Cookbook's aliases (GET /status "aliases").
export function setAliases(aliases) {
  order = [...new Set(aliases || [])].sort();
}

// colorToken is the CSS custom property for alias in aliases (sorted): one of nine series colours, or the colour of
// other processes for an alias past the ninth or not in the list.
export function colorToken(alias, aliases = order) {
  const i = aliases.indexOf(alias);
  return i >= 0 && i < TOKENS.length ? TOKENS[i] : OTHER;
}

// colorVar is colorToken as a CSS value, for styles.
export function colorVar(alias) {
  return `var(${colorToken(alias)})`;
}

// colorOf is the resolved colour, for canvas drawing.
export function colorOf(alias) {
  return getComputedStyle(document.documentElement).getPropertyValue(colorToken(alias)).trim();
}

// colorKey changes when the colour map does; charts rebuild on it.
export function colorKey() {
  return order.join("|");
}
