// The Get started card at the top of Telemetry: four steps from a Host that has served nothing to its first request.
// It reads GET /start (what `vesta doctor`, `suggest` and `connect` say), can install and start the suggested model
// over POST /install and POST /up, and goes away for good, per browser, once the Host has served a request or the card
// is dismissed. The exported helpers are pure, for jstest.
import { ApiError, currentHost, get, installOn, post } from "./api.js";
import { esc, gib } from "./format.js";
import { installWords, startFailure } from "./hints.js";

const $ = (id) => document.getElementById(id);
const DONE_KEY = "vesta.getstarted.done";
const POLL_MS = 15000; // how often the card reads the Host again while it shows

// startSteps is the card's four steps with whether each is done: the Host passes doctor, a model is installed (the
// suggested one, or any offer of the Host), a tool is connected (a Client of a Harness, not the plain key `other`), and
// the first request is served. haveModel says whether the Host has an alias to ask for.
export function startSteps(data, haveModel) {
  const pick = data.suggest?.pick;
  return [
    { key: "host", title: "Host healthy", done: Boolean(data.doctor?.ok) },
    { key: "model", title: "A model installed", done: haveModel || Boolean(pick?.installed) },
    { key: "tool", title: "A tool connected", done: (data.tools || []).some((t) => t.connected && t.harness !== "other") },
    { key: "request", title: "The first request", done: Boolean(data.served) },
  ];
}

// sizeWords is a download's size for the suggestion: "5.3 GiB to download", or "installed" when nothing is left.
export function sizeWords(pick) {
  return pick.installed || !pick.download ? "installed" : `${gib(pick.download)} GiB to download`;
}

let deps = { notify: () => {}, fail: () => {} };
const gs = {
  data: null, // the GET /start reply for the Host on screen, null until it is read or when it cannot be
  haveModel: false, // the Host has an alias (an offer in its state)
  work: null, // an install and start in progress: {recipe, line, error}
  gen: 0, // counts Hosts loaded: a reply for an earlier one is dropped
};

function isDone() {
  try {
    return localStorage.getItem(DONE_KEY) === "1";
  } catch {
    return false; // storage blocked: the card shows until the Host has served a request
  }
}

function markDone() {
  try {
    localStorage.setItem(DONE_KEY, "1");
  } catch {
    // Not persisted; the card stays hidden for this page.
  }
}

function cmdHTML(text) {
  return `<div class="gs-cmd"><code class="mono">${esc(text)}</code><button class="btn sm quiet" type="button" data-copy="${esc(text)}" aria-label="Copy ${esc(text)}">Copy</button></div>`;
}

function hostStep(d) {
  const { doctor } = d;
  if (!doctor.ok) {
    const items = doctor.blocking.map((f) => `<li><b>${esc(f.check)}</b>: ${esc(f.message)}${f.fix ? `<br><span class="gs-fix">Fix: ${esc(f.fix)}</span>` : ""}</li>`);
    return `<p class="gs-p">${doctor.blocking.length === 1 ? "One thing stops" : `${doctor.blocking.length} things stop`} this Host from running a model:</p><ul class="gs-findings">${items.join("")}</ul>${cmdHTML("vesta doctor")}`;
  }
  const n = doctor.to_fix.length;
  return `<p class="gs-p">${doctor.passed} checks passed${n ? `, ${n} worth fixing` : ""}. <code class="mono">vesta doctor</code> has the details.</p>`;
}

function modelStep(d, done) {
  const { pick, why, closest, card } = d.suggest;
  if (gs.work && !gs.work.error) return `<p class="gs-p" role="status">${esc(gs.work.line)}</p>`;
  const failed = gs.work ? `<p class="gs-p gs-error" role="alert">${esc(gs.work.error)}</p>` : "";
  if (done) {
    return `${failed}<p class="gs-p">${pick ? `${esc(pick.model)} is installed.` : "This Host has a model."}</p>`;
  }
  if (!pick) {
    const near = closest ? `<br>Closest: <code class="mono">${esc(closest.recipe)}</code> (${esc(closest.reason)}).` : "";
    return `${failed}<p class="gs-p">No recipe qualifies as a first model${card ? ` on ${esc(card)}` : ""}: ${esc(why || "none of the recipes of this Host's card")}.${near}</p>${cmdHTML("vesta suggest --all")}`;
  }
  const speed = pick.tps ? `, ${Math.round(pick.tps)} tok/s proven on this card` : "";
  return `${failed}<p class="gs-p">Suggested for ${esc(card)}: <b>${esc(pick.model)}</b> (${esc(sizeWords(pick))}${esc(speed)}).</p>
<div class="gs-act"><button class="btn primary" type="button" data-gs-install="${esc(pick.recipe)}">Install and start</button><span class="fine">or in a shell:</span></div>${cmdHTML("vesta try")}`;
}

