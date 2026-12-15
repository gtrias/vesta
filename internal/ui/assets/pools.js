// The Pools view: what each Pool decides. For every Pool the Cookbook keeps: its members in order (an Alias on the Host
// that serves it, or a Provider's model through a Plan), what each Strategy says of each member right now and why, what
// the newest requests resolved to and the reason the Pool recorded, and who sends to it (the Harnesses' Roles and the
// Clients that asked). The data is GET /pools?fleet=1. The exported helpers at the top are pure, for jstest.
import { ApiError, get, post } from "./api.js";
import { colorVar } from "./colors.js";
import { compact, esc, num, stamp, unixSec } from "./format.js";
import { examStatusText, examTone, poolReasonText, skipText } from "./reasons.js";
import { clientLabel, providerName } from "./requests.js";

const $ = (id) => document.getElementById(id);
export const POOLS_WINDOW = "7d"; // how far back the counts, the Clients and the newest requests look
const RECENT_SHOWN = 6;

// NOW is where a member stands, in a word and a tone. ready holds its Host's card, loading is starting, idle would load
// when asked; kept and dropped are a Provider member (or one a Strategy drops) the Strategies keep or drop.
const NOW = {
  ready: ["Loaded", "ok"],
  loading: ["Loading", "info"],
  idle: ["Not loaded", "muted"],
  kept: ["Kept", "ok"],
  dropped: ["Dropped", "bad"],
};

// nowLabel is a member's standing as [text, tone]; a state it does not know is shown as it came.
export function nowLabel(now) {
  return NOW[now] ?? [now || "Unknown", "muted"];
}

// reasonCounts says how a Local member's requests were chosen: "12 already loaded · 3 first that fits".
export function reasonCounts(requests) {
  return Object.entries(requests || {})
    .filter(([, n]) => n > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([reason, n]) => `${num(n)} ${poolReasonText(reason)}`)
    .join(" · ");
}

// memberUse is what a member did over the window in words: a Local member's requests by reason, a Provider member's
// calls and tokens.
export function memberUse(m) {
  if (m.plan) {
    return m.calls ? `${num(m.calls)} call${m.calls === 1 ? "" : "s"} · ${compact(m.tokens)} tokens` : "no calls reported";
  }
  const counts = reasonCounts(m.requests);
  return counts || (m.recipe ? "no requests through the Pool" : "");
}

// nextAnswer says where the Pool sends its next request among the Local members that stand: the one holding its
// Host's card, else the first being loaded, else the first in order, which loads. member is null when every Local
// member is dropped or the Pool has none. A Provider member is never the answer: the endpoint does not call a
// subscription.
export function nextAnswer(pool) {
  const stands = (pool.members || []).filter((m) => !m.plan && m.host && m.now !== "dropped");
  const hold = stands.find((m) => m.now === "ready") ?? stands.find((m) => m.now === "loading");
  if (hold) return { member: hold, text: `${hold.alias} on ${hold.host}`, how: hold.now === "ready" ? "it holds the card, so nothing switches" : "it is loading" };
  if (stands.length) return { member: stands[0], text: `${stands[0].alias} on ${stands[0].host}`, how: "the first member that fits; it loads first" };
  return { member: null, text: "", how: "" };
}

// totalRequests is every request the Pool's members answered over the window, Local and Provider.
export function totalRequests(pool) {
  const sum = (o) => Object.values(o || {}).reduce((a, b) => a + b, 0);
  return (pool.members || []).reduce((n, m) => n + (m.plan ? m.calls || 0 : sum(m.requests)), 0);
}

// poolSummary is the line under a Pool's name.
export function poolSummary(pool) {
  const n = (pool.members || []).length;
  const total = totalRequests(pool);
  return `${n} member${n === 1 ? "" : "s"} · ${total ? `${num(total)} request${total === 1 ? "" : "s"}` : "no requests"} in 7 days`;
}

// signalsText is what the Harnesses' steps said of a member over the window: how many calls it answered and, only when
// there are some, the overrides that replaced it and the cancels, retries and errors among them. "" with no steps.
export function signalsText(g) {
  if (!g || !(g.steps || g.overrides)) return "";
  const part = (n, one, many) => (n ? `${num(n)} ${n === 1 ? one : many}` : "");
  return [part(g.steps, "step", "steps"), part(g.overrides, "override", "overrides"), part(g.cancels, "cancel", "cancels"),
    part(g.retries, "retry", "retries"), part(g.errors, "error", "errors")].filter(Boolean).join(" · ");
}

