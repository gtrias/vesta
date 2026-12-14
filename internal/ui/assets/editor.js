// The Draft editor: the settings of a recipe of an engine profile beside a live launch preview, saved as a Draft into the Cookbook
// (and optionally started). The Models view opens it under a model and uses launchFactsHTML and argvHTML for frozen
// launches. The exported helpers at the top are pure, for jstest.
import { get, post } from "./api.js";
import { ctxK, esc } from "./format.js";

const $ = (id) => document.getElementById(id);
const PREVIEW_MS = 300;

const ENGINES = {
  basalt: "Basalt", "llama.cpp": "llama.cpp", vllm: "vLLM", sglang: "SGLang", tabbyapi: "tabbyAPI",
  exllamav3: "ExLlamaV3", "mlx-lm": "MLX LM", "mlx-vlm": "MLX VLM",
};

const LABELS = {
  ctx: "Context", pool: "Pool", seqs: "Sequences", kv: "KV cache", mem: "Memory fraction", chunk: "Prefill chunk",
  vision: "Images", vision_mode: "Mode", tools: "Tool parser", think: "Reasoning parser", gguf: "GGUF file",
  extra: "Extra arguments", draft: "Draft model", cache: "Cache", vars: "Profile variables", ready: "Ready after",
};

const GROUPS = [
  ["Context and memory", ["ctx", "pool", "seqs", "kv", "mem", "chunk"]],
  ["Vision", ["vision", "vision_mode"]],
  ["Parsers", ["tools", "think"]],
  ["Launch", ["gguf", "extra"]],
];
const WIDE = new Set(["extra", "gguf", "vars"]);

const ICON_CHEVRON = `<svg class="ico" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 4 4 4-4 4"/></svg>`;
const ICON_RESET = `<svg class="ico" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 3.5V7h3.5"/><path d="M3.3 7A5 5 0 1 1 4 11.2"/></svg>`;

// fieldKind picks the input for a setting from its default: a toggle for booleans, a number field for numbers, text
// otherwise.
export function fieldKind(value) {
  if (typeof value === "boolean") return "bool";
  if (typeof value === "number") return "number";
  return "text";
}

// changedKeys lists, in the defaults' order, the settings whose value differs from the profile default.
export function changedKeys(values, defaults) {
  return Object.keys(defaults).filter((k) => k in values && values[k] !== defaults[k]);
}

// readField turns an input into a setting value of the given kind. A number field that does not hold a plain decimal
// number gives undefined, so the caller can mark it and keep the last good value.
export function readField(kind, input) {
  if (kind === "bool") return input.checked;
  if (kind === "number") {
    const s = input.value.trim();
    return /^-?\d+(\.\d+)?$/.test(s) ? Number(s) : undefined;
  }
  return input.value;
}

// fieldProblem is the one-line hint for a setting input that cannot be saved as it stands, or "" when it can.
export function fieldProblem(kind, input) {
  if (readField(kind, input) !== undefined) return "";
  return input.value.trim() === "" ? "Enter a number." : "Not a plain number; use digits, like 131072.";
}

// blockedText says why Save is off while count settings hold values that cannot be saved.
export function blockedText(count) {
  return `Fix the ${count === 1 ? "setting" : `${count} settings`} marked invalid before saving.`;
}

// shellWord quotes w for a POSIX shell when it holds anything outside a safe set, so a preview can be pasted.
export function shellWord(w) {
  if (w !== "" && /^[\w@%+=:,./-]+$/.test(w)) return w;
  return `'${w.replace(/'/g, `'"'"'`)}'`;
}

// argvOf is what a launch runs: a host launch's command, or a container's entrypoint and arguments.
export function argvOf(launch) {
  if (!launch) return [];
  if (launch.kind === "host") return launch.command || [];
  return [...(launch.entrypoint || []), ...(launch.args || [])];
}

// argvLines splits argv into display lines: the program and its leading words, then one line per flag with the
// values that follow it.
export function argvLines(argv) {
  const lines = [];
  for (const w of argv) {
    if (lines.length === 0 || /^--?[A-Za-z]/.test(w)) lines.push([w]);
    else lines[lines.length - 1].push(w);
  }
  return lines;
}

