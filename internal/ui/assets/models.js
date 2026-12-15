// The Models view: the Fleet's runnable models, ranked by intelligence, speed or adoption, and the selected model's
// recipes on every Host with where each number comes from. Local recipes of an engine profile open the Draft editor. The exported
// helpers at the top are pure, for jstest.
import { ApiError, get, installOn, post, del } from "./api.js";
import { compact, esc, isoDay, seconds, tps } from "./format.js";
import { installWords, reportStartFailure } from "./hints.js";
import { ANSWER, answerHTML, replayNote, speedWords, startReplay, tokenize } from "./replay.js";
import { keptLabels, stateView } from "./sidebar.js";
import {
  argvHTML, argvOf, closeEditor, debounce, editing, engineParts, initEditor, launchFactsHTML, openEditor, tokensShort,
} from "./editor.js";

const $ = (id) => document.getElementById(id);
const REFRESH_MS = 500;
const LIVE = new Set(["ready", "starting"]);
const SORTS = {
  smartest: "Artificial Analysis index, highest first. Unrated models are last.",
  fastest: "Best decode speed a Host of yours can run, fastest first.",
  used: "Cards the model is proven on in the Registry, most first.",
};
export const SORT_KEYS = Object.keys(SORTS);
const SORT_KEY = "vesta.models.sort";
const ICON_PLAY = `<svg class="ico" width="12" height="12" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M4 2.5v11l9-5.5z"/></svg>`;
const ICON_CHEVRON = `<svg class="ico" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 4 4 4-4 4"/></svg>`;

// iqWidth is the intelligence bar's width in percent of the best index in the list.
export function iqWidth(index, best) {
  return best > 0 ? Math.max(4, Math.round((index / best) * 100)) : 0;
}

// recipeLabel names a recipe for the table: the engine's display name, the context, and whatever else its file name
// says (the engine's variant, and words after the context such as "nodraft" or "2x").
export function recipeLabel(r, model) {
  const { name, variant } = engineParts(r.engine || "");
  const words = variant ? [variant] : [];
  const stem = r.name.startsWith(`${model}.`) ? r.name.slice(model.length + 1) : r.name;
  if (r.engine && stem.startsWith(r.engine)) {
    for (const w of stem.slice(r.engine.length).split(".")) if (w && !/^\d+k?$/.test(w)) words.push(w);
  }
  return { engine: name, ctx: tokensShort(r.ctx) || (r.ctx ? String(r.ctx) : ""), variant: words.join(" ") };
}

// cardLabel names a card id such as "rtx-5090-32gb": "RTX 5090" and "32 GB".
export function cardLabel(card) {
  const parts = card.split("-");
  const mem = /^\d+gb$/.test(parts.at(-1)) ? `${parts.pop().slice(0, -2)} GB` : "";
  return { name: parts.map((p) => p.toUpperCase()).join(" "), mem };
}

// chipOf is a card's short name for the list: its model number, else its name.
export function chipOf(card) {
  const { name } = cardLabel(card);
  return name.split(" ").findLast((w) => /\d/.test(w)) || name;
}

// modelMatches reports whether a model's id, name, family, use or one of its engines holds the filter text.
export function modelMatches(m, filter) {
  const q = filter.trim().toLowerCase();
  if (!q) return true;
  const engines = m.recipes.map((r) => engineParts(r.engine || "").name);
  return [m.id, m.name, m.family || "", m.good_for || "", ...engines].some((s) => s.toLowerCase().includes(q));
}

// hostGroups splits a model's recipes by Host, in the Fleet's order, leaving out Hosts with none.
export function hostGroups(m, hosts) {
  return hosts.map((h) => ({ host: h, recipes: m.recipes.filter((r) => r.host === h.name) })).filter((g) => g.recipes.length);
}

// lowBits is the list's mark for a model whose best runnable quantization is under 4 bits ("2-bit"), else "".
export function lowBits(q) {
  return q && q.bits < 4 ? `${Math.max(1, Math.round(q.bits))}-bit` : "";
}

// shortTag writes a room verdict for a recipe's tag: "needs 55 GiB RAM; alpaca has 31 GiB" reads
// "Needs 55 GiB RAM, has 31", "needs 86 GiB disk for its weights; vicuna has 40 GiB free" reads
// "Needs 86 GiB disk, has 40 free", "vicuna does not have this recipe" reads "Not on vicuna", and
// "not installed on vicuna: run vesta install NAME" reads "Not installed" (installNote reads the command for the expanded recipe).
export function shortTag(why) {
  const need = /^needs (.+?)(?: for its weights)?; \S+ has (.+?)(?: GiB)?( free)?$/.exec(why);
  if (need) return `Needs ${need[1]}, has ${need[2]}${need[3] || ""}`;
  const away = /^(\S+) does not have this recipe$/.exec(why);
  if (away) return `Not on ${away[1]}`;
  if (/^not installed on \S+: run vesta install \S+$/.test(why)) return "Not installed";
  return why.charAt(0).toUpperCase() + why.slice(1);
}