// keptText is a Role's headline, the share of its last 7 days' steps that Vesta chose and the owner kept, as
// [percent, detail]; null with no steps.
export function keptText(k) {
  if (!k || !k.steps) return null;
  return [`${Math.round(k.share * 100)}%`, `${num(k.kept)} of ${num(k.steps)} steps chosen by Vesta and kept in 7 days`];
}

// recentMember names the member a request resolved to in the list of newest requests: the model and, for a Provider
// member (plan:model) or a Harness's own call (provider/model), what it went through.
export function recentMember(r) {
  if (r.api === "provider" || /^[^:/]+:/.test(r.member)) {
    const p = providerName(r.member);
    return { model: p.model, via: p.via, plan: p.plan, provider: true };
  }
  return { model: r.member, via: "", plan: false, provider: false };
}

// clientShares are a Pool's Clients with who forwarded them and their share of the busiest one's requests, 0 to 1,
// for a bar.
export function clientShares(clients) {
  const top = Math.max(1, ...(clients || []).map((c) => c.requests));
  return (clients || []).map((c) => ({ ...c, ...clientLabel(c.client), share: c.requests / top }));
}

// ---- drawing ----

function stateChip(now) {
  const [text, tone] = nowLabel(now);
  return `<span class="pstate ${tone}"><i class="dot ${tone === "muted" ? "" : tone}"></i>${esc(text)}</span>`;
}

function checkHTML(c) {
  return `<li class="${c.keep ? "keep" : "drop"}"><span class="cglyph" aria-hidden="true">${c.keep ? "✓" : "✕"}</span>` +
    `<span class="sr">${c.keep ? "Keeps it:" : "Drops it:"}</span><b class="cstrat">${esc(c.strategy)}</b><span class="cwhy">${esc(c.why)}</span></li>`;
}

// examTags is a tag for each Role's Exam status of a member: "default: exam passed", the why in its title.
export function examTags(exams) {
  return (exams || [])
    .map((e) => `<span class="tag ${examTone(e.status)}" data-exam-status="${esc(e.status)}" title="${esc(`Exam ${e.exam}, Role ${e.role}: ${e.why}`)}">${esc(e.role)}: ${esc(examStatusText(e.status))}</span>`)
    .join("");
}

function memberHTML(m, i, next) {
  const p = m.plan ? providerName(m.alias) : null;
  const name = p ? esc(p.model) : esc(m.alias);
  const where = p
    ? `<span class="chip" title="${esc(`called through plan ${m.plan}`)}">plan ${esc(m.plan)}</span>`
    : m.host ? `<span class="mwhere">on <b>${esc(m.host)}</b></span>` : `<span class="mwhere muted">no Host reached serves it</span>`;
  const sw = p ? `<i class="sw round hollow"></i>` : `<i class="sw round" style="background:${colorVar(m.alias)}"></i>`;
  const here = next.member === m ? `<span class="tag need" title="${esc(next.how)}">next request</span>` : "";
  const speed = !p && m.decode_tps ? ` · <span class="num">${num(m.decode_tps, 0)} tok/s</span>` : "";
  const use = memberUse(m);
  const signals = signalsText(m.signals);
  const checks = (m.checks || []).map(checkHTML).join("");
  const exams = examTags(m.exams);
  return `<li class="member" data-now="${esc(m.now || "")}"><span class="rank num">${i + 1}</span>` +
    `<div class="mmain"><div class="mhead">${sw}<b class="mname">${name}</b>${where}${stateChip(m.now)}${here}</div>` +
    `${use || speed ? `<div class="muse fsub">${esc(use)}${speed}</div>` : ""}` +
    `${signals ? `<div class="msig fsub" title="Steps Harnesses made on this member: what they say of the choice">${esc(signals)}</div>` : ""}` +
    `${exams ? `<div class="tags mexam">${exams}</div>` : ""}` +
    `<ul class="checks" aria-label="What each Strategy says of ${esc(m.alias)}">${checks}</ul></div></li>`;
}

