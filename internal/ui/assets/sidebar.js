// The left rail: the VRAM meter, the claim banner, model cards with Start and
// Stop, the units outside vesta with Pin, and the two-tap "Free the GPU" control.
import { post } from "./api.js";
import { DEDICATED, NOT_ADDRESSABLE, barParts, hostMemory, lockedTip } from "./memory.js";
import { clock, ctxK, esc, gib, unitLabel, unixSec } from "./format.js";
import { plainError, reportStartFailure } from "./hints.js";

const $ = (id) => document.getElementById(id);
const ARM_MS = 3000;
const ARM_KEY_MS = 10000; // from the keyboard, where reaching the second press takes longer
const ACTIVE = new Set(["ready", "starting", "drained"]);

let notify = () => {};
let fail = () => {};
let lastModels = [];
let lastHeld = false;
let lastState = {}; // the last state payload drawn: a unit's reply redraws it with the new units
let lastKept = []; // the labels of the units pinned with Keep
let armedAt = 0;
let armTimer = 0;
const openCards = new Set(); // aliases whose details are open; kept across redraws
let where = ""; // " on <peer>" while a peer is on screen; "" for this Host
let peer = ""; // the peer on screen; "" for this Host

// setHostLabel names the peer on screen in the rail's buttons and toasts ("" for this Host), so nothing that stops
// models reads as if it acted on the Host serving the page.
export function setHostLabel(name) {
  peer = name;
  where = name ? ` on ${name}` : "";
  $("free-btn").classList.toggle("named", Boolean(name));
  disarm();
}

// clearRail empties the rail while another Host loads, so no button can act on the Host that was on screen.
export function clearRail() {
  lastModels = [];
  lastHeld = false;
  lastState = {};
  lastKept = [];
  disarm();
  $("models").innerHTML = "";
  $("units").innerHTML = "";
  $("units-sec").hidden = true;
  $("banner").hidden = true;
  renderSample(null);
  $("meter-legend").innerHTML = "";
  $("free-btn").disabled = true;
  $("free-btn").classList.add("quiet");
  setNote("");
}

// causeText says in words why a model is not running: cause is the Deployment's cause token ("start", "oom",
// "timeout", "gpu-lost", "gpu-unusable", "stop", "switch", "claim:<rule>", "exit:<code>").
export function causeText(cause) {
  switch (cause) {
    case "start":
      return "Could not start";
    case "oom":
      return "Ran out of GPU memory";
    case "timeout":
      return "Not ready in time";
    case "gpu-lost":
      return "A GPU fell off the bus";
    case "gpu-unusable":
      return "The GPU driver does not work";
    case "stop":
      return "The engine would not stop";
    case "switch":
      return "Another model took the card";
  }
  const claim = /^claim:(.+)$/.exec(cause || "");
  if (claim) return `A claim (${claim[1]}) took the cards`;
  const code = /^exit:(-?\d+)$/.exec(cause || "");
  if (code) return code[1] === "0" || code[1] === "-1" ? "Engine stopped" : `Engine exited with code ${code[1]}`;
  return cause || "Failed";
}

// again is the words that ask for the second press of the free control: a touch screen taps, anything else clicks.
export function again(coarsePointer) {
  return coarsePointer ? "Tap again" : "Click again";
}

const coarse = typeof matchMedia === "function" ? matchMedia("(pointer: coarse)") : null;

function startingLabel(sinceSec, nowSec) {
  if (!Number.isFinite(sinceSec)) return "Starting";
  return `Starting · ${Math.max(0, Math.round(nowSec - sinceSec))} s`;
}

// stateView returns the badge label and tone for a ModelView at unix time nowSec.
export function stateView(model, nowSec) {
  switch (model.state) {
    case "ready":
      return { label: "Running", tone: "ok" };
    case "starting":
      return { label: startingLabel(unixSec(model.since), nowSec), tone: "info" };
    case "drained":
      return { label: "Draining", tone: "warn" };
    case "failed":
      return { label: "Failed", tone: "bad" };
    default:
      return { label: "Stopped", tone: "" };
  }
}

// actionFor names the button a ModelView offers: "stop", "start", "none" while draining, "held" (a disabled Start)
// while `vesta free` holds the cards, or "kept" (a disabled Start) while a unit is pinned with Keep. held is the
// stronger reason and wins.
export function actionFor(model, held = false, kept = false) {
  if (model.state === "ready" || model.state === "starting") return "stop";
  if (model.state === "drained") return "none";
  if (held) return "held";
  return kept ? "kept" : "start";
}

