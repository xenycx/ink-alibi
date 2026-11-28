// Cosmetic rendering helpers shared by tiles, cards and the shop preview. Items are rendered by
// id: papers / frames / tips / FX are CSS keyed on data-* attributes (styles/cosmetics.css),
// stickers and badges are small inline glyphs. Unknown ids fall back to the defaults.
import type { Cos, PlayerView } from "../net/types";
import { h } from "./dom";
import { t, hasKey, formatNum, type Key } from "../i18n";

/** Display name of an item ("item.<id>"), falling back to its id. */
export function itemName(id: string): string {
  const k = `item.${id}`;
  return hasKey(k) ? t(k as Key) : id;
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
  const lvl = p?.cos?.level;
  if (!lvl || lvl < 2) return null;
  const el = h("span", { class: "lvl-chip", text: t("eco.lvShort", { n: formatNum(lvl) }), title: t("eco.level", { n: formatNum(lvl) }) });
  if (p?.cos?.badge) el.dataset.badge = p.cos.badge;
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