// changedLines marks each line of lines that base does not have (each base line matches once).
export function changedLines(lines, baseLines) {
  const left = new Map();
  for (const l of baseLines) left.set(l.join("\0"), (left.get(l.join("\0")) || 0) + 1);
  return lines.map((l) => {
    const k = l.join("\0");
    const n = left.get(k) || 0;
    if (n > 0) {
      left.set(k, n - 1);
      return false;
    }
    return true;
  });
}

// argvHTML renders argv one line per flag, shell-quoted, with the lines base does not have marked. Without base
// nothing is marked.
export function argvHTML(argv, base) {
  const lines = argvLines(argv);
  const marked = base ? changedLines(lines, argvLines(base)) : lines.map(() => false);
  return lines
    .map((l, i) => {
      const text = esc(l.map(shellWord).join(" "));
      const body = marked[i] ? `<mark>${text}</mark>` : text;
      const cont = i < lines.length - 1 ? " \\" : "";
      return `<span class="cl${i === 0 ? " first" : ""}">${body}${cont}</span>`;
    })
    .join("");
}

// splitAbout keeps a long profile note readable: the first sentence or two up front, the rest behind "More".
export function splitAbout(text) {
  const s = (text || "").trim();
  if (s.length <= 280) return { lead: s, more: "" };
  const cut = s.lastIndexOf(". ", 280);
  if (cut < 80) return { lead: s, more: "" };
  return { lead: s.slice(0, cut + 1), more: s.slice(cut + 2) };
}

// engineParts splits a launch's engine, such as "exllamav3-nvme-b70", into a known engine's display name and the
// variant after it. An engine it does not know is its own name.
export function engineParts(engine) {
  const key = Object.keys(ENGINES)
    .filter((k) => engine === k || engine.startsWith(`${k}-`))
    .sort((a, b) => b.length - a.length)[0];
  return key ? { name: ENGINES[key], variant: engine.slice(key.length + 1) } : { name: engine, variant: "" };
}

// fieldGroups sorts a profile's settings into the form's groups, each in a fixed order; any setting no group names
// goes to Launch. Empty groups are left out.
export function fieldGroups(defaults) {
  const keys = Object.keys(defaults);
  const named = new Set(GROUPS.flatMap(([, ks]) => ks));
  return GROUPS.map(([title, ks]) => {
    const own = ks.filter((k) => keys.includes(k));
    if (title === "Launch") own.unshift(...keys.filter((k) => !named.has(k)));
    return { title, keys: own };
  }).filter((g) => g.keys.length > 0);
}

// tokensShort writes a token count that is a whole number of K as "192k", else "".
export function tokensShort(n) {
  return typeof n === "number" && n >= 1024 && n % 1024 === 0 ? ctxK(n) : "";
}

// valueText shows a setting's value in prose: numbers grouped, booleans On or Off, an empty string as "(empty)".
export function valueText(v) {
  if (typeof v === "number") return v.toLocaleString("en-US");
  if (typeof v === "boolean") return v ? "On" : "Off";
  if (v === "" || v === null || v === undefined) return "(empty)";
  return String(v);
}

// debounce calls fn once, ms after the last call of a burst.
export function debounce(fn, ms) {
  let timer = 0;
  return (...args) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), ms);
  };
}

// adapterOf is the adapter a Draft request carries: the two fields trimmed, or null when both are empty.
export function adapterOf(fields) {
  const weights = (fields.weights || "").trim();
  const path = (fields.path || "").trim();
  return weights || path ? { weights, path } : null;
}

let notify = () => {};
let fail = () => {};
let onSaved = async () => {};
let onClosed = () => {};
const ed = {
  profile: null, // the engine profile, from GET /profiles
  base: "", // recipe id the form starts from; "" when closed
  baseLaunch: null,
  baseName: "",
  values: {},
  adapter: { weights: "", path: "" }, // the LoRA adapter fields, as typed
  variant: "",
  preview: null, // the last POST /drafts/preview reply
  previewError: "",
  invalid: new Set(), // keys of the settings whose input is not a valid value
  seq: 0, // drops preview replies that arrive after a newer request
  busy: false,
};