// keptLabels lists the labels of the units pinned with Keep in a units payload ([] when absent, as on an older Host).
export function keptLabels(units) {
  return (units || []).filter((u) => u.kept).map((u) => unitLabel(u.unit));
}

// unitText says a unit's card in words for a unit view ({unit, active, kept}): its label, whether it is pinned, the
// Keep terms and note, and the line under it. Pure, so the words are tested without a page.
export function unitText(unit) {
  const label = unitLabel(unit.unit);
  const kept = unit.kept;
  if (kept) {
    const terms = kept.until ? `Kept until ${clock(kept.until)}` : `Kept for you since ${clock(kept.at)}`;
    return { label, pinned: true, terms, note: kept.note || "", line: "vesta will not start models or stop this unit" };
  }
  return { label, pinned: false, terms: "", note: "", line: unit.active ? "vesta stops this when a model needs the card" : "" };
}

// freeMode picks what the free control does for a state payload: "release" while the cards are held, "free" while a
// model is active, "none" otherwise.
export function freeMode(state) {
  if (state.held) return "release";
  return (state.models || []).some((m) => ACTIVE.has(m.state)) ? "free" : "none";
}

// meterParts splits a telemetry sample into byte counts and bar percentages.
// Returns null when the card total is unknown.
export function meterParts(sample, mem = DEDICATED) {
  return barParts(sample, mem);
}

const ICON_CHEVRON = `<svg class="ico chev" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m4 6 4 4 4-4"/></svg>`;

function actionButton(model, held, kept) {
  const alias = esc(model.alias);
  const named = (verb) => (where ? `${verb} ${alias}${esc(where)}` : verb);
  switch (actionFor(model, held, Boolean(kept))) {
    case "stop":
      return `<button class="btn" type="button" data-act="down" data-model="${alias}">${named("Stop")}</button>`;
    case "start":
      return `<button class="btn" type="button" data-act="up" data-model="${alias}">${named("Start")}</button>`;
    case "held":
      return `<button class="btn" type="button" disabled title="Release the GPU first">${named("Start")}</button>`;
    case "kept":
      return `<button class="btn" type="button" disabled title="Unpin ${esc(kept)} first">${named("Start")}</button>`;
    default:
      return `<button class="btn" type="button" disabled>Draining…</button>`;
  }
}

// reasonHTML says why a failed model failed: the cause in words, then the line of the engine's log or error behind it.
function reasonHTML(model) {
  const prefix = `${model.name}: `;
  let detail = model.detail || "";
  if (detail.startsWith(prefix)) detail = detail.slice(prefix.length);
  return `<p class="reason"><b>${esc(causeText(model.cause))}</b>${detail ? `<span>${esc(detail)}</span>` : ""}</p>`;
}

// stalledHTML says a start has waited for the card longer than the Host's card_wait with nothing ahead of it.
function stalledHTML(model) {
  return `<p class="reason"><b>Still waiting for the card</b><span>${esc(model.detail)}</span></p>`;
}

function card(model, nowSec, held, kept) {
  const view = stateView(model, nowSec);
  const since = model.state === "starting" && model.since ? ` data-since="${unixSec(model.since)}"` : "";
  const tags = [
    model.engine,
    model.ctx > 0 ? `${ctxK(model.ctx)} ctx` : "",
    model.vision ? "vision" : "",
  ]
    .filter(Boolean)
    .map((t) => `<span class="tag">${esc(t)}</span>`)
    .join("");
  const reason = model.state === "failed" ? reasonHTML(model) : model.state === "starting" && model.detail ? stalledHTML(model) : "";
  const vram = model.vram ? `${gib(model.vram)} GiB` : "—";
  const act = actionFor(model, held, Boolean(kept));
  const state = `<span class="state" title="${esc(view.label)}"><span class="dot ${view.tone}"></span><span data-label>${esc(view.label)}</span></span>`;
  // One line per model: the name that opens the details, the VRAM it holds and its one action. The details (the
  // model's name and tags) open below; why a model failed is always shown.
  const open = openCards.has(model.alias);
  const idle = act === "start" || act === "held" || act === "kept";
  return `<article class="model${idle ? " idle" : ""}${where ? " stack" : ""}${open ? " open" : ""}" tabindex="-1" data-alias="${esc(model.alias)}"${since}>
  <div class="model-head">
    <button type="button" class="model-toggle" data-toggle="${esc(model.alias)}" aria-expanded="${open}"><span class="model-id">${esc(model.alias)}</span>${state}${ICON_CHEVRON}</button>
    ${idle ? "" : `<span class="model-vram num" title="${esc(hostMemory().label)}">${vram}</span>`}
    ${actionButton(model, held, kept)}
  </div>
  <div class="model-more"${open ? "" : " hidden"}>
    <div class="model-name">${esc(model.name)}</div>
    <div class="tags">${tags}</div>
  </div>
  ${reason}
</article>`;
}

