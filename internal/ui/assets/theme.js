// The theme: Auto follows the OS (prefers-color-scheme), Dark and Light are the user's pick, kept in localStorage. The
// page always carries the theme it shows as data-theme="dark" or "light" on <html>, which style.css and the charts
// read. The inline script in index.html's head does the same first step (read the pick, set data-theme) before the
// first paint; keep the key and the values in step with it.

export const THEME_KEY = "vesta.theme";
export const CHOICES = ["auto", "dark", "light"];

// choiceOf is the pick a stored value names; anything else is Auto.
export function choiceOf(stored) {
  return stored === "dark" || stored === "light" ? stored : "auto";
}

// resolve is the theme a pick shows: Auto takes the OS's.
export function resolve(choice, osLight) {
  return choice === "light" || (choice === "auto" && osLight) ? "light" : "dark";
}

// loadChoice reads the pick from storage; a browser that refuses storage has Auto.
export function loadChoice(storage) {
  try {
    return choiceOf(storage.getItem(THEME_KEY));
  } catch {
    return "auto";
  }
}

// saveChoice keeps a pick; Auto is the absence of a key. A browser that refuses storage keeps the pick for this page only.
export function saveChoice(storage, choice) {
  try {
    if (choice === "auto") storage.removeItem(THEME_KEY);
    else storage.setItem(THEME_KEY, choice);
  } catch {
    // The pick still applies until the page closes.
  }
}

const $ = (id) => document.getElementById(id);
const NAMES = { auto: "Auto", dark: "Dark", light: "Light" };

// next is the pick one press of the theme button moves to: Auto, Dark, Light, and round again.
export function next(choice) {
  return CHOICES[(CHOICES.indexOf(choice) + 1) % CHOICES.length];
}

// initTheme wires the theme button in the rail's header and the OS's changes while Auto is picked. changed() runs after
// every change of the shown theme, so what was drawn with the old colours (the charts) is drawn again.
export function initTheme({ changed }) {
  const os = matchMedia("(prefers-color-scheme: light)");
  let choice = loadChoice(localStorage);
  let shown = document.documentElement.dataset.theme;

  const paint = () => {
    const b = $("theme-btn");
    b.dataset.choice = choice;
    b.title = `Theme: ${NAMES[choice]}. Press for ${NAMES[next(choice)]}.`;
    $("theme-label").textContent = `Theme: ${NAMES[choice]}`;
  };
  const apply = () => {
    const nextShown = resolve(choice, os.matches);
    paint();
    if (nextShown === shown) return;
    shown = nextShown;
    document.documentElement.dataset.theme = nextShown;
    changed();
  };

  $("theme-btn").addEventListener("click", () => {
    choice = next(choice);
    saveChoice(localStorage, choice);
    apply();
  });
  os.addEventListener("change", () => {
    if (choice === "auto") apply();
  });
  // Another tab picked one.
  window.addEventListener("storage", (event) => {
    if (event.key !== THEME_KEY && event.key !== null) return;
    choice = loadChoice(localStorage);
    apply();
  });
  apply();
}