// noModelsWords says why the Models view is empty. With the Host's cards and the closest cards of the Catalog (the
// reply's no_recipes) it names both; without them, the general advice.
export function noModelsWords(none) {
  const advice = "Run vesta doctor on a Host to see what is missing.";
  if (!none) return `No recipe in the Cookbook or the Registry runs on your Fleet's cards. ${advice}`;
  const have = none.cards.length ? `on ${none.cards.join(", ")}` : "on this Host, which has no GPU card";
  const near = none.closest.length ? ` The closest cards with recipes: ${none.closest.join(", ")}.` : "";
  return `No Registry recipe is proven ${have}.${near} ${advice}`;
}

// installNote reads the install command out of a "not installed on vicuna: run vesta install NAME" verdict:
// {host: "vicuna", command: "vesta install NAME"}, or null for any other verdict.
export function installNote(why) {
  const m = /^not installed on (\S+): run (vesta install \S+)$/.exec(why || "");
  return m ? { host: m[1], command: m[2] } : null;
}

// installHTML is the line of an expanded recipe that says how to install it: the command is shown, not only in a
// tag's hover title, so a phone can read it. "" when the recipe is installed.
function installHTML(r) {
  const n = installNote(r.short);
  return n ? `<p class="rinstall">Not installed on ${esc(n.host)}. Run <code class="mono">${esc(n.command)}</code> there.</p>` : "";
}

let notify = () => {};
let fail = () => {};
let showHost = () => {};
let navigated = () => {};
const fleet = { self: "", on: "" }; // the Host serving the page, and the peer on screen ("" for that Host)
const view = {
  visible: false,
  data: null, // the GET /models reply
  sort: readSort(),
  filter: "",
  reversed: false, // the list lowest first, by a second press on a column head
  selected: "", // model id
  open: new Set(), // recipe ids whose frozen launch is shown
  seq: 0,
};

// readSort is the sort the user chose last, kept like the time window; "smartest" when none or storage is blocked.
function readSort() {
  try {
    const saved = localStorage.getItem(SORT_KEY);
    if (SORT_KEYS.includes(saved)) return saved;
  } catch {
    // Storage can be blocked (private mode); use the default.
  }
  return "smartest";
}

function saveSort(sort) {
  try {
    localStorage.setItem(SORT_KEY, sort);
  } catch {
    // Not persisted; the sort still applies for this page.
  }
}

function selectedModel() {
  return view.data?.models.find((m) => m.id === view.selected);
}

function hostOf(name) {
  return view.data.hosts.find((h) => h.name === name);
}

function srcMark(s) {
  if (s.source === "measured") return `<i class="src measured" role="img" aria-label="measured" title="Measured by Vesta"></i>`;
  return `<i class="src lab" role="img" aria-label="lab proof" title="Lab proof"></i>`;
}

function iqHTML(m, best) {
  if (!m.intelligence) return `<span class="iq none" title="Not rated by Artificial Analysis"><span class="sr">Not rated</span><span aria-hidden="true">—</span></span>`;
  const i = m.intelligence.index;
  return `<span class="iq" title="Artificial Analysis index ${i}"><i class="iqbar" aria-hidden="true"><i style="width:${iqWidth(i, best)}%"></i></i><span class="num">${i}</span></span>`;
}

// speedHTML is the ranked list's speed cell: the best decode speed as a figure with the line saying where it comes from.
function speedHTML(m) {
  const b = m.best;
  if (!b) return `<span class="m-none">${m.runnable ? "Not measured yet" : "Does not fit"}</span>`;
  const r = m.recipes.find((x) => x.id === b.recipe);
  const from = b.source === "measured" ? `Measured by Vesta, ${esc(b.host)}` : `Lab proof, ${esc(cardLabel(r?.card || "").name)}`;
  return `<span class="m-fig"><b>${tps(b.decode_tps)}</b> <small>tok/s</small></span><span class="m-from">${srcMark(b)} ${from}</span>`;
}

// ranked says whether a model has the number a sort ranks by: the sorts list the others last, and a reversed list
// keeps them last.
function ranked(m, sort) {
  if (!m.runnable) return false;
  if (sort === "smartest") return Boolean(m.intelligence);
  if (sort === "fastest") return Boolean(m.best);
  return true;
}

