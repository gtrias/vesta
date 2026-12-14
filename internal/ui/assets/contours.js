// The topographic contour lines behind the page (marching squares over a fixed height field), drawn once as SVG into
// #topo. Pure and deterministic: contourSVG() is the same string every time, so it is tested without a DOM.
const W = 1600;
const H = 1000;
const STEP = 16;
const LEVELS = 26;
const HILLS = [[260, 220, 250, 1], [880, 120, 300, 0.8], [1320, 600, 360, 1.1], [560, 760, 280, 0.9], [1520, 140, 190, 0.6], [60, 860, 240, 0.75], [1050, 1000, 240, 0.6], [760, 420, 160, 0.35]];
// Case index (corner bits: top-left 8, top-right 4, bottom-right 2, bottom-left 1) to the cell edges the line joins:
// 0 top, 1 right, 2 bottom, 3 left.
const SEGMENTS = { 1: [[3, 2]], 2: [[2, 1]], 3: [[3, 1]], 4: [[0, 1]], 5: [[3, 0], [2, 1]], 6: [[0, 2]], 7: [[3, 0]], 8: [[3, 0]], 9: [[0, 2]], 10: [[0, 1], [3, 2]], 11: [[0, 1]], 12: [[3, 1]], 13: [[2, 1]], 14: [[3, 2]] };

function height(x, y) {
  let v = 0;
  for (const [cx, cy, r, a] of HILLS) v += a * Math.exp(-((x - cx) ** 2 + (y - cy) ** 2) / (2 * r * r));
  return v + 0.1 * Math.sin(x / 150 + y / 270) + 0.07 * Math.cos(y / 115 - x / 330);
}

// contourSVG is the <svg> markup: LEVELS - 1 paths, every fifth one a heavier index line (class "lv ix").
export function contourSVG() {
  const nx = W / STEP + 1;
  const ny = Math.ceil(H / STEP) + 1;
  const g = new Float32Array(nx * ny);
  let lo = Infinity;
  let hi = -Infinity;
  for (let j = 0; j < ny; j++) {
    for (let i = 0; i < nx; i++) {
      const v = height(i * STEP, j * STEP);
      g[j * nx + i] = v;
      if (v < lo) lo = v;
      if (v > hi) hi = v;
    }
  }
  let paths = "";
  for (let k = 1; k < LEVELS; k++) {
    const level = lo + ((hi - lo) * k) / LEVELS;
    let d = "";
    for (let j = 0; j < ny - 1; j++) {
      for (let i = 0; i < nx - 1; i++) {
        const a = g[j * nx + i];
        const b = g[j * nx + i + 1];
        const c = g[(j + 1) * nx + i + 1];
        const e = g[(j + 1) * nx + i];
        const segs = SEGMENTS[(a > level ? 8 : 0) | (b > level ? 4 : 0) | (c > level ? 2 : 0) | (e > level ? 1 : 0)];
        if (!segs) continue;
        const x0 = i * STEP;
        const y0 = j * STEP;
        const at = (edge) => {
          if (edge === 0) return [x0 + (STEP * (level - a)) / (b - a), y0];
          if (edge === 1) return [x0 + STEP, y0 + (STEP * (level - b)) / (c - b)];
          if (edge === 2) return [x0 + (STEP * (level - e)) / (c - e), y0 + STEP];
          return [x0, y0 + (STEP * (level - a)) / (e - a)];
        };
        for (const [from, to] of segs) {
          const p = at(from);
          const q = at(to);
          d += `M${p[0].toFixed(1)} ${p[1].toFixed(1)}L${q[0].toFixed(1)} ${q[1].toFixed(1)}`;
        }
      }
    }
    paths += `<path class="lv${k % 5 === 0 ? " ix" : ""}" d="${d}"/>`;
  }
  return `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="xMidYMid slice" focusable="false">${paths}</svg>`;
}

// initContours draws the lines into #topo.
export function initContours() {
  const el = document.getElementById("topo");
  if (el) el.innerHTML = contourSVG();
}
