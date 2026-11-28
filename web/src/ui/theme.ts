// Colour theme: Auto (follows prefers-color-scheme) / Light / Dark, saved in localStorage
// "inkalibi.theme". public/theme.js applies the saved choice before first paint; this module keeps
// it live (menu changes, OS changes while on Auto) and keeps <meta name=theme-color> in step.

export type ThemePref = "auto" | "light" | "dark";

const KEY = "inkalibi.theme";
const MQ = matchMedia("(prefers-color-scheme: dark)");
const subs = new Set<() => void>();
let night = false;

function read(): ThemePref {
  try {
    const v = localStorage.getItem(KEY);
    if (v === "light" || v === "dark") return v;
  } catch {
    /* storage blocked */
  }
  return "auto";
}

let pref: ThemePref = read();

export function themePref(): ThemePref {
  return pref;
}

export function isDark(): boolean {
  return pref === "dark" || (pref === "auto" && MQ.matches);
}

function apply(): void {
  const root = document.documentElement;
  root.classList.toggle("theme-dark", isDark());
  root.dataset.themePref = pref;
  paintMeta();
  subs.forEach((f) => f());
}

function paintMeta(): void {
  const meta = document.querySelector('meta[name="theme-color"]');
  if (!meta) return;
  const color = night ? (isDark() ? "#0f0d22" : "#1c1840") : isDark() ? "#17152d" : "#e9e7fb";
  meta.setAttribute("content", color);
}

export function setThemePref(p: ThemePref): void {
  pref = p;
  try {
    if (p === "auto") localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, p);
  } catch {
    /* ignore */
  }
  apply();
}

/** Night phase darkens the browser chrome too. */
export function setNightChrome(on: boolean): void {
  if (on === night) return;
  night = on;
  paintMeta();
}

export function onThemeChange(fn: () => void): () => void {
  subs.add(fn);
  return () => subs.delete(fn);
}

MQ.addEventListener("change", () => {
  if (pref === "auto") apply();
});
apply();
