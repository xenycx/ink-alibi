// Cosmetic rendering helpers shared by tiles, cards and the shop preview. Items are rendered by
// id: papers / frames / tips / FX are CSS keyed on data-* attributes (styles/cosmetics.css),
// stickers and badges are small inline glyphs. Unknown ids fall back to the defaults.
import type { Cos, PlayerView } from "../net/types";
import { h, setVar } from "./dom";
import { t, hasKey, formatNum, type Key } from "../i18n";
import { economy } from "../net/profile";

const CUSTOM_RE = /^custom\.([0-9a-f]{16})$/;

/** Artwork URL of an admin-made item ("custom.<hex>"), or undefined for built-in items. */
export function customArt(id: string | undefined): string | undefined {
  const m = id ? CUSTOM_RE.exec(id) : null;
  return m ? `/api/shop/img/${m[1]}` : undefined;
}

/** Display name of an item ("item.<id>", or a custom item's own name), falling back to its id. */
export function itemName(id: string): string {
  const k = `item.${id}`;
  if (hasKey(k)) return t(k as Key);
  return economy.item(id)?.name ?? (customArt(id) ? t("shop.customItem") : id);
}

/** Paper cosmetic on a canvas/thumb element (custom papers carry their picture). */
export function applyPaper(el: HTMLElement, id: string | undefined): void {
  if (!id) {
    delete el.dataset.paper;
    el.style.removeProperty("--paper-art");
    return;
  }
  el.dataset.paper = id;
  const art = customArt(id);
  if (art) setVar(el, "--paper-art", `url("${art}")`);
  else el.style.removeProperty("--paper-art");
}

/** Sticker glyphs (emoji keep the bundle tiny and read at any size). */
export const STICKERS: Readonly<Record<string, string>> = Object.freeze({
  sus: "🤨", chef: "🤌", huh: "❓", sweat: "😅",
  masterpiece: "🖼️", abstract: "🌀", fridge: "🧲", redraw: "✏️",
  gasp: "😱", detective: "🕵️", popcorn: "🍿", liar: "🤥",
  crown: "👑", gavel: "🔨", trophy: "🏆", mic: "🎤",
});

/** Pen tip glyphs. */
const TIPS: Readonly<Record<string, string>> = Object.freeze({
  "pen.brush": "🖌️", "pen.fountain": "✒️", "pen.pixel": "▪", "pen.spray": "💨", "pen.quill": "🪶", "pen.wand": "🪄",
});

/** Sets the frame cosmetic on a tile/card root. */
export function setFrame(el: HTMLElement, cos: Cos | undefined): void {
  if (cos?.frame) el.dataset.frame = cos.frame;
  else delete el.dataset.frame;
}

/** A pen-tip element for other players' live boards, or null for the plain pencil. */
export function tipEl(cos: Cos | undefined): HTMLElement | null {
  const id = cos?.pen;
  if (!id) return null;
  const el = h("span", { class: "pen-tip", "aria-hidden": "true", "data-pen": id, text: TIPS[id] ?? "✎" });
  el.hidden = true;
  return el;
}

/** Level + badge chip after a name ("Lv 12" with the badge style). */
export function levelChip(p: PlayerView | undefined): HTMLElement | null {
  const lvl = p?.cos?.level ?? 1;
  const art = customArt(p?.cos?.badge);
  if (lvl < 2 && !art) return null; // a bought custom badge shows from level 1
  const el = h("span", { class: "lvl-chip", text: t("eco.lvShort", { n: formatNum(lvl) }), title: t("eco.level", { n: formatNum(lvl) }) });
  if (p?.cos?.badge) el.dataset.badge = p.cos.badge;
  if (art) el.prepend(h("img", { class: "lvl-art", src: art, alt: "", decoding: "async", draggable: false }));
  return el;
}

/** Room theme on the shell root. */
export function applyTheme(root: HTMLElement, theme: string | undefined): void {
  if (theme) root.dataset.theme = theme;
  else delete root.dataset.theme;
}

/** Elimination effect id for a player (default fade). */
export function fxOf(p: PlayerView | undefined): string {
  return p?.cos?.fx ?? "fx.fade";
}

/** Plays an elimination effect on an element (restartable; CSS: [data-fx].fx-run). */
export function playFx(el: HTMLElement, fx: string): void {
  el.classList.remove("fx-run");
  el.dataset.fx = fx;
  void el.offsetWidth; // restart the animation
  el.classList.add("fx-run");
}