function roleHTML(c, kept = []) {
  const k = keptText(kept.find((r) => r.harness === c.harness && r.role === c.role));
  const share = k
    ? `<span class="kept" title="${esc(k[1])}"><b class="num">${esc(k[0])}</b> kept</span>`
    : `<span class="kept muted" title="No step of this Role was reported in 7 days">no steps</span>`;
  const takes = c.model ? `<b class="mono">${esc(c.model)}</b>` : `<span class="muted">none kept</span>`;
  const mark = c.change ? ` <span class="tag need">change</span>` : "";
  const skipped = (c.skipped || []).map((s) => `<span class="tag q" title="${esc(s.member)}: ${esc(s.why)}">${esc(skipText(s))}</span>`).join("");
  return `<li><div><span class="mono who">${esc(c.harness)} · ${esc(c.role)}</span> → ${takes}${mark} ${share}</div>` +
    `<div class="fsub">${c.current ? `uses ${esc(c.current)} now. ` : ""}${esc(c.why)}</div>${skipped ? `<div class="tags">${skipped}</div>` : ""}</li>`;
}

function clientsHTML(clients) {
  return clientShares(clients).slice(0, 6).map((c) =>
    `<li><span class="cname" title="${esc(c.client)}">${esc(c.name)}${c.via ? ` <span class="via">via ${esc(c.via)}</span>` : ""}</span>` +
    `<span class="cbar" aria-hidden="true"><i style="width:${Math.max(4, Math.round(c.share * 100))}%"></i></span><span class="num cn">${num(c.requests)}</span></li>`).join("");
}

function recentHTML(list) {
  return list.slice(0, RECENT_SHOWN).map((r) => {
    const m = recentMember(r);
    const via = m.via ? ` <span class="chip" title="${esc(m.plan ? `plan ${m.via}` : `Provider ${m.via}`)}">${esc(m.via)}</span>` : "";
    const why = [r.reason ? poolReasonText(r.reason) : "", r.why].filter(Boolean).join(": ");
    const outcome = r.outcome === "ok" ? "OK" : r.outcome === "error" ? `Error${r.status >= 400 ? ` ${r.status}` : ""}` : "Cancelled";
    const { name, via: from } = clientLabel(r.client);
    const swatch = m.provider ? `<i class="sw round hollow"></i>` : `<i class="sw round" style="background:${colorVar(m.model)}"></i>`;
    return `<tr><td class="c-time">${esc(stamp(unixSec(r.at), "24h"))}</td><td class="c-client">${esc(name)}${from ? ` <span class="via">via ${esc(from)}</span>` : ""}</td>` +
      `<td class="c-model">${swatch}${esc(m.model)}${via}</td><td class="c-why">${esc(why)}</td><td class="c-host"><span class="chip">${esc(r.host)}</span></td>` +
      `<td class="c-outcome"><span class="outcome${r.outcome === "error" ? " bad" : r.outcome === "cancelled" ? " muted" : ""}">${esc(outcome)}</span></td></tr>`;
  }).join("");
}

// orderHTML is the proposal of a Pool whose saved Auditions and Exams favour another order: the button, or, once asked,
// the change to write with its confirmation. "" when there is no proposal.
export function orderHTML(pool, confirming = false) {
  if (!(pool.proposal || []).length) return "";
  const now = (pool.members || []).map((m) => m.alias);
  const name = esc(pool.name);
  if (!confirming) {
    return `<p class="pool-order"><button class="btn sm" type="button" data-order-ask data-pool="${name}">Apply proposed order</button> ` +
      `<span class="fsub">Evidence favours another order of the members.</span></p>`;
  }
  return `<div class="pool-order" role="group" aria-label="Confirm the order of ${name}"><p class="fsub">Rewrites vesta/pools.json in the Cookbook and commits it.</p>` +
    `<p>Now: <b class="mono">${esc(now.join(", "))}</b></p><p>Proposed: <b class="mono">${esc(pool.proposal.join(", "))}</b></p>` +
    `<button class="btn sm primary" type="button" data-order-write data-pool="${name}">Write the order</button> ` +
    `<button class="btn sm" type="button" data-order-cancel>Cancel</button></div>`;
}

