// The Plans card of the Roles view: each Plan's quota against Pace, what that does to its models, when the window
// resets and its ceiling, as GET /plans?fleet=1 answers (quota.PlanState). Pure, for jstest: the view loads and places it.
import { ago, clock, day, esc, percent, until } from "./format.js";
import { effectText } from "./reasons.js";

const MINUS = "\u2212";

// windowName is a limit id's window: "anthropic:7d" is "7d". An id with no colon is returned as is.
export function windowName(limit) {
  const i = limit.indexOf(":");
  return i < 0 ? limit : limit.slice(i + 1);
}

// hasReset is whether a reading names when its window resets: Go sends a zero time when omp recorded none.
export function hasReset(reading) {
  return new Date(reading.resets_at).getFullYear() > 1;
}

// usedText is how much of a window a reading says is used: "64% used".
export function usedText(reading) {
  return `${percent(reading.used * 100)} used`;
}

// paceText is a quota's Pace in points, "+14 pts" ahead and "−40 pts" behind; an em dash when it has none to give (no
// reading, or one too old to count).
export function paceText(q) {
  if (!q?.reading || q.stale) return "\u2014";
  const p = Math.round(q.pace);
  if (p === 0) return "0 pts";
  return `${p > 0 ? "+" : MINUS}${Math.abs(p)} pts`;
}

// ageText is how long ago a reading was recorded and by which Host: "read by alpaca 3 min ago".
export function ageText(reading, nowMs) {
  return `read by ${reading.host} ${ago(new Date(reading.recorded_at).getTime(), nowMs)}`;
}

const STALE_TAG = (title) => `<span class="tag q" title="${esc(title)}">stale</span>`;

// resetHTML is the Resets cell: the local time and how far off it is, or why there is none.
export function resetHTML(q, nowMs) {
  const r = q?.reading;
  if (!r) return `<span class="muted">\u2014</span>`;
  if (!hasReset(r)) return `<span class="muted">unknown</span>`;
  const at = new Date(r.resets_at).getTime();
  if (at <= nowMs) return `<span class="muted">renewed since the reading</span>`;
  return `<div>${esc(day(at))}, ${esc(clock(at))}</div><div class="fine">${esc(until(at, nowMs))}</div>`;
}

// quotaHTML is the Used cell: how much of the quota window is used against the share of it that has passed, with
// the reading's age underneath. A stale reading is marked and its Pace left out.
export function quotaHTML(q, nowMs) {
  if (!q) return `<span class="muted">no quota window</span>`;
  const r = q.reading;
  if (!r) return `<div>${esc(windowName(q.limit))}</div><div class="fine">no reading</div>`;
  const used = Math.min(Math.max(r.used, 0), 1) * 100;
  const gauge = q.stale ? "" :
    `<span class="pace-bar" aria-hidden="true"><span class="pace-fill" style="width:${used.toFixed(0)}%"></span>` +
    `<span class="pace-tick" style="left:${(q.elapsed * 100).toFixed(0)}%"></span></span>`;
  const why = q.stale ? ` ${STALE_TAG(`${ageText(r, nowMs)}; it no longer counts`)}` : "";
  return `<div>${esc(windowName(q.limit))} · ${esc(usedText(r))}${why}</div>${gauge}<div class="fine">${esc(ageText(r, nowMs))}</div>`;
}

// ceilingHTML is the Ceiling cell: the short window's use, "full" while it takes the Plan's models out.
export function ceilingHTML(c, nowMs) {
  if (!c) return `<span class="muted">\u2014</span>`;
  const r = c.reading;
  if (!r) return `<div>${esc(windowName(c.limit))}</div><div class="fine">no reading</div>`;
  const mark = c.stale ? ` ${STALE_TAG(`${ageText(r, nowMs)}; it no longer counts`)}` : c.full ? ` <span class="tag need">full</span>` : "";
  const reset = !c.stale && hasReset(r) && new Date(r.resets_at).getTime() > nowMs
    ? `<div class="fine">resets ${esc(until(new Date(r.resets_at).getTime(), nowMs))}</div>` : "";
  return `<div>${esc(windowName(c.limit))} · ${esc(usedText(r))}${mark}</div>${reset}`;
}

// effectHTML says in plain words what the Plan's state does to its models, with the server's reason under it.
export function effectHTML(p) {
  const words = effectText(p.effect);
  const word = p.effect === "none" ? esc(words) : `<span class="tag${p.effect === "first" ? "" : " need"}">${esc(words)}</span>`;
  return `<div>${word}</div>${p.why ? `<div class="fine">${esc(p.why)}</div>` : ""}`;
}

// planRowHTML is one Plan's row.
export function planRowHTML(p, nowMs) {
  const stale = Boolean(p.quota?.stale || p.ceiling?.stale);
  return `<tr${stale ? ` class="stale"` : ""}><td class="strong"><div>${esc(p.name)}</div><div class="fine">${esc(p.provider)} · ${esc(p.kind)}</div></td>` +
    `<td class="wrap" data-label="Quota">${quotaHTML(p.quota, nowMs)}</td>` +
    `<td class="wrap num" data-label="Pace">${esc(paceText(p.quota))}</td>` +
    `<td class="wrap" data-label="Effect">${effectHTML(p)}</td>` +
    `<td class="wrap" data-label="Resets">${resetHTML(p.quota, nowMs)}</td>` +
    `<td class="wrap" data-label="Ceiling">${ceilingHTML(p.ceiling, nowMs)}</td></tr>`;
}

// plansTableHTML is the Plans' table, or the empty state naming the file that declares them.
export function plansTableHTML(plans, nowMs) {
  if (!plans.length) {
    return `<p class="empty"><span class="empty-h">No Plans declared</span>` +
      `<span class="empty-p">The Cookbook's vesta/plans.json declares how each cloud Provider is paid for; with it, Pace shows here.</span></p>`;
  }
  return `<div class="roles-harness"><div class="table-wrap" role="region" tabindex="0" aria-label="Plans table"><table class="roles-table plans-table"><thead><tr>` +
    `<th scope="col">Plan</th><th scope="col">Quota</th><th scope="col">Pace</th><th scope="col">Effect</th>` +
    `<th scope="col">Resets</th><th scope="col">Ceiling</th></tr></thead><tbody>` +
    `${plans.map((p) => planRowHTML(p, nowMs)).join("")}</tbody></table></div></div>`;
}