// catalogNotice is what the banner says about a refused Catalog ({heads, error, at, serving}, as GET /status carries
// it as catalog_error): a title and a detail, or null when nothing was refused. The first problem is shown; the rest
// are counted, and `vesta cookbook check` lists them.
export function catalogNotice(refused) {
  if (!refused) return null;
  const problems = String(refused.error || "").split("\n").filter((l) => l.trim());
  const more = problems.length > 1 ? ` (and ${problems.length - 1} more)` : "";
  const why = problems[0] || "it did not load";
  return {
    title: "Cookbook refused",
    detail: `${why}${more}. Serving ${refused.serving || "the previous Catalog"}. Fix it and commit; vesta cookbook check lists every problem.`,
  };
}

// pullNotice is what the banner says when the Cookbook could not be pulled ({diverged, error, at}, as cookbook_pull).
export function pullNotice(p) {
  if (!p) return null;
  return {
    title: p.diverged ? "Cookbook diverged" : "Cookbook pull failed",
    detail: p.diverged
      ? "This Host's Cookbook has commits its upstream lacks, so it was not pulled. Rebase or merge it by hand."
      : `${p.error || "git failed"}. The Cookbook is not updated from its upstream.`,
  };
}

// foreignNotice is what the banner says about card memory held outside Vesta ({held, grew, window, blocked, holders}, as
// GET /status carries it as foreign): a title and a detail naming the largest holders, or null when there is no warning.
export function foreignNotice(f, word = "VRAM") {
  if (!f) return null;
  const holders = (f.holders || []).map((h) => `${h.name} ${gib(h.bytes)} GiB`).join(", ");
  const grew = f.grew > 0 ? `, ${gib(f.grew)} GiB more than ${f.window} ago` : "";
  const blocked = (f.blocked || []).length ? ` Refused for a contested card in the last ${f.window}: ${f.blocked.join(", ")}.` : "";
  return {
    title: `Other applications hold ${gib(f.held)} GiB of ${word}`,
    detail: `${word} held outside Vesta${grew}.${holders ? ` Largest: ${holders}.` : ""}${blocked} Restart the largest holder to give it back.`,
  };
}

function renderBanner(claims, held, gpuLost, gpuUnusable, refused, kept, berthDown, pull, foreign) {
  const banner = $("banner");
  const lines = [];
  const notice = catalogNotice(refused);
  if (notice) {
    lines.push(`<div class="t">${esc(notice.title)}</div>
    <div class="s">${esc(notice.detail)}</div>`);
  }
  if (berthDown) {
    lines.push(`<div class="t">Berth is stopped</div>
    <div class="s">Models cannot start until berthd runs again. ${esc(berthDown)}</div>
    <button type="button" class="btn" data-act="berth-start">Start Berth</button>`);
  }
  const pn = pullNotice(pull);
  if (pn) {
    lines.push(`<div class="t">${esc(pn.title)}</div>
    <div class="s">${esc(pn.detail)}</div>`);
  }
  if (gpuUnusable) {
    lines.push(`<div class="t">GPU unusable</div>
    <div class="s">${esc(gpuUnusable.charAt(0).toUpperCase() + gpuUnusable.slice(1))}. Models cannot start until it works.</div>`);
  }
  if (gpuLost.length) {
    lines.push(`<div class="t">GPU lost: ${esc(gpuLost.join(", "))}</div>
    <div class="s">A card fell off the bus; this Host needs a reboot to bring it back.</div>`);
  }
  const fn = foreignNotice(foreign, hostMemory().label);
  if (fn) {
    lines.push(`<div class="t">${esc(fn.title)}</div>
    <div class="s">${esc(fn.detail)}</div>`);
  }
  if (claims.length) {
    lines.push(`<div class="t">GPU held by ${esc(claims.join(", "))}</div>
    <div class="s">Running models drain and new starts wait until it ends.</div>`);
  }
  if (held) {
    lines.push(`<div class="t">GPU held by vesta free</div>
    <div class="s">Models stay stopped until you release the GPU.</div>`);
  }
  if (kept.length) {
    lines.push(`<div class="t">Card kept for ${esc(kept.join(", "))}</div>
    <div class="s">Models cannot start until you unpin it.</div>`);
  }
  banner.hidden = lines.length === 0;
  banner.innerHTML = lines.join("");
}

