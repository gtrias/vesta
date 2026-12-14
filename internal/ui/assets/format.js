// Pure helpers: escaping and number and time formatting. No state, no DOM.

const ESC = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
export const GIB = 1024 ** 3;

// WINDOW_SECONDS is how many seconds each chart window shows, by the id GET /series and GET /requests take.
export const WINDOW_SECONDS = { "1h": 3600, "24h": 86400, "7d": 604800 };

// esc makes a value safe to place in innerHTML.
export function esc(value) {
  return String(value ?? "").replace(/[&<>"']/g, (c) => ESC[c]);
}

// gib formats a byte count as GiB, or an em dash when the value is absent.
export function gib(bytes, digits = 1) {
  if (bytes === null || bytes === undefined || Number.isNaN(bytes)) return "—";
  return (bytes / GIB).toFixed(digits);
}

// unixSec turns an RFC 3339 timestamp from the API into unix seconds (NaN if invalid).
export function unixSec(value) {
  return Math.floor(new Date(value).getTime() / 1000);
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const two = (n) => String(n).padStart(2, "0");

// clock writes a time as "01:20", in the browser's time zone and always in English: the page never reads the
// browser's locale for dates. at is a Date or milliseconds; seconds adds ":05".
export function clock(at, seconds = false) {
  const d = new Date(at);
  return `${two(d.getHours())}:${two(d.getMinutes())}${seconds ? `:${two(d.getSeconds())}` : ""}`;
}

// unitLabel is a yield unit's name as the page shows it: "idol-demo" for "idol-demo.service".
export function unitLabel(unit) {
  return unit.replace(/\.service$/, "");
}

// day writes a date as "8 Dec".
export function day(at) {
  const d = new Date(at);
  return `${d.getDate()} ${MONTHS[d.getMonth()]}`;
}

// isoDay writes the date a "2026-11-23" or "2026-11-23T10:00:00Z" text names as "23 Nov", or "23 Nov 2026" with the
// year, whatever the browser's time zone; "" when the text is no date.
export function isoDay(text, year = false) {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(text || "");
  if (!m) return "";
  const d = `${Number(m[3])} ${MONTHS[Number(m[2]) - 1]}`;
  return year ? `${d} ${m[1]}` : d;
}

// ago says how long before nowMs atMs was, in the one unit that fits: "just now", "3 min ago", "9 h ago", "3 d ago".
export function ago(atMs, nowMs) {
  const min = Math.max(Math.round((nowMs - atMs) / 60000), 0);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  if (min < 2880) return `${Math.floor(min / 60)} h ago`;
  return `${Math.floor(min / 1440)} d ago`;
}

// until is how long from nowMs to atMs, to the two units a reader needs, a zero unit left out: "in 3 d 12 h", "in 2 h",
// "in 5 h 20 min", "in 12 min"; "now" when atMs has come.
export function until(atMs, nowMs) {
  const min = Math.round((atMs - nowMs) / 60000);
  if (min <= 0) return "now";
  const d = Math.floor(min / 1440);
  const h = Math.floor((min % 1440) / 60);
  if (d > 0) return h > 0 ? `in ${d} d ${h} h` : `in ${d} d`;
  if (h > 0) return min % 60 > 0 ? `in ${h} h ${min % 60} min` : `in ${h} h`;
  return `in ${min} min`;
}

// stamp formats unix seconds as "01:20:05" for the one-hour window and "8 Dec, 01:20" for every other use.
export function stamp(sec, win) {
  const ms = sec * 1000;
  return win === "1h" ? clock(ms, true) : `${day(ms)}, ${clock(ms)}`;
}

// axisLabels labels the ticks of a time axis (splits in unix seconds, incr the tick spacing in seconds): "8 Dec" for
// day-sized ticks and at each midnight, "01:20" otherwise, with seconds under a minute.
export function axisLabels(splits, incr) {
  return splits.map((t) => {
    if (t == null) return null;
    const d = new Date(t * 1000);
    const midnight = d.getHours() === 0 && d.getMinutes() === 0 && d.getSeconds() === 0;
    return incr >= 86400 || midnight ? day(d) : clock(d, incr < 60);
  });
}

// num formats a number with a fixed number of decimals, or an em dash when absent.
export function num(value, digits = 0) {
  if (value === null || value === undefined || Number.isNaN(value)) return "—";
  return Number(value).toLocaleString("en-US", { minimumFractionDigits: digits, maximumFractionDigits: digits });
}

// percent writes a share in whole percent with no space before the sign, "64%", or an em dash when absent. The one
// percent style of the page, as the CLI writes it.
export function percent(value) {
  return value === null || value === undefined || Number.isNaN(value) ? "—" : `${Math.round(value)}%`;
}

// seconds formats a duration in seconds with digits decimals (one by default), or an em dash when absent.
export function seconds(s, digits = 1) {
  return s === null || s === undefined || Number.isNaN(s) ? "—" : `${Number(s).toFixed(digits)} s`;
}

// compact writes large counts short: 4720763 as "4.7M", 198253 as "198k".
export function compact(n) {
  if (n >= 1e6) return `${(n / 1e6).toFixed(1).replace(/\.0$/, "")}M`;
  if (n >= 1e3) return `${Math.round(n / 1e3)}k`;
  return String(n);
}

// ctxK writes a context length in tokens as thousands of 1024: 131072 as "128k".
export function ctxK(n) {
  return `${Math.round(n / 1024)}k`;
}

// tps writes a speed in tokens per second: one decimal, whole and grouped from 1000.
export function tps(n) {
  return n >= 1000 ? Math.round(n).toLocaleString("en-US") : n.toFixed(1);
}