// ordered is the list as shown: the server's order for the sort, or with reversed its ranked models in the opposite
// order, the unranked ones still last.
export function ordered(models, sort, reversed) {
  if (!reversed) return models;
  const head = models.filter((m) => ranked(m, sort));
  return [...head.reverse(), ...models.filter((m) => !ranked(m, sort))];
}

function rowHTML(m, best, rank) {
  const bits = lowBits(m.quant);
  const qmark = bits
    ? `<span class="qmark" title="${esc(`Your Fleet runs it at ${m.quant.label} at best; Artificial Analysis rates the full model`)}">${bits}</span>`
    : "";
  const cards = m.adoption.cards;
  const chips = m.hosts.map((name) => {
    const h = hostOf(name);
    const card = m.recipes.find((r) => r.host === name)?.card || h.cards[0] || "";
    return `<span class="chip" title="${esc(`${name} · ${cardLabel(card).name}`)}">${esc(chipOf(card))}</span>`;
  });
  const live = m.recipes.some((r) => r.local && LIVE.has(r.state));
  return `<button type="button" class="prow mrow${m.runnable ? "" : " off"}" data-pick="${esc(m.id)}" aria-pressed="${m.id === view.selected}">
  <span class="m-rank num" aria-hidden="true">${String(rank).padStart(2, "0")}</span>
  <span class="prow-name">${live ? `<i class="dot ok" title="Running"></i>` : ""}<span class="clip" title="${esc(m.name)}">${esc(m.name)}</span>${qmark}</span>${iqHTML(m, best)}
  <span class="m-meta num">${speedHTML(m)}<span class="m-used">${cards} card${cards === 1 ? "" : "s"}</span></span><span class="chips">${chips.join("")}</span>
</button>`;
}

function renderList() {
  const models = view.data?.models || [];
  $("mnav").dataset.sort = view.sort;
  for (const b of $("m-sort").querySelectorAll("button[data-sortby]")) {
    b.setAttribute("aria-pressed", String(b.dataset.sortby === view.sort));
  }
  for (const b of $("mnav").querySelectorAll(".mcols button[data-sortby]")) {
    const on = b.dataset.sortby === view.sort;
    b.setAttribute("aria-pressed", String(on));
    b.dataset.dir = on ? (view.reversed ? "up" : "down") : "";
    b.title = on ? `Sorted ${view.reversed ? "lowest" : "highest"} first. Press to reverse.` : "Sort by this column";
  }
  $("m-note").textContent = SORTS[view.sort] + (models.some((m) => !m.runnable) ? " Models your Fleet cannot run are last." : "");
  $("mfilter").placeholder = `Filter ${models.length} models`;
  const shown = ordered(models, view.sort, view.reversed).filter((m) => modelMatches(m, view.filter));
  if (!shown.length) {
    const msg = models.length
      ? `<span class="empty-h">No model matches “${esc(view.filter.trim())}”</span><span class="empty-p">The filter looks at name, family, use and engines.</span><button class="btn" type="button" data-clear-filter>Clear filter</button>`
      : `<span class="empty-h">No models</span><span class="empty-p">${esc(noModelsWords(view.data?.no_recipes))}</span>`;
    $("mlist").innerHTML = `<div class="empty" role="status">${msg}</div>`;
    return;
  }
  const best = Math.max(0, ...models.map((m) => m.intelligence?.index || 0));
  $("mlist").innerHTML = shown.map((m, i) => rowHTML(m, best, i + 1)).join("");
}

function stripHTML(m) {
  const cells = [];
  const iq = m.intelligence;
  const fleetQ = m.quant
    ? `<br><span class="${m.quant.bits < 4 ? "qlow" : ""}">Full model; your Fleet runs ${esc(m.quant.label)}</span>`
    : "";
  cells.push(iq
    ? ["Intelligence", esc(iq.index), `${esc(iq.name)}<br>Artificial Analysis, ${esc(isoDay(iq.at, true))}${fleetQ}`]
    : ["Intelligence", "—", "Not rated by<br>Artificial Analysis"]);
  const b = m.best;
  if (b) {
    const r = m.recipes.find((x) => x.id === b.recipe);
    const label = r ? recipeLabel(r, m.id) : { engine: "", ctx: "" };
    const how = b.source === "measured" ? `Measured on ${esc(b.host)}` : `Lab proof, ${esc(cardLabel(r?.card || "").name)}`;
    cells.push(["Best speed", `${tps(b.decode_tps)} <small>t/s</small> ${srcMark(b)}`, `${how}<br>${esc(`${label.engine} ${label.ctx}`.trim())}, for ${esc(b.host)}`]);
  } else {
    cells.push(["Best speed", "—", "No speed for a recipe<br>your Fleet can run"]);
  }
  const a = m.adoption;
  cells.push(["Adoption", `${a.cards} <small>card${a.cards === 1 ? "" : "s"}</small>`,
    a.proofs ? `${a.proofs} proof${a.proofs === 1 ? "" : "s"} in the Registry<br>latest ${esc(isoDay(a.latest, true))}` : "No proofs in the Registry"]);
  if (a.downloads_30d) cells.push(["Downloads", compact(a.downloads_30d), "Hugging Face,<br>last 30 days"]);
  return `<div class="readout mstrip num">${cells.map(([k, v, sub]) => `<div><div class="ro-k">${k}</div><div class="ro-val">${v}</div><div class="ro-sub">${sub}</div></div>`).join("")}</div>`;
}