function fieldHTML(key, def, value) {
  const kind = fieldKind(def);
  const id = `pf-${key}`;
  const label = `<label class="pfield-k" for="${esc(id)}"${LABELS[key] ? ` title="${esc(`Setting ${key}`)}"` : ""}>${esc(LABELS[key] || key)}</label>`;
  const reset = `<button type="button" class="preset" data-reset="${esc(key)}" aria-label="Reset ${esc(LABELS[key] || key)} to ${esc(valueText(def))}" title="Reset to ${esc(valueText(def))}">${ICON_RESET}</button>`;
  let box;
  let hint = "";
  if (kind === "bool") {
    box = `<label class="pbox pcheck"><input type="checkbox" id="${esc(id)}" data-key="${esc(key)}" data-kind="bool"${value ? " checked" : ""}><span class="on">On</span><span class="off">Off</span><span class="pspacer"></span>${reset}</label>`;
  } else {
    const unit = kind === "number" ? `<span class="punit num" aria-hidden="true">${tokensShort(value)}</span>` : "";
    hint = kind === "number" ? `<p class="pfield-err" id="pe-${esc(key)}" hidden></p>` : "";
    box = `<div class="pbox"><input type="text" inputmode="${kind === "number" ? "decimal" : "text"}" id="${esc(id)}" class="pinput mono" data-key="${esc(key)}" data-kind="${kind}" value="${esc(value ?? "")}" autocomplete="off" spellcheck="false">${unit}${reset}</div>`;
  }
  const wide = WIDE.has(key) || (kind === "text" && String(def).length > 24);
  return `<div class="pfield${wide ? " wide" : ""}" data-field="${esc(key)}">${label}${box}${hint}<p class="pdef num"><i class="dot chg" aria-hidden="true"></i><span class="clip">Default ${esc(valueText(def))}</span></p></div>`;
}

const ADAPTER_FIELDS = [
  ["weights", "Weights", "org/repo@<40-hex revision>"],
  ["path", "File or directory", "adapter-F16.gguf"],
];

function adapterHTML() {
  const fields = ADAPTER_FIELDS.map(([k, label, hint]) => {
    const id = `pa-${k}`;
    const reset = `<button type="button" class="preset" data-adapter-reset="${k}" aria-label="Clear adapter ${label.toLowerCase()}" title="Clear">${ICON_RESET}</button>`;
    return `<div class="pfield wide" data-adapter-field="${k}"><label class="pfield-k" for="${id}">${label}</label><div class="pbox"><input type="text" id="${id}" class="pinput mono" data-adapter="${k}" value="${esc(ed.adapter[k])}" placeholder="${esc(hint)}" autocomplete="off" spellcheck="false">${reset}</div></div>`;
  }).join("");
  return `<fieldset class="pset"><legend>LoRA adapter</legend><p class="fine">Applied over the recipe's weights; empty for none. Vesta does not download it: put it in the Store first.</p><div class="pfields">${fields}</div></fieldset>`;
}