function disarm() {
  armedAt = 0;
  clearTimeout(armTimer);
  $("free-live").textContent = "";
  $("free-btn").textContent = lastHeld ? `Release the GPU${where}` : `Free the GPU${where}`;
}

// setNote writes the free control's note, the button's description: a reader hears it when the button gets focus, not on
// every state change. Only the armed text is also spoken (#free-live), because it asks for an answer within seconds.
function setNote(text) {
  const note = $("free-note");
  if (note.textContent !== text) note.textContent = text;
}

function refreshFree() {
  const btn = $("free-btn");
  const mode = freeMode({ held: lastHeld, models: lastModels });
  btn.disabled = mode === "none";
  btn.classList.toggle("quiet", mode === "none");
  if (mode !== "free") disarm();
  if (armedAt) return;
  setNote({
    release: "Lets models start again.",
    free: "Stops every model and frees the GPU.",
    none: "Nothing is running.",
  }[mode]);
}

// renderState draws the model cards, the banner, the units outside vesta and the free control from a state payload
// ({models, claims, held, gpu_lost, gpu_unusable, berth_down, catalog_error, units}).
export function renderState(state) {
  const nowSec = Math.floor(Date.now() / 1000);
  lastState = state;
  lastModels = state.models || [];
  lastHeld = Boolean(state.held);
  lastKept = keptLabels(state.units);
  const keep = focusedCard($("models"), "alias");
  $("models").innerHTML = lastModels.length
    ? lastModels.map((m) => card(m, nowSec, lastHeld, lastKept[0])).join("")
    : `<div class="empty"><p class="empty-h">Nothing is configured</p><p class="empty-p">This Host has no models to run. Run <code class="mono">vesta doctor</code> on it to see what is missing.</p></div>`;
  if (keep) refocusCard($("models"), "alias", keep);
  renderUnits(state.units || []);
  renderBanner(state.claims || [], lastHeld, state.gpu_lost || [], state.gpu_unusable || "", state.catalog_error, lastKept, state.berth_down || "", state.cookbook_pull, state.foreign);
  refreshFree();
}

// focusedCard is the key (data-alias for a model, data-unit for a unit) of the card in list that holds keyboard focus,
// or "". Focus a mouse click left (no focus ring) is not kept: moving it to the card's next button would put an
// invisible focus where Space then acts.
function focusedCard(list, key) {
  const el = document.activeElement;
  return el && list.contains(el) && el.matches(":focus-visible") ? el.closest("article")?.dataset[key] || "" : "";
}

// refocusCard gives focus back to the card whose data-key is value after a redraw replaced it: its button (Start has
// become Stop), or the card itself while the button is disabled ("Draining…"), so the keyboard does not fall back to the
// page's start.
function refocusCard(list, key, value) {
  const card = [...list.querySelectorAll("article")].find((c) => c.dataset[key] === value);
  if (!card) return;
  const btn = card.querySelector("button[data-act]:not(:disabled)") || card.querySelector("button:not(:disabled)");
  if (btn) btn.focus({ preventScroll: true });
  else card.focus({ preventScroll: true });
}

// renderUnits draws the units outside vesta, each a card with its Pin toggle. The section stays hidden on a Host that
// lists no yield units.
function renderUnits(units) {
  const list = $("units");
  const keep = focusedCard(list, "unit");
  $("units-sec").hidden = units.length === 0;
  list.innerHTML = units.map(unitCard).join("");
  if (keep) refocusCard(list, "unit", keep);
}

// PIN_ICON is a pushpin in the button's text colour, hidden from speech: the button's words say what it does.
const PIN_ICON = `<svg class="ico" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 2h6l-1 4 2 2.5H4L6 6z"/><path d="M8 8.5V14"/></svg>`;