// stepHTML is what a Pool's step Strategy did: its setting, the evidence per member and class, and per class the
// requests it saw and how many it rerouted (or would have). "" for a Pool without it.
export function stepHTML(pool) {
  const st = pool.step;
  if (!st) return "";
  const classes = ["tool-short", "tool-long", "reply-short", "reply-long"];
  const head = `<tr><th scope="col">Member</th>${classes.map((c) => `<th scope="col">${esc(c)}</th>`).join("")}</tr>`;
  const rows = (pool.members || []).map((m) =>
    `<tr><th scope="row" class="mono">${esc(m.alias)}</th>${classes.map((c) => {
      const f = (st.evidence?.[m.alias] || {})[c] || "unknown";
      return `<td><span class="tag ${f === "fit" ? "ok" : f === "unfit" ? "need" : "q"}">${esc(f)}</span></td>`;
    }).join("")}</tr>`).join("");
  const seen = (st.classes || []).map((u) =>
    `<li><b class="mono">${esc(u.class)}</b>: ${num(u.requests)} requests, ${num(u.rerouted)} rerouted. ` +
    `Ended ok/error/cancelled: all ${u.ok}/${u.errors}/${u.cancelled}, rerouted ${u.rerouted_ok}/${u.rerouted_errors}/${u.rerouted_cancelled}</li>`).join("");
  const mode = st.mode === "shadow" ? "Shadow: it records what it would drop and drops nothing." : "On.";
  return `<h3 class="sub-h">Step Strategy</h3><p class="fsub">${esc(mode)} A group counts with ${st.min_verdicts} judged pairs; a member with no evidence is ${esc(st.unknown)}.</p>` +
    `<div class="table-wrap" role="region" tabindex="0" aria-label="Evidence for ${esc(pool.name)} by class"><table class="req-table pool-step"><thead>${head}</thead><tbody>${rows}</tbody></table></div>` +
    (seen ? `<ul class="plain">${seen}</ul>` : `<p class="fsub">No request carried a class in the window.</p>`);
}

// poolHTML is one Pool's section; focus is the Pool the URL names, confirm the Pool whose proposed order asks to be written.
export function poolHTML(pool, focus = "", confirm = "") {
  const next = nextAnswer(pool);
  const answer = next.member
    ? `<p class="pool-next">Next request goes to <b>${esc(next.text)}</b>: ${esc(next.how)}.</p>`
    : `<p class="pool-next muted">No Local member can answer now. Provider members are called by the Harness that holds their Plan, as its Role says.</p>`;
  const members = (pool.members || []).map((m, i) => memberHTML(m, i, next)).join("");
  const roles = (pool.roles || []).length
    ? `<ul class="plain who-roles">${pool.roles.map((c) => roleHTML(c, pool.kept)).join("")}</ul>`
    : `<p class="fsub">No Role points at this Pool: no Harness takes a model from it for a Role.</p>`;
  const clients = (pool.clients || []).length
    ? `<ul class="plain who-clients">${clientsHTML(pool.clients)}</ul>`
    : `<p class="fsub">Nobody asked for this Pool's name in 7 days.</p>`;
  const recent = (pool.recent || []).length
    ? `<div class="table-wrap req-wrap" role="region" tabindex="0" aria-label="Newest requests to ${esc(pool.name)}"><table class="req-table pool-recent"><thead><tr><th scope="col">Time</th><th scope="col">Client</th><th scope="col">Resolved to</th><th scope="col">Why</th><th scope="col">Host</th><th scope="col">Outcome</th></tr></thead><tbody>${recentHTML(pool.recent)}</tbody></table></div>`
    : `<p class="fsub">No request named this Pool in 7 days.</p>`;
  const advice = (pool.advice || []).length ? `<ul class="plain advice">${pool.advice.map((a) => `<li>${esc(a)}</li>`).join("")}</ul>` : "";
  const reserve = pool.reserve ? `<span class="chip" title="This Pool may spend the quota a Plan keeps for the main session">reserve</span>` : "";
  const id = esc(pool.name);
  return `<section class="card panel pool${focus === pool.name ? " focus" : ""}" id="pool-${id}" data-pool="${id}" aria-labelledby="pool-h-${id}">` +
    `<div class="panel-head"><h2 id="pool-h-${id}" tabindex="-1" class="mono">${id}</h2>${reserve}<span class="fsub psum">${esc(poolSummary(pool))}</span></div>` +
    `${answer}<div class="pool-grid"><div><h3 class="sub-h">Members, in order</h3><ol class="members">${members}</ol></div>` +
    `<div class="pool-who"><h3 class="sub-h">Sent by</h3>${roles}<h3 class="sub-h">Clients, last 7 days</h3>${clients}</div></div>` +
    `${stepHTML(pool)}<h3 class="sub-h">Newest requests</h3>${recent}${advice}${orderHTML(pool, confirm === pool.name)}</section>`;
}