function headHTML(m) {
  const line = [m.family ? `${m.family} family` : "", m.released ? `released ${isoDay(m.released, true)}` : ""].filter(Boolean).join(" · ");
  const tags = [m.reasoning ? `<span class="tag">Reasoning</span>` : "", m.vision ? `<span class="tag">Vision</span>` : ""].join("");
  const about = m.about
    ? `<div class="pabout"><details><summary>${ICON_CHEVRON}About this model</summary><p>${esc(m.about)}</p></details></div>`
    : "";
  return `<section class="card panel" aria-label="${esc(m.name)}">
  <div class="phead"><div><h2 tabindex="-1">${esc(m.name)}</h2>${line ? `<div class="mline num">${esc(line)}</div>` : ""}</div><div class="tags">${tags}</div></div>
  ${m.good_for ? `<p class="mlead">${esc(m.good_for)}</p>` : ""}
  ${stripHTML(m)}${about}
</section>`;
}

const STATUS = { draft: "", proven: "Proven", reported: "Reported", unproven: "Draft" };

function decodeCell(r) {
  const s = r.speed;
  if (!s) return `<span class="v none">—</span><span class="sub">no speed yet</span>`;
  const when = isoDay(s.at).replace(" ", "\u00a0"); // "8 Dec" never breaks between the day and the month
  let sub;
  if (s.source === "measured") sub = `${s.runs} answer${s.runs === 1 ? "" : "s"} · ${when}`;
  else if (r.status === "reported") sub = `reported ${when}`;
  else sub = `${s.runs} run${s.runs === 1 ? "" : "s"} · ${when}`;
  const title = s.source === "measured"
    ? `Median of ${s.runs} answers on ${r.host} in the last 30 days`
    : r.status === "reported" ? "Published by the recipe's author; the lab has not run it." : "Latest lab proof";
  const replay = replayable(s)
    ? `<button type="button" class="rreplay" data-replay="${esc(r.id)}" aria-label="${esc(`Replay ${r.name} at ${speedWords(s.decode_tps)}`)}">${ICON_PLAY}Replay</button>`
    : "";
  return `<span class="v" title="${esc(title)}"><b>${tps(s.decode_tps)}</b> <small>tok/s</small> ${srcMark(s)}</span><span class="sub">${esc(sub)}</span>${replay}`;
}

// replayable says whether a recipe's speed can be replayed: only a speed Vesta measured, the median of the answers its
// Host served, is one. A lab proof or a recipe author's report was not measured on this Fleet, and no speed has no figure.
export function replayable(speed) {
  return Boolean(speed) && speed.source === "measured" && speed.decode_tps > 0;
}

// replayFrom says where a replayed speed comes from, in the words the dialog shows: the Host, how many answers, the
// window and the day of the latest.
export function replayFrom(r) {
  const s = r.speed;
  const answers = `${s.runs} answer${s.runs === 1 ? "" : "s"}`;
  const first = s.ttft_ms > 0 ? ` First token after ${seconds(s.ttft_ms / 1000, 2)}, also a median.` : "";
  return `Measured by Vesta on ${r.host}: the median of ${answers} in the last 30 days, the latest on ${isoDay(s.at, true)}.${first}`;
}

function stateCell(r, host) {
  if (!r.local) return `<span class="state unk" title="${esc(`Show ${host.name} to see its states`)}"><span class="dot"></span><span>—</span></span>`;
  const st = stateView({ state: r.state || "stopped" }, Date.now() / 1000);
  return `<span class="state"><span class="dot ${st.tone}"></span><span>${esc(st.label)}</span></span>`;
}

// setModelsKept takes the units of the state on screen: while a unit is pinned with Keep, a model cannot start from here.
let keptBy = "";
export function setModelsKept(units) {
  keptBy = keptLabels(units)[0] || "";
}