function editorHTML(p) {
  const groups = fieldGroups(p.defaults)
    .map((g) => `<fieldset class="pset"><legend>${esc(g.title)}</legend><div class="pfields">${g.keys.map((k) => fieldHTML(k, p.defaults[k], ed.values[k])).join("")}</div></fieldset>`)
    .join("");
  const { lead, more } = splitAbout(p.about);
  const about = lead
    ? `<div class="pabout"><p>${esc(lead)}</p>${more ? `<details><summary>${ICON_CHEVRON}More</summary><p>${esc(more)}</p></details>` : ""}</div>`
    : "";
  return `<div class="ped-h"><h3 class="psec" id="ed-h" tabindex="-1">New Draft from <span class="mono">${esc(ed.baseName)}</span></h3><button class="btn sm quiet" type="button" data-edit-close>Close</button></div>
<form class="peditor" id="pform" autocomplete="off">
  <section class="card panel" aria-labelledby="pf-h">
    <div class="pform-h"><h3 class="psec" id="pf-h">Settings <span class="chg num" id="pf-chg"></span></h3><button class="btn sm quiet" type="button" data-reset-all>Reset all</button></div>
    ${about}${groups}${p.adapter ? adapterHTML() : ""}
  </section>
  <section class="card panel ppreview" aria-labelledby="pv-h">
    <div class="phead-row"><h3 class="psec" id="pv-h">Launch preview</h3><span class="fine">Highlighted: changes from ${esc(ed.baseName)}</span></div>
    <pre class="argv mono" id="pv-argv" role="region" tabindex="0" aria-label="Launch preview command"></pre>
    <dl class="pfacts"><dt>Environment</dt><dd class="mono" id="pv-env"></dd><dt>Cookbook file</dt><dd class="mono" id="pv-path"></dd></dl>
    <div class="psave">
      <div class="pfield" id="pv-variant">
        <label class="pfield-k" for="pf-variant">Variant <span class="fine" id="pv-variant-note">optional</span></label>
        <div class="pbox"><input type="text" id="pf-variant" class="pinput mono" data-variant value="${esc(ed.variant)}" placeholder="e.g. kv-q8" autocomplete="off" spellcheck="false" aria-describedby="pv-err"></div>
        <p class="reason" id="pv-err" role="alert" hidden></p>
      </div>
      <div class="pform-acts"><button class="btn" type="button" data-save="start">Save and Start</button><button class="btn primary" type="button" data-save="save">Save Draft</button></div>
      <p class="fine">Saving commits the file to the Cookbook and pushes it.</p>
    </div>
  </section>
</form>`;
}

// launchFactsHTML lists what a frozen launch runs besides its command.
export function launchFactsHTML(l) {
  const env = Object.keys(l.env || {}).sort();
  const mono = (items) => `<span class="mono">${items.map((s) => `<span>${esc(s)}</span>`).join("")}</span>`;
  const rows = [
    ["Runs as", l.kind === "host" ? "Host process" : "Container"],
    ["Context", `<b>${valueText(l.ctx)}</b> tokens`],
    ["Sequences", valueText(l.seqs)],
    l.shm ? ["Shared mem", esc(l.shm)] : null,
    ["Environment", env.length ? mono(env.map((k) => `${k}=${l.env[k]}`)) : "No variables set"],
    l.image ? ["Image", mono([l.image])] : l.install ? ["Install", mono([l.install])] : null,
    (l.weights || []).length ? ["Weights", mono(l.weights.map((w) => w.repo))] : null,
  ].filter(Boolean);
  return `<dl class="pfacts num">${rows.map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("")}</dl>`;
}

function box() {
  return $("editor");
}

function paintChanged() {
  const p = ed.profile;
  if (!p || !$("pform")) return;
  const changed = new Set(changedKeys(ed.values, p.defaults));
  for (const el of document.querySelectorAll("#pform .pfield[data-field]")) {
    el.classList.toggle("changed", changed.has(el.dataset.field));
  }
  let count = changed.size;
  for (const el of document.querySelectorAll("#pform .pfield[data-adapter-field]")) {
    const set = ed.adapter[el.dataset.adapterField].trim() !== "";
    el.classList.toggle("changed", set);
    if (set) count++;
  }
  $("pf-chg").innerHTML = count ? `<i class="dot chg" aria-hidden="true"></i> ${count} changed` : "";
  document.querySelector("[data-reset-all]").disabled = count === 0 && ed.invalid.size === 0;
}