// ---- the view ----

const view = { visible: false, data: null, seq: 0, focus: "", confirm: "" };
let notify = () => {};
let fail = () => {};

function render() {
  const el = $("pools-body");
  const d = view.data;
  if (!d) {
    el.innerHTML = `<p class="empty"><span class="empty-p">Loading…</span></p>`;
    return;
  }
  if (d.error) {
    el.innerHTML = `<p class="pnotice bad" role="status">Could not load Pools: ${esc(d.error)}</p>`;
    return;
  }
  const pools = d.data.pools || [];
  const lost = d.data.unreachable || [];
  const notes = lost.length
    ? `<p class="pnotice" role="status">No answer from ${lost.map((p) => esc(p.reason ? `${p.name} (${p.reason})` : p.name)).join(", ")}: their members and requests are left out.</p>`
    : "";
  el.innerHTML = notes + (pools.length
    ? pools.map((p) => poolHTML(p, view.focus, view.confirm)).join("")
    : `<p class="empty"><span class="empty-h">No Pools</span><span class="empty-p">The Cookbook's vesta/pools.json lists each Pool and its members in order: Aliases, and a Provider's models through a Plan.</span></p>`);
}

async function refresh() {
  const seq = ++view.seq;
  let result;
  try {
    result = { data: await get(`/pools?fleet=1&since=${POOLS_WINDOW}`) };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    result = { error: err.message };
  }
  if (seq !== view.seq) return;
  view.data = result;
  render();
  focusPool();
}

// focusPool brings the Pool the URL names into view and puts the keyboard on its heading.
function focusPool() {
  if (!view.focus || !view.visible) return;
  const h = document.getElementById(`pool-h-${view.focus}`);
  if (!h) return;
  h.closest(".pool")?.scrollIntoView({ block: "start" });
  h.focus({ preventScroll: true });
}

// showPools loads and draws the view.
export async function showPools() {
  view.visible = true;
  render();
  await refresh();
}

export function hidePools() {
  view.visible = false;
}

// poolsNav is what the URL says about the view: the Pool on screen.
export function poolsNav() {
  return { pool: view.focus };
}

// setPoolsNav applies the Pool a URL names ("" for none) without loading.
export function setPoolsNav({ pool }) {
  view.focus = pool || "";
}

// setPoolsHost drops what was loaded for the Host before, so a switch never shows one Host's Pools as another's.
export function setPoolsHost() {
  view.seq++;
  view.data = null;
  render();
}

async function writeOrder(name) {
  const pool = view.data?.data?.pools?.find((p) => p.name === name);
  if (!pool?.proposal) return;
  view.confirm = "";
  try {
    const reply = await post("/pools/order", { pool: name, members: pool.proposal });
    if (reply?.push_error) fail("Order written and committed, but not pushed");
    else notify(`Order of ${name} written to the Cookbook`);
  } catch (err) {
    fail(`Could not write the order: ${err.message}`);
  }
  await refresh();
}

// initPools wires the view's buttons. deps.notify and deps.fail show messages.
export function initPools(deps) {
  notify = deps.notify;
  fail = deps.fail;
  $("pools-body").addEventListener("click", (e) => {
    const b = e.target.closest?.("button");
    if (!b) return;
    if (b.hasAttribute("data-order-ask")) view.confirm = b.dataset.pool;
    else if (b.hasAttribute("data-order-cancel")) view.confirm = "";
    else if (b.hasAttribute("data-order-write")) return void writeOrder(b.dataset.pool);
    else return;
    render();
  });
}