function actionsCell(r, host) {
  const name = esc(r.name);
  if (!r.local) {
    return `<button class="rlink" type="button" data-show-host="${esc(host.name)}" aria-label="Show on ${esc(host.name)} for ${name}">Show on ${esc(host.name)}</button>`;
  }
  const where = fleet.on ? ` on ${esc(fleet.on)}` : "";
  // The name starts with the visible words ("Stop on vicuna"), then says which recipe.
  const labelled = (verb) => `${verb}${where}${where ? "," : ""} ${name}`;
  const out = [];
  if (r.status === "draft" && r.source === "cookbook" && !r.alias) {
    out.push(`<button class="btn sm quiet" type="button" data-del="${esc(r.id)}" aria-label="Delete ${name}">Delete</button>`);
  }
  if (r.template && !r.error) {
    const on = editing() === r.id;
    out.push(`<button class="btn sm quiet" type="button" data-edit="${esc(r.id)}" aria-expanded="${on}" aria-controls="editor" aria-label="${on ? "Editing" : "Edit"} ${name}">${on ? "Editing" : "Edit"}</button>`);
  }
  if (LIVE.has(r.state)) {
    out.push(`<button class="btn sm" type="button" data-act="down" data-model="${esc(r.id)}" aria-label="${labelled("Stop")}">Stop${where}</button>`);
  } else if (installNote(r.short) && !r.error) {
    out.push(`<button class="btn sm" type="button" data-act="install" data-model="${esc(r.id)}" aria-label="${labelled("Install")}">Install${where}</button>`);
  } else if (r.runnable && !r.error) {
    const start = keptBy ? ` disabled title="${esc(`Unpin ${keptBy} first`)}"` : ` data-act="up" data-model="${esc(r.id)}"`;
    out.push(`<button class="btn sm" type="button"${start} aria-label="${labelled("Start")}">Start${where}</button>`);
  }
  return out.join("");
}

function launchID(r) {
  return `l-${r.id.replace(/[^A-Za-z0-9]/g, "-")}`;
}

function recipeRowHTML(m, r, host) {
  const l = recipeLabel(r, m.id);
  const rn = `<span class="rn"><b>${esc(l.engine)}</b> <span class="num">${esc(l.ctx)}</span>${l.variant ? ` <span class="rvar">${esc(l.variant)}</span>` : ""}</span>`;
  const open = view.open.has(r.id);
  const name = r.launch
    ? `<button type="button" class="rtoggle" aria-expanded="${open}" aria-controls="${launchID(r)}" data-launch="${esc(r.id)}" title="${esc(r.name)}">${ICON_CHEVRON}${rn}<span class="sr">, show launch</span></button>`
    : `<span class="rtoggle plain" title="${esc(r.name)}">${rn}</span>`;
  const words = [STATUS[r.status], r.template ? "Settings" : "Frozen"].filter(Boolean).join(" · ");
  const tags = [
    r.alias ? `<span class="tag alias" title="Alias">${esc(r.alias)}</span>` : "",
    r.status === "draft" ? `<span class="tag draft">Draft</span>` : "",
    r.quant ? `<span class="tag q" title="${esc(r.quant.bits ? `Weights quantized to about ${r.quant.bits} bits` : `Weights quantized with ${r.quant.label}; their names do not say how many bits`)}">${esc(r.quant.label)}</span>` : "",
    r.adapter ? `<span class="tag" title="${esc(`LoRA adapter ${r.adapter.path} from ${r.adapter.weights}`)}">LoRA</span>` : "",
    `<span>${words}</span>`,
    !r.runnable && r.needs > 1 ? `<span class="tag need">Needs ${r.needs} cards</span>` : "",
    r.short ? `<span class="tag need" title="${esc(r.short)}">${esc(shortTag(r.short))}</span>` : "",
  ].join("");
  const err = r.error ? `<p class="reason">${esc(r.error)}</p>` : "";
  const vram = r.vram.peak_gib ? `${r.vram.peak_gib} <span class="sub">of ${r.vram.card_gib} GB</span>` : `${r.vram.card_gib} GB`;
  const prefill = r.speed?.prefill_tps ? `<span class="v">${tps(r.speed.prefill_tps)}</span>` : `<span class="v none">—</span>`;
  const row = `<tr class="rrow${editing() === r.id ? " is-base" : ""}" data-recipe="${esc(r.id)}">
  <td class="c-name">${name}<span class="rtags">${tags}</span>${err}</td>
  <td class="c-dec r" data-label="Decode t/s">${decodeCell(r)}</td><td class="c-pre r" data-label="Prefill t/s">${prefill}</td><td class="c-vram r" data-label="VRAM"><span class="v">${vram}</span></td>
  <td class="c-state">${stateCell(r, host)}</td><td class="c-act"><span class="racts">${actionsCell(r, host)}</span></td></tr>`;
  if (!r.launch) return row;
  return `${row}<tr class="rlaunch" id="${launchID(r)}"${open ? "" : " hidden"}><td colspan="6"><p class="rfull mono">${esc(r.profile)}</p><p class="rnote">Frozen: it runs exactly as written and has no settings.</p>${installHTML(r)}
  ${open ? `<div class="pfrozen"><pre class="argv mono" role="region" tabindex="0" aria-label="Command of ${esc(r.id)}">${argvHTML(argvOf(r.launch))}</pre>${launchFactsHTML(r.launch)}</div>` : ""}</td></tr>`;
}