function paintPreview() {
  if (!$("pv-argv")) return;
  const pv = ed.preview;
  const conflict = pv?.conflict || "";
  const err = ed.invalid.size ? blockedText(ed.invalid.size) : ed.previewError || conflict;
  $("pv-err").hidden = !err;
  $("pv-err").innerHTML = err ? `<i class="dot bad"></i><span>${esc(err)}</span>` : "";
  const clash = ed.invalid.size === 0 && Boolean(conflict);
  $("pv-variant").classList.toggle("invalid", clash);
  $("pv-variant-note").textContent = clash ? "needed for this Draft" : "optional";
  $("pf-variant").setAttribute("aria-invalid", String(clash));
  $("pv-argv").innerHTML = pv ? argvHTML(argvOf(pv.launch), argvOf(ed.baseLaunch)) : "";
  const env = pv?.launch?.env || {};
  const keys = Object.keys(env).sort();
  $("pv-env").innerHTML = keys.length ? keys.map((k) => `<span>${esc(k)}=${esc(env[k])}</span>`).join("") : "No variables set";
  if (pv) {
    const cut = pv.path.lastIndexOf("/") + 1;
    $("pv-path").innerHTML = `<span>${esc(pv.path.slice(0, cut))}</span><b>${esc(pv.path.slice(cut))}</b>${pv.exists ? ` <span class="fine">already saved</span>` : ""}`;
  } else {
    $("pv-path").textContent = "";
  }
  for (const b of document.querySelectorAll("[data-save]")) b.disabled = ed.busy || !pv || Boolean(err);
}

function draftBody() {
  return { base: ed.base, values: ed.values, adapter: adapterOf(ed.adapter), variant: ed.variant.trim() };
}

async function runPreview() {
  if (!ed.base) return;
  const seq = ++ed.seq;
  try {
    const plan = await post("/drafts/preview", draftBody());
    if (seq !== ed.seq) return;
    ed.preview = plan;
    ed.previewError = "";
  } catch (err) {
    if (seq !== ed.seq) return;
    ed.preview = null;
    ed.previewError = err.message;
  }
  paintPreview();
}

const schedulePreview = debounce(runPreview, PREVIEW_MS);

function setInput(key, value) {
  const input = document.querySelector(`#pform [data-key="${CSS.escape(key)}"]`);
  if (!input) return;
  if (input.dataset.kind === "bool") input.checked = Boolean(value);
  else input.value = String(value);
  const unit = input.parentElement.querySelector(".punit");
  if (unit) unit.textContent = tokensShort(value);
  markField(input, "");
}

// markField shows problem under a setting's input ("" clears it) and keeps ed.invalid, which gates Save, in step.
function markField(input, problem) {
  const field = input.closest(".pfield");
  const hint = field.querySelector(".pfield-err");
  field.classList.toggle("invalid", problem !== "");
  if (hint) {
    hint.hidden = problem === "";
    hint.textContent = problem;
  }
  if (problem) {
    ed.invalid.add(input.dataset.key);
    input.setAttribute("aria-invalid", "true");
    if (hint) input.setAttribute("aria-describedby", hint.id);
  } else {
    ed.invalid.delete(input.dataset.key);
    input.removeAttribute("aria-invalid");
    input.removeAttribute("aria-describedby");
  }
}

function resetField(key) {
  const p = ed.profile;
  if (!p) return;
  ed.values[key] = p.defaults[key];
  setInput(key, p.defaults[key]);
  paintChanged();
  paintPreview();
  schedulePreview();
}

function resetAdapter(key) {
  ed.adapter[key] = "";
  const input = document.querySelector(`#pform [data-adapter="${CSS.escape(key)}"]`);
  if (input) input.value = "";
}

function resetAll() {
  const p = ed.profile;
  if (!p) return;
  for (const k of Object.keys(p.defaults)) {
    ed.values[k] = p.defaults[k];
    setInput(k, p.defaults[k]);
  }
  for (const k of Object.keys(ed.adapter)) resetAdapter(k);
  paintChanged();
  paintPreview();
  schedulePreview();
}

async function saveDraft(start) {
  if (ed.invalid.size) return;
  ed.busy = true;
  paintPreview();
  let reply;
  try {
    reply = await post("/drafts", draftBody());
    if (reply.push_error) fail(`Saved ${reply.id}, but not pushed: ${reply.push_error}. Save again to retry the push.`);
    else notify(`Saved ${reply.id}`);
  } catch (err) {
    fail(err.message);
  } finally {
    ed.busy = false;
  }
  if (!reply) {
    paintPreview();
    return;
  }
  await openEditor(reply.id);
  if (start) {
    try {
      await post("/up", { model: reply.id });
    } catch (err) {
      fail(`${reply.id}: ${err.message}`);
    }
  }
  await onSaved(reply.id);
}