function toolStep(d, done) {
  if (done) return `<p class="gs-p">${esc(d.tools.filter((t) => t.connected && t.harness !== "other").map((t) => t.harness).join(", "))} connected.</p>`;
  const found = d.tools.filter((t) => t.found && t.harness !== "other");
  const lead = d.alias ? "" : `<p class="gs-p">A tool needs a model with an alias first: <code class="mono">vesta try</code> makes one.</p>`;
  if (!found.length) {
    return `${lead}<p class="gs-p">No coding tool of Vesta's list is on PATH. Connect one once it is installed, or take a key for any client:</p>${cmdHTML("vesta connect other")}`;
  }
  return `${lead}<p class="gs-p">Found on this machine: ${esc(found.map((t) => t.harness).join(", "))}.</p>${cmdHTML("vesta connect")}`;
}

function requestStep(d) {
  if (!d.alias) return `<p class="gs-p">Once a model has an alias, a <code class="mono">curl</code> with a key goes here; this step is done when the first request reaches the table below.</p>`;
  const other = d.tools.find((t) => t.harness === "other");
  const key = other?.connected ? "" : `<p class="gs-p">First make a key for it:</p>${cmdHTML("vesta connect other")}<p class="gs-p">Then:</p>`;
  return `${key}<p class="gs-p">${key ? "" : "Ask for an answer, "}and this step is done when the request reaches the table below.</p>${cmdHTML(d.curl)}`;
}

function render() {
  const el = $("getstarted");
  const d = gs.data;
  if (!d || d.served || isDone()) {
    el.hidden = true;
    return;
  }
  const steps = startSteps(d, gs.haveModel);
  const body = { host: hostStep, model: modelStep, tool: toolStep, request: requestStep };
  const firstOpen = steps.findIndex((s) => !s.done);
  el.hidden = false;
  el.innerHTML = `<div class="panel-head"><h2 id="gs-h" tabindex="-1">Get started</h2><button class="btn sm quiet" type="button" data-gs-dismiss>Dismiss</button></div>
<p class="fine gs-lead">From a fresh install to a first answer. This card goes away after the first request.</p>
<ol class="gs-steps">${steps.map((s, i) => `<li class="gs-step${s.done ? " done" : ""}${i === firstOpen ? " now" : ""}" data-step="${s.key}">
  <span class="gs-mark" aria-hidden="true">${s.done ? "✓" : i + 1}</span>
  <div class="gs-body"><h3 class="gs-title">${esc(s.title)}<span class="sr">${s.done ? ", done" : ""}</span></h3>${s.done && s.key === "request" ? "" : body[s.key](d, s.done)}</div></li>`).join("")}</ol>`;
}

// loadStart reads GET /start for the Host on screen. A Host that cannot answer (an older vesta, a daemon without the
// card) shows none.
export async function loadStart() {
  const gen = gs.gen;
  if (isDone()) {
    render();
    return;
  }
  try {
    const data = await get("/start");
    if (gen !== gs.gen) return;
    gs.data = data;
    if (data.served) markDone();
  } catch (err) {
    if (gen !== gs.gen) return;
    if (err instanceof ApiError && err.status === 401) throw err;
    gs.data = null;
  }
  render();
}

// setStartHost drops what the card knew when another Host is loaded.
export function setStartHost() {
  gs.gen++;
  gs.data = null;
  gs.work = null;
  gs.haveModel = false;
  render();
}

// startModels tells the card whether the Host has an offer (a model with an alias), from the state's models.
export function startModels(models) {
  const have = (models || []).length > 0;
  if (have === gs.haveModel) return;
  gs.haveModel = have;
  if (gs.data) loadStart().catch(() => {});
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// installAndStart installs recipe, follows the install's phase, then starts it.
async function installAndStart(recipe) {
  if (gs.work && !gs.work.error) return;
  const gen = gs.gen;
  const live = () => gen === gs.gen;
  gs.work = { recipe, line: "Starting the install…", error: "" };
  render();
  const fail = (message) => {
    if (!live()) return;
    gs.work = { recipe, line: "", error: message };
    render();
  };
  try {
    const st = await installOn(currentHost(), recipe, (status) => {
      if (live() && gs.work) {
        gs.work.line = installWords(status);
        render();
      }
    });
    if (st.phase === "failed") {
      fail(installWords(st));
      return;
    }
    if (!live()) return;
    gs.work.line = "Installed. Starting the model…";
    render();
    await post("/up", { model: recipe });
    if (!live()) return;
    gs.work = null;
    deps.notify(`${recipe} is running`);
  } catch (err) {
    fail(err instanceof ApiError ? startFailure(err, recipe).message : err.message);
    return;
  }
  loadStart().catch(() => {});
}

function onClick(event) {
  const t = event.target;
  const install = t.closest("[data-gs-install]");
  if (install) {
    installAndStart(install.dataset.gsInstall);
    return;
  }
  const copy = t.closest("[data-copy]");
  if (copy) {
    navigator.clipboard?.writeText(copy.dataset.copy).then(
      () => deps.notify("Copied"),
      () => deps.fail("Could not copy: select the command and copy it"),
    );
    return;
  }
  if (t.closest("[data-gs-dismiss]")) {
    markDone();
    render();
  }
}

// initStart wires the card. deps.notify and deps.fail show messages.
export function initStart(d) {
  deps = d;
  $("getstarted").addEventListener("click", onClick);
  setInterval(() => {
    if (!document.hidden && gs.data && !$("getstarted").hidden && !gs.work) loadStart().catch(() => {});
  }, POLL_MS);
}
