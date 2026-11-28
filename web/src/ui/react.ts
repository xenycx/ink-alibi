// Sticker reactions (voting): a small tray per card to send one of my stickers, and floating
// stickers over a card when anyone reacts. The server checks ownership, phase and rate.
import { h } from "./dom";
import { icon } from "./icons";
import { t, type Key } from "../i18n";
import { economy } from "../net/profile";
import { STICKERS } from "./cosmetics";
import { prefersReducedMotion } from "./dom";
import { animationLevel } from "../avatars";

const BASIC = ["sus", "chef", "huh", "sweat"];
const MAX_FLOATS = 4;

/** Sticker ids I can send: the basic pack plus every pack I own. */
export function myStickers(): string[] {
  const out = [...BASIC];
  const me = economy.me;
  for (const it of economy.shop?.items ?? []) {
    if (it.slot === "stickers" && !it.free && me?.owned.includes(it.id)) out.push(...(it.stickers ?? []));
  }
  return out;
}

let seq = 0;

/** A react button with a popover tray; send(sticker) is called on pick. */
export function reactButton(name: string, send: (sticker: string) => void): HTMLElement {
  const id = `react-${++seq}`;
  const tray = h("div", { class: "react-tray", id, popover: "auto", role: "menu", "aria-label": t("react.label") });
  const btn = h("button", { class: "btn btn--icon react-btn", type: "button", "aria-label": `${t("react.label")}: ${name}`, popovertarget: id, title: t("react.label") }, icon("spark"));
  const fill = () => {
    tray.replaceChildren(
      ...myStickers().map((s) => {
        const b = h("button", { class: "react-pick", type: "button", role: "menuitem", "aria-label": t("react.send", { sticker: t(`sticker.${s}` as Key), name }), title: t(`sticker.${s}` as Key), text: STICKERS[s] ?? "?" });
        b.addEventListener("click", () => {
          send(s);
          tray.hidePopover?.();
        });
        return b;
      }),
    );
  };
  tray.addEventListener("beforetoggle", fill);
  fill();
  return h("span", { class: "react-wrap" }, btn, tray);
}

/** Floats a sticker over host (position: relative). */
export function floatSticker(host: HTMLElement, sticker: string): void {
  const glyph = STICKERS[sticker];
  if (!glyph) return;
  const floats = host.querySelectorAll(".react-float");
  if (floats.length >= MAX_FLOATS) floats[0]?.remove();
  const el = h("span", { class: "react-float", "aria-hidden": "true", text: glyph });
  el.style.setProperty("--x", `${15 + Math.random() * 70}%`);
  host.appendChild(el);
  const still = prefersReducedMotion() || animationLevel() === "off";
  setTimeout(() => el.remove(), still ? 1200 : 1900);
}