function groupHTML(m, g) {
  const h = g.host;
  const card = cardLabel(g.recipes[0].card);
  const notice = h.status === "unreachable"
    ? `<span class="pnotice" role="status"><i class="dot warn"></i>${esc(h.name)} did not answer; showing lab proofs</span>`
    : "";
  const own = h.local ? `<span class="tag">${fleet.on ? `via ${esc(fleet.self)}` : "This Host"}</span>` : "";
  return `<tbody><tr class="rgroup"><th colspan="6" scope="rowgroup"><span class="rg"><b>${esc(h.name)}</b><span>${esc(card.name)}${card.mem ? ` · ${esc(card.mem)}` : ""}</span>${own}${notice}<span class="count num">${g.recipes.length}</span></span></th></tr>
${g.recipes.map((r) => recipeRowHTML(m, r, h)).join("")}</tbody>`;
}

function recipesHTML(m) {
  return `<section class="card panel rpanel" aria-label="Recipes for ${esc(m.name)}">
  <div class="rhead"><h3 class="psec">Recipes on your Fleet <span class="count num">${m.recipes.length}</span></h3></div>
  <div class="rlegend"><span><i class="src measured"></i>Measured by Vesta: requests your Fleet served, last 30 days</span><span><i class="src lab"></i>Lab proof on this card, from the Registry</span><span>Prompts differ, so the two are not strictly comparable.</span></div>
  <table class="rtable">
  <thead><tr><th scope="col">Recipe</th><th scope="col" class="r">Decode t/s</th><th scope="col" class="r">Prefill t/s</th><th scope="col" class="r">VRAM</th><th scope="col">State</th><th scope="col" class="c-act"><span class="sr">Actions</span></th></tr></thead>
  ${hostGroups(m, view.data.hosts).map((g) => groupHTML(m, g)).join("")}
  </table>
</section>`;
}

// paintBare reports whether the Fleet has no model to show at all, and styles the view for it: one panel saying what
// to do, with no sort, filter or detail to look at.
function paintBare() {
  const bare = view.data?.models.length === 0;
  $("view-models").classList.toggle("bare", bare);
  return bare;
}

function renderDetail() {
  if (paintBare()) {
    $("mdetail").innerHTML = "";
    return;
  }
  const m = selectedModel();
  if (!m) {
    $("mdetail").innerHTML = `<section class="card panel pempty"><div class="empty"><span class="empty-h">Pick a model</span><span class="empty-p">You will see how smart and how fast it is, and its recipes on your Fleet.</span></div></section>`;
    return;
  }
  const keep = focusedSelector();
  $("mdetail").innerHTML = headHTML(m) + recipesHTML(m);
  if (keep) $("mdetail").querySelector(keep)?.focus({ preventScroll: true });
}

// focusedSelector says how to find again the element of the detail that has focus, so a repaint (they come with
// every state change) does not drop focus to the page. "" when focus is elsewhere, on something unnamed, or was left by a
// mouse click (no focus ring): a repaint must not put an invisible focus on another control.
function focusedSelector() {
  const el = document.activeElement;
  if (!el || !$("mdetail").contains(el) || !el.matches(":focus-visible")) return "";
  if (el.tagName === "H2") return "h2";
  for (const attr of ["data-edit", "data-del", "data-launch", "data-show-host", "data-replay"]) {
    if (el.hasAttribute(attr)) return `[${attr}="${CSS.escape(el.getAttribute(attr))}"]`;
  }
  // Start becomes Stop once the state changes, so the model names the button, not the act.
  if (el.dataset.act) return `button[data-act][data-model="${CSS.escape(el.dataset.model)}"]`;
  return "";
}

function select(id) {
  if (id !== view.selected) {
    closeEditor();
    view.open.clear();
  }
  view.selected = id;
  renderList();
  renderDetail();
}

// modelsNav is what the URL says about the view: the selected model and the sort.
export function modelsNav() {
  return { model: view.selected, sort: view.sort };
}