function onClick(event) {
  const t = event.target;
  if (t.closest("[data-edit-close]")) {
    const id = ed.base;
    closeEditor();
    document.querySelector(`button[data-edit="${CSS.escape(id)}"]`)?.focus(); // closing repaints the row it came from
    return;
  }
  const reset = t.closest("[data-reset]");
  if (reset) {
    event.preventDefault(); // the reset of a toggle sits inside its label
    return resetField(reset.dataset.reset);
  }
  const clear = t.closest("[data-adapter-reset]");
  if (clear) {
    resetAdapter(clear.dataset.adapterReset);
    paintChanged();
    schedulePreview();
    return;
  }
  if (t.closest("[data-reset-all]")) return resetAll();
  const save = t.closest("button[data-save]");
  if (save && !save.disabled) return saveDraft(save.dataset.save === "start");
}

function onInput(event) {
  const t = event.target;
  if (t.matches("[data-variant]")) {
    ed.variant = t.value;
    schedulePreview();
    return;
  }
  if (t.matches("[data-adapter]")) {
    ed.adapter[t.dataset.adapter] = t.value;
    paintChanged();
    schedulePreview();
    return;
  }
  if (!t.matches("[data-key]")) return;
  const value = readField(t.dataset.kind, t);
  markField(t, fieldProblem(t.dataset.kind, t));
  if (value === undefined) {
    paintChanged();
    paintPreview(); // the last good value stays in ed.values, but nothing can be saved until the field is fixed
    return;
  }
  ed.values[t.dataset.key] = value;
  const unit = t.parentElement.querySelector(".punit");
  if (unit) unit.textContent = tokensShort(value);
  paintChanged();
  paintPreview();
  schedulePreview();
}

// initEditor wires the editor box, #editor. deps.notify and deps.fail show messages; deps.onSaved(id) runs after a Draft is saved
// (and started), so the caller can reload; deps.onClosed runs when the editor closes.
export function initEditor(deps) {
  notify = deps.notify;
  fail = deps.fail;
  onSaved = deps.onSaved;
  onClosed = deps.onClosed;
  box().addEventListener("click", onClick);
  box().addEventListener("input", onInput);
  box().addEventListener("submit", (event) => event.preventDefault());
}

// editing is the recipe the editor starts from, or "" when it is closed.
export function editing() {
  return ed.base;
}

// openEditor opens the editor on recipe id, a recipe of an engine profile on this Host, reading the profile
// from GET /profiles.
export async function openEditor(id) {
  const seq = ++ed.seq; // closeEditor bumps it: a pick or a Host switch while the profile loads cancels the opening
  let profiles;
  try {
    profiles = await get("/profiles");
  } catch (err) {
    if (seq === ed.seq) fail(`Could not load the engine profile: ${err.message}`);
    return;
  }
  if (seq !== ed.seq) return;
  const p = profiles.find((x) => x.template && x.recipes.some((r) => r.id === id));
  const r = p?.recipes.find((x) => x.id === id);
  if (!r) {
    fail(`${id} has no engine profile on this Host`);
    return;
  }
  Object.assign(ed, {
    profile: p, base: id, baseLaunch: r.launch, baseName: r.name, values: { ...r.values },
    adapter: { weights: r.adapter?.weights || "", path: r.adapter?.path || "" }, variant: "", preview: null,
    previewError: "", invalid: new Set(),
  });
  box().innerHTML = editorHTML(p);
  box().hidden = false;
  paintChanged();
  paintPreview();
  runPreview();
}

// closeEditor hides the editor and drops its state.
export function closeEditor() {
  ed.seq++;
  if (!ed.base) return;
  ed.base = "";
  box().hidden = true;
  box().innerHTML = "";
  onClosed();
}
