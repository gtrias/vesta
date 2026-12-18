// How a Host's card memory is called and drawn. A dedicated card is "VRAM". On a Mac the GPU and the CPU share one
// pool: the Host says "GPU memory" (GET /status memory), its limit is what the GPU may take of the RAM, and the rest of
// the RAM is "not GPU-addressable". Storage and wire names stay vram_*; only the words change.
import { esc, gib } from "./format.js";

export const DEDICATED = Object.freeze({ kind: "dedicated", label: "VRAM", limit: 0, ram: 0 });

// memoryOf is the memory of a /status reply; a Host too old to say is dedicated.
export function memoryOf(reply) {
  const m = reply?.memory;
  if (!m || !m.label) return DEDICATED;
  return { kind: m.kind, label: m.label, limit: m.limit || 0, ram: m.ram || 0 };
}

export const isUnified = (mem) => mem.kind === "unified";
// isNone says the Host has no GPU (no card, or only CPU cards): it has no memory to meter.
export const isNone = (mem) => mem.kind === "none";

let current = DEDICATED;
// hostMemory is the memory of the Host on screen (the Host view; the Fleet view reads each Host's own).
export const hostMemory = () => current;
export function setHostMemory(mem) {
  current = mem;
}

// NOT_ADDRESSABLE is the name of the hatched remainder of a unified meter.
export const NOT_ADDRESSABLE = "not GPU-addressable (macOS limit)";

// lockedTip is its tooltip: the limit, and once the sysctl that raises it (vesta never runs it).
export function lockedTip(mem) {
  return `macOS lets the GPU take ${gib(mem.limit)} GiB of the ${gib(mem.ram)} GiB of RAM. ` +
    "sudo sysctl iogpu.wired_limit_mb=N raises the limit until the next reboot.";
}

// barParts splits a sample into what a Host's bar draws, as percentages of the whole bar. The bar is the limit on a
// dedicated Host and the RAM on a unified one, where the limit ends short of it and the rest is locked.
// Returns null when the total is unknown.
export function barParts(sample, mem = DEDICATED) {
  const total = sample?.vram_total || 0;
  if (!total) return null;
  const used = Math.min(sample.vram_used || 0, total);
  // On a shared card (a Group) every holder is a model of this Host; the others are what no Deployment holds.
  const held = sample.holdings ? Object.values(sample.holdings).reduce((a, b) => a + b, 0) : sample.deployment_vram || 0;
  const model = Math.min(held, used);
  const other = used - model;
  const whole = isUnified(mem) && mem.ram > total ? mem.ram : total;
  return {
    total,
    used,
    model,
    other,
    free: total - used,
    locked: whole - total,
    modelPct: (model / whole) * 100,
    otherPct: (other / whole) * 100,
    lockedPct: ((whole - total) / whole) * 100,
  };
}

// barHTML is the bar of a Host card: its Deployments, other processes and, on a unified Host, the locked remainder.
export function barHTML(parts, mem, name) {
  const locked = parts.lockedPct > 0
    ? `<span class="seg-locked" style="width:${parts.lockedPct}%" title="${esc(lockedTip(mem))}"></span>`
    : "";
  return `<div class="bar" role="img" aria-label="${esc(mem.label)} on ${name}"><span class="seg-model" style="width:${parts.modelPct}%"></span><span class="seg-other" style="width:${parts.otherPct}%"></span>${locked}</div>`;
}