// setModelsNav applies the model and sort a URL names (each ignored when empty or unknown) without touching the
// history and without loading: the caller shows the view next (showModels), which loads it with the sort and falls
// back to the first model when the list lacks the selected one.
export function setModelsNav({ model, sort }) {
  if (sort && SORT_KEYS.includes(sort) && sort !== view.sort) {
    view.sort = sort;
    saveSort(sort);
  }
  if (model && model !== view.selected) {
    closeEditor();
    view.open.clear();
    view.selected = model;
  }
}

// refresh reloads the models and repaints. The selection, open launches and the editor stay.
async function refresh() {
  const seq = ++view.seq;
  let data;
  try {
    data = await get(`/models?sort=${view.sort}`);
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 401)) fail(`Could not load models: ${err.message}`);
    return;
  }
  if (seq !== view.seq) return;
  view.data = data;
  if (!selectedModel()) {
    select(data.models[0]?.id || "");
    navigated(false);
    return;
  }
  renderList();
  renderDetail();
}

// install installs the recipe of an Install button, telling how it goes in toasts: a download takes minutes.
async function install(btn) {
  const recipe = btn.dataset.model;
  const at = fleet.on || "";
  notify(`Installing ${recipe}${at ? ` on ${at}` : ""}…`);
  try {
    const st = await installOn(at, recipe);
    if (st.phase === "failed") fail(`${recipe}: ${installWords(st)}`);
    else notify(`${recipe} installed`);
  } catch (err) {
    fail(`${recipe}: ${err.message}`);
  }
  await refresh();
}

async function startStop(btn) {
  btn.setAttribute("aria-disabled", "true"); // not disabled: a disabled button drops the keyboard's focus
  if (btn.dataset.act === "install") return install(btn);
  const up = btn.dataset.act === "up";
  const at = fleet.on || "";
  try {
    await post(up ? "/up" : "/down", { model: btn.dataset.model });
  } catch (err) {
    if (up) reportStartFailure({ notify, fail }, err, btn.dataset.model, at);
    else fail(`${btn.dataset.model}: ${err.message}`);
  }
  await refresh();
}

async function deleteDraft(id) {
  if (!confirm(`Delete Draft ${id}? The removal is committed and pushed.`)) return;
  try {
    const reply = await del(`/drafts?id=${encodeURIComponent(id)}`);
    if (reply.push_error) fail(`Deleted ${id}, but not pushed: ${reply.push_error}. The next save pushes it.`);
    else notify(`Deleted ${id}`);
  } catch (err) {
    fail(err.message);
  }
  if (editing() === id) closeEditor();
  await refresh();
}

// The Replay dialog sits outside #mdetail, so the repaints that come with every state change do not restart it.
let replaying = { recipe: null, stop: () => {} };

function recipeById(id) {
  for (const m of view.data?.models || []) {
    const r = m.recipes.find((x) => x.id === id);
    if (r) return { m, r };
  }
  return null;
}

function paintReplay(r, tokens, { shown, phase }) {
  const s = r.speed;
  $("replay-out").innerHTML = answerHTML(tokens.slice(0, shown).join(""));
  $("replay-out").dataset.phase = phase;
  $("replay-again").textContent = phase === "done" ? "Replay again" : "Restart";
  $("replay-status").textContent = {
    waiting: `Waiting for the first token${s.ttft_ms > 0 ? `, ${seconds(s.ttft_ms / 1000, 2)}` : ""}`,
    writing: `Writing at ${speedWords(s.decode_tps)}`,
    done: `Replayed at ${speedWords(s.decode_tps)}`,
  }[phase];
}

function playReplay() {
  const r = replaying.recipe;
  replaying.stop();
  const tokens = tokenize(ANSWER);
  const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  replaying.stop = startReplay({
    tokens, tps: r.speed.decode_tps, ttftMs: r.speed.ttft_ms || 0, reduced, onFrame: (f) => paintReplay(r, tokens, f),
  });
}

function openReplay(id) {
  const found = recipeById(id);
  if (!found || !replayable(found.r.speed)) return;
  const { m, r } = found;
  const label = recipeLabel(r, m.id);
  replaying.recipe = r;
  $("replay-h").textContent = `Replay ${m.name}, ${`${label.engine} ${label.ctx}`.trim()}`;
  $("replay-from").textContent = replayFrom(r);
  $("replay-note").textContent = replayNote(r.speed.decode_tps);
  $("replay").showModal();
  playReplay();
}

function closeReplay() {
  replaying.stop();
  const id = replaying.recipe?.id;
  replaying = { recipe: null, stop: () => {} };
  $("replay-out").innerHTML = "";
  // The repaints while the dialog was open replaced the button that had focus, so focus goes back by name.
  if (id) $("mdetail").querySelector(`button[data-replay="${CSS.escape(id)}"]`)?.focus({ preventScroll: true });
}