// unitCard draws a unit outside vesta: its name, whether it runs, and the Pin toggle (aria-pressed while pinned).
function unitCard(unit) {
  const t = unitText(unit);
  const run = unit.active
    ? ` <span class="state"><span class="dot ok"></span><span>Running</span></span>`
    : ` <span class="state"><span class="dot"></span><span>Stopped</span></span>`;
  const terms = t.pinned ? `<p class="unit-terms"><b>${esc(t.terms)}</b>${t.note ? `<span>${esc(t.note)}</span>` : ""}</p>` : "";
  const line = t.line ? `<p class="unit-line">${esc(t.line)}</p>` : "";
  return `<article class="model unit" tabindex="-1" data-unit="${esc(unit.unit)}">
  <div class="model-head">
    <div class="model-main">
      <div class="model-id" title="${esc(unit.unit)}">${esc(t.label)}${run}</div>
    </div>
    <button class="btn" type="button" aria-pressed="${t.pinned}" data-act="keep" data-unit="${esc(unit.unit)}">${PIN_ICON}<span>${t.pinned ? "Pinned" : "Pin"}</span><span class="sr"> ${esc(t.label)}</span></button>
  </div>
  ${terms}
  ${line}
</article>`;
}

// renderSample updates the VRAM meter from a telemetry sample; null clears it.
export function renderSample(sample) {
  const mem = hostMemory();
  const m = sample && meterParts(sample, mem);
  $("meter-k").textContent = `${mem.label} now`;
  $("meter-bar").setAttribute("aria-label", `${mem.label} by owner`);
  const locked = $("bar-locked");
  if (!m) {
    $("meter-val").textContent = "—";
    $("rail-vram").textContent = `${mem.label} —`;
    $("bar-model").style.width = "0%";
    $("bar-other").style.width = "0%";
    locked.style.width = "0%";
    return;
  }
  $("meter-val").innerHTML = `<b>${gib(m.used)}</b> / ${gib(m.total)} GiB`;
  $("rail-vram").textContent = `${mem.label} ${gib(m.used)} / ${gib(m.total)} GiB`;
  $("bar-model").style.width = `${m.modelPct}%`;
  $("bar-other").style.width = `${m.otherPct}%`;
  locked.style.width = `${m.lockedPct}%`;
  locked.title = m.lockedPct > 0 ? lockedTip(mem) : "";
  $("meter-legend").innerHTML =
    `<span><i class="sw seg-model"></i>vesta ${gib(m.model)} GiB</span>` +
    `<span><i class="sw seg-other"></i>other ${gib(m.other)} GiB</span>` +
    `<span><i class="sw round"></i>free ${gib(m.free)} GiB</span>` +
    (m.lockedPct > 0 ? `<span title="${esc(lockedTip(mem))}"><i class="sw seg-locked"></i>${NOT_ADDRESSABLE} ${gib(m.locked)} GiB</span>` : "");
}

function tickStarting() {
  const nowSec = Math.floor(Date.now() / 1000);
  for (const node of $("models").querySelectorAll("[data-since]")) {
    const label = startingLabel(Number(node.dataset.since), nowSec);
    node.querySelector("[data-label]").textContent = label;
    node.querySelector(".state").title = label;
  }
}

async function onModelClick(event) {
  const toggle = event.target.closest("button[data-toggle]");
  if (toggle) {
    const alias = toggle.dataset.toggle;
    const open = !openCards.delete(alias);
    if (open) openCards.add(alias);
    toggle.setAttribute("aria-expanded", String(open));
    toggle.closest("article.model").classList.toggle("open", open);
    toggle.closest("article.model").querySelector(".model-more").hidden = !open;
    return;
  }
  const btn = event.target.closest("button[data-act]");
  if (!btn || btn.disabled || btn.getAttribute("aria-disabled") === "true") return;
  const path = btn.dataset.act === "up" ? "/up" : "/down";
  const on = where; // the Host this press is for, even if another is on screen by the time it answers
  const at = peer;
  btn.setAttribute("aria-disabled", "true"); // not disabled: a disabled button drops the keyboard's focus
  try {
    await post(path, { model: btn.dataset.model });
  } catch (err) {
    if (path === "/up") reportStartFailure({ notify, fail }, err, btn.dataset.model, at);
    else fail(`${btn.dataset.model}${on}: ${plainError(err.message)}`);
  } finally {
    btn.removeAttribute("aria-disabled"); // the next state event re-renders the card anyway
  }
}

