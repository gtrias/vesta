// The Host switcher: the Fleet's Hosts in the top bar, the URL that says which one is on screen, and the panel shown
// for a peer that cannot be shown. app.js owns the switching itself. The exported helpers at the top are pure, for
// jstest.
import { ago, clock, esc } from "./format.js";
import { SORT_KEYS, chipOf } from "./models.js";

const $ = (id) => document.getElementById(id);
const TONES = { ok: "ok", connecting: "info", unreachable: "bad", outdated: "warn", refused: "bad" };
const ICON_CHEVRON = `<svg class="ico" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 4 4 4-4 4"/></svg>`;

// parseHash reads the page's hash: #host=<name>&view=models|pools|roles|exams&model=<id>&sort=<by>&pool=<name>, the older
// #models and #profiles, and #code= (pairing). model, sort and pool are "" when absent or, for sort, not one of SORT_KEYS.
export function parseHash(hash) {
  const s = (hash || "").replace(/^#/, "");
  if (s === "models" || s === "profiles") return { host: "", view: "models", code: "", model: "", sort: "", pool: "" };
  const q = new URLSearchParams(s);
  const view = q.get("view");
  const sort = q.get("sort");
  return {
    host: q.get("host") || "",
    view: view === "models" || view === "pools" || view === "roles" || view === "exams" ? view : "telemetry",
    code: q.get("code") || "",
    model: q.get("model") || "",
    sort: SORT_KEYS.includes(sort) ? sort : "",
    pool: q.get("pool") || "",
  };
}

// buildHash writes the hash for a peer on screen ("" for this Host), a view and, on the Models view, its selected
// model and sort, on the Pools view the Pool in focus ({model, sort, pool}; each left out when empty).
export function buildHash(host, view, nav = {}) {
  const q = new URLSearchParams();
  if (host) q.set("host", host);
  if (view === "models" || view === "pools" || view === "roles" || view === "exams") q.set("view", view);
  if (view === "models") {
    if (nav.model) q.set("model", nav.model);
    if (nav.sort) q.set("sort", nav.sort);
  }
  if (view === "pools" && nav.pool) q.set("pool", nav.pool);
  const s = q.toString();
  return s ? `#${s}` : "";
}

const VIEW_NAMES = { telemetry: "Telemetry", models: "Models", pools: "Pools", roles: "Roles", exams: "Exams" };

// titleOf is the page title: the view, then the Host on screen ("Models · alpaca · vesta"). name is "" before the
// Host is known and FLEET for the Fleet.
export function titleOf(view, name) {
  const host = name === FLEET ? "Fleet" : name;
  return [VIEW_NAMES[view] || VIEW_NAMES.telemetry, host, "vesta"].filter(Boolean).join(" · ");
}

// pageHead is the heading over a view: its name and a kicker naming the Host on screen ("alpaca · This host", "Fleet", a
// peer's name). name is "" before the Host is known and FLEET for the Fleet; self is the Host serving the page.
export function pageHead(view, name, self) {
  const title = VIEW_NAMES[view] || VIEW_NAMES.telemetry;
  if (name === FLEET) return { kicker: "Fleet", title };
  const host = name || self || "";
  return { kicker: host && (!name || name === self) ? `${host} · This host` : host, title };
}

// statusText is a Host's status in words, so the dot's colour is never the only signal. on is the Host on screen, self
// the one serving the page.
export function statusText(h, on, self, connecting) {
  if (h.fleet) return h.label;
  if (connecting) return "Connecting…";
  switch (h.status) {
    case "unreachable":
      return "No answer";
    case "outdated":
      return "Older vesta";
    case "refused":
      return "Key refused";
  }
  if (h.self) return "This Host";
  return h.name === on ? `via ${self}` : "Online";
}

// toneOf is the status dot's tone.
export function toneOf(h, connecting) {
  if (h.fleet) return h.status === "ok" ? TONES.ok : TONES.outdated;
  return connecting ? TONES.connecting : TONES[h.status] || "";
}

function chip(h) {
  return h.cards?.length ? `<span class="chip" title="${esc(h.cards[0])}">${esc(chipOf(h.cards[0]))}</span>` : "";
}

// FLEET is the switcher's name for all Hosts at once (#host=fleet); no Host may have it.
export const FLEET = "fleet";

// fleetEntry is the switcher's first entry for hosts: how many Hosts there are, or how many answer.
export function fleetEntry(hosts) {
  const ok = hosts.filter((h) => h.status === "ok").length;
  const label = ok === hosts.length ? `${hosts.length} Hosts` : `${ok} of ${hosts.length} answering`;
  return { name: FLEET, fleet: true, status: ok === hosts.length ? "ok" : "partial", label };
}

// unknownHostNote is the toast for a #host= link that names no Host of this Fleet. "fleet" is only unknown while the
// Fleet is this Host alone.
export function unknownHostNote(wanted, self) {
  const shown = self || "this Host";
  return wanted === FLEET ? `No other Hosts yet; showing ${shown}` : `${wanted} is not in this Fleet; showing ${shown}`;
}

// hostNote is the quiet line under the top bar, as HTML, or "": a Fleet of one says how to add a Host; Models, Roles and
// Exams under Fleet say they work from this Host (they have no all-Hosts form). host is the Host on screen, view the view.
export function hostNote(hosts, host, view, self) {
  if (hosts.length === 1) return `Only this Host. <code class="mono">vesta host add NAME</code> adds another.`;
  if (host === FLEET && (view === "models" || view === "roles" || view === "exams")) {
    return `Models, Roles and Exams work from ${esc(self || "this Host")} here: Start, Stop and Add act on it. Pick a Host above to act on another.`;
  }
  return "";
}

// renderHostNote shows html (from hostNote) in the line under the top bar.
export function renderHostNote(html) {
  $("hostnote").innerHTML = html;
  $("hostnote").hidden = !html;
}

// COMPACT_FROM is the Fleet size from which the switcher is one button opening a list at every width, as it is on a
// phone.
const COMPACT_FROM = 4;
const phone = typeof matchMedia === "function" ? matchMedia("(max-width: 560px)") : null;

// renderSwitcher draws the switcher for hosts (from GET /hosts). on is the Host on screen, connecting the one being
// loaded. A Fleet of one shows none.
export function renderSwitcher(hosts, on, connecting) {
  const box = $("hostsw");
  box.hidden = hosts.length < 2;
  if (box.hidden) return;
  box.classList.toggle("compact", hosts.length >= COMPACT_FROM || Boolean(phone?.matches));
  const self = hosts.find((h) => h.self)?.name || "";
  const focused = document.activeElement?.dataset?.host;
  const entries = [fleetEntry(hosts), ...hosts];
  $("hostlist").innerHTML = entries
    .map((h) => {
      const busy = h.name === connecting;
      const own = h.status === "outdated" && h.ui
        ? `<a class="hown" href="${esc(h.ui)}" target="_blank" rel="noopener">Open its own UI <span aria-hidden="true">↗</span></a>`
        : "";
      const shown = h.fleet ? "Fleet" : h.name;
      return `<div class="hentry${h.fleet ? " hfleet" : ""}${h.name === on ? " on" : ""}"><button type="button" class="hopt" data-host="${esc(h.name)}" aria-pressed="${h.name === on}"><span class="hname"><i class="dot ${toneOf(h, busy)}"></i>${esc(shown)}</span><span class="hsub">${chip(h)}${esc(statusText(h, on, self, busy))}</span></button>${own}</div>`;
    })
    .join("");
  if (focused) document.querySelector(`.hopt[data-host="${CSS.escape(focused)}"]`)?.focus();
  const cur = entries.find((h) => h.name === on) || hosts[0];
  const busy = cur.name === connecting;
  $("hostbtn").innerHTML = `<i class="dot ${toneOf(cur, busy)}"></i><b>${esc(cur.fleet ? "Fleet" : cur.name)}</b>${chip(cur)}<span class="via">${esc(statusText(cur, on, self, busy))}</span>${ICON_CHEVRON}<span class="sr">Change Host</span>`;
}

// openList opens or closes the phone's list of Hosts.
export function openList(open) {
  $("hostsw").classList.toggle("open", open);
  $("hostbtn").setAttribute("aria-expanded", String(open));
}

// agoText says when a peer last answered, relative to now.
export function agoText(at, now) {
  if (!at) return "It has not answered since vesta started on this Host.";
  const t = new Date(at);
  return `It last answered at ${clock(t)}, ${ago(t.getTime(), now)}. Models on it may still be running.`;
}

// messageHTML is the panel for a peer that cannot be shown: why, and what to do.
export function messageHTML(h, self, code, now) {
  const back = `<button type="button" class="btn" data-host="${esc(self)}">Back to ${esc(self)}</button>`;
  if (code === "outdated") {
    const own = h?.ui ? `<a class="btn primary" href="${esc(h.ui)}" target="_blank" rel="noopener">Open its own UI <span aria-hidden="true">↗</span></a>` : "";
    return `<div><h2 tabindex="-1">${esc(h.name)} runs an older vesta</h2><p>${esc(self)} cannot show it here yet. Update vesta on ${esc(h.name)}, then pick it again. Until then, use its own UI.</p><div class="hostmsg-acts">${back}${own}</div></div>`;
  }
  if (code === "refused") {
    return `<div><h2 tabindex="-1">${esc(h.name)} refused ${esc(self)}'s key</h2><p>Run <code>vesta host add</code> for ${esc(h.name)} again on ${esc(self)}, then pick it again.</p><div class="hostmsg-acts">${back}<button type="button" class="btn primary" data-retry>Retry</button></div></div>`;
  }
  const where = h?.url ? `<p class="fine">${esc(self)} asks it at ${esc(h.url.replace(/^https?:\/\//, ""))}.</p>` : "";
  return `<div><h2 tabindex="-1">${esc(h.name)} did not answer</h2><p>${esc(agoText(h?.last_seen, now))}</p>${where}<div class="hostmsg-acts">${back}<button type="button" class="btn primary" data-retry>Retry</button></div></div>`;
}