function toggleLaunch(id) {
  if (view.open.has(id)) view.open.delete(id);
  else view.open.add(id);
  renderDetail();
}

// showDetail brings the detail into view after a tap on a model where it stacks under the list (a phone), so the pick
// does not change something below the fold. A wider window shows both side by side, and Back and deep links do not tap.
function showDetail() {
  const detail = $("mdetail");
  if (detail.getBoundingClientRect().top < $("mnav").getBoundingClientRect().bottom) return;
  const still = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
  detail.scrollIntoView({ behavior: still ? "auto" : "smooth", block: "start" });
}

async function onClick(event) {
  const t = event.target;
  const pick = t.closest("[data-pick]");
  if (pick) {
    const changed = pick.dataset.pick !== view.selected;
    select(pick.dataset.pick);
    if (changed) {
      navigated(true);
      showDetail();
    }
    return;
  }
  const sort = t.closest("button[data-sortby]");
  // The column heads reverse the list when pressed again; a sort tab, or a head of another sort, starts it highest first.
  if (sort && sort.dataset.sortby === view.sort && sort.closest(".mcols")) {
    view.reversed = !view.reversed;
    return renderList();
  }
  if (sort && sort.dataset.sortby === view.sort && view.reversed) {
    view.reversed = false;
    return renderList();
  }
  if (sort && sort.dataset.sortby !== view.sort) {
    view.reversed = false;
    view.sort = sort.dataset.sortby;
    saveSort(view.sort);
    navigated(true);
    return refresh();
  }
  if (t.closest("[data-clear-filter]")) {
    view.filter = "";
    $("mfilter").value = "";
    return renderList();
  }
  const replay = t.closest("button[data-replay]");
  if (replay) return openReplay(replay.dataset.replay);
  const launch = t.closest("[data-launch]");
  if (launch) return toggleLaunch(launch.dataset.launch);
  const other = t.closest("[data-show-host]");
  if (other) return showHost(other.dataset.showHost);
  const edit = t.closest("button[data-edit]");
  if (edit) {
    await openEditor(edit.dataset.edit);
    renderDetail();
    $("editor").scrollIntoView({ behavior: "smooth", block: "start" });
    $("ed-h")?.focus({ preventScroll: true }); // renderDetail repainted the Edit button that had focus
    return;
  }
  const act = t.closest("button[data-act]");
  if (act && !act.disabled && act.getAttribute("aria-disabled") !== "true") return startStop(act);
  const remove = t.closest("button[data-del]");
  if (remove) return deleteDraft(remove.dataset.del);
}

function onInput(event) {
  if (event.target.id !== "mfilter") return;
  view.filter = event.target.value;
  renderList();
}

const refreshSoon = debounce(() => {
  if (view.visible) refresh();
}, REFRESH_MS);

// initModels wires the view's controls and the Draft editor. deps.notify and deps.fail show messages; deps.showHost(name) puts
// another Host on screen; deps.navigated(push) says the selected model or the sort changed, so the URL follows (push
// for the user's pick, replace for the first model picked on load).
export function initModels(deps) {
  notify = deps.notify;
  fail = deps.fail;
  showHost = deps.showHost;
  navigated = deps.navigated;
  initEditor({ notify, fail, onSaved: refresh, onClosed: renderDetail });
  $("mnav").addEventListener("click", onClick);
  $("mnav").addEventListener("input", onInput);
  $("mdetail").addEventListener("click", onClick);
  $("replay-again").addEventListener("click", playReplay);
  $("replay-close").addEventListener("click", () => $("replay").close());
  $("replay").addEventListener("close", closeReplay);
  $("replay").addEventListener("click", (event) => {
    if (event.target === $("replay")) $("replay").close(); // a press on the backdrop
  });
}

// showModels loads and draws the view; it stays current while visible.
export async function showModels() {
  view.visible = true;
  await refresh();
}

export function hideModels() {
  view.visible = false;
}

// setModelsHost says which Host serves the page (self) and which peer is on screen ("" for self). It drops what was
// loaded for the Host before, keeping the selected model, so a switch never shows one Host's recipes as another's.
export function setModelsHost(self, on) {
  fleet.self = self;
  fleet.on = on;
  closeEditor();
  view.data = null;
  view.open.clear();
  view.seq++;
  $("mlist").innerHTML = "";
  $("mdetail").innerHTML = "";
}

// modelsStateChanged is called on every state or event message: a Deployment changed, so reload while visible.
export function modelsStateChanged() {
  if (view.visible) refreshSoon();
}