// onUnitClick pins or releases a unit outside vesta (POST /keep). The reply lists the Host's units, so the page redraws
// from it at once rather than on the next state event.
async function onUnitClick(event) {
  const btn = event.target.closest("button[data-act='keep']");
  if (!btn || btn.getAttribute("aria-disabled") === "true") return;
  const unit = btn.dataset.unit;
  const label = unitLabel(unit);
  const releasing = btn.getAttribute("aria-pressed") === "true";
  const on = where;
  const at = peer;
  btn.setAttribute("aria-disabled", "true");
  try {
    const reply = await post("/keep", releasing ? { unit, release: true } : { unit });
    if (at === peer) renderState({ ...lastState, units: reply.units });
    notify(releasing ? `Released ${label}${on}` : `Kept ${label}${on}`);
  } catch (err) {
    fail(`${label}${on}: ${plainError(err.message)}`);
  } finally {
    btn.removeAttribute("aria-disabled");
  }
}

// onBannerClick is the Start button of the "Berth is stopped" banner: the Host starts berthd, and the next state
// message clears the banner.
async function onBannerClick(event) {
  const btn = event.target.closest('button[data-act="berth-start"]');
  if (!btn || btn.disabled) return;
  const on = where;
  btn.disabled = true;
  btn.textContent = "Starting Berth…";
  try {
    await post("/berth/start", {});
    notify(`Berth started${on}`);
  } catch (err) {
    fail(err.message);
    btn.disabled = false;
    btn.textContent = "Start Berth";
  }
}

// onFreeClick releases held cards in one tap; otherwise it is two-tap: the first tap arms for 3 s, the second frees.
async function onFreeClick(event) {
  const btn = $("free-btn");
  if (btn.disabled) return;
  const on = where; // the Host this tap is for, even if another is on screen by the time it answers
  if (lastHeld) {
    btn.disabled = true;
    try {
      await post("/free", { release: true });
      notify(`GPU released${on}`);
    } catch (err) {
      fail(err.message);
    } finally {
      refreshFree();
    }
    return;
  }
  if (!armedAt) {
    armedAt = Date.now();
    const word = again(Boolean(coarse?.matches));
    const ms = event?.detail === 0 ? ARM_KEY_MS : ARM_MS; // a click with no press count came from the keyboard
    btn.textContent = `${word} to stop all${on}`;
    const armed = `Stops every model. ${word} within ${ms / 1000} s, or press Escape to cancel.`;
    setNote(armed);
    $("free-live").textContent = armed;
    armTimer = setTimeout(cancelArm, ms);
    return;
  }
  disarm();
  btn.disabled = true;
  try {
    await post("/free", {});
    notify(`GPU freed${on}`);
  } catch (err) {
    fail(err.message);
  } finally {
    refreshFree();
  }
}

// cancelArm takes back the first tap: the window ended, focus left the button or Escape was pressed.
function cancelArm() {
  if (!armedAt) return;
  disarm();
  refreshFree();
}

// showFleetRail tells the phone's rail toggle whether the rail lists the Hosts of the Fleet or one Host's models.
export function showFleetRail(fleet) {
  $("rail-toggle").toggleAttribute("data-fleet", fleet);
}

// onRailToggle opens or closes the rail on a phone, where it starts as one line (the CSS ignores it on wider screens).
function onRailToggle() {
  const collapsed = $("rail-toggle").closest(".side").classList.toggle("collapsed");
  $("rail-toggle").setAttribute("aria-expanded", String(!collapsed));
}

// initSidebar wires the model buttons and the free control. deps.notify and deps.fail show messages.
export function initSidebar(deps) {
  notify = deps.notify;
  fail = deps.fail;
  disarm();
  $("models").addEventListener("click", onModelClick);
  $("units").addEventListener("click", onUnitClick);
  $("banner").addEventListener("click", onBannerClick);
  $("free-btn").addEventListener("click", onFreeClick);
  $("free-btn").addEventListener("blur", cancelArm);
  $("free-btn").addEventListener("keydown", (event) => {
    if (event.key === "Escape") cancelArm();
  });
  $("rail-toggle").addEventListener("click", onRailToggle);
  setInterval(tickStarting, 1000);
}
