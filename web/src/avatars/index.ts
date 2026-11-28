// Player avatars rendered client-side with DiceBear.
//
// seed + active style → SVG → data: URI → <img alt="">. Each style package (and @dicebear/core) is
// loaded with a dynamic import, so a client only downloads the style the admin picked. Results are
// cached per style+seed. Every bundled style's artwork is CC0 1.0 (checked in each package's
// LICENSE, "# Design" section); the package code is MIT. No external URLs are ever used.
//
// Public API (also used by the admin console for previews — keep it stable):
//   AVATAR_STYLE_INFO, avatarDataUri(style, seed), avatarEl(seed, size, playerId?),
//   setAvatarSeed(el, seed), setAvatarStyle(style), setAnimationLevel(level), avatarActivity(id, kind)
import { AVATAR_STYLES, type AnimationLevel, type AvatarStyle } from "../net/types";

export interface AvatarStyleInfo {
  id: AvatarStyle;
  name: string;
  license: string;
}

export const AVATAR_STYLE_INFO: readonly AvatarStyleInfo[] = [
  { id: "thumbs", name: "Thumbs (DiceBear)", license: "CC0 1.0" },
  { id: "lorelei", name: "Lorelei (Lisa Wischofsky)", license: "CC0 1.0" },
  { id: "notionists", name: "Notionists (Zoish)", license: "CC0 1.0" },
  { id: "open-peeps", name: "Open Peeps (Pablo Stanley)", license: "CC0 1.0" },
  { id: "pixel-art", name: "Pixel Art (DiceBear)", license: "CC0 1.0" },
];

export const DEFAULT_AVATAR_STYLE: AvatarStyle = "thumbs";

export type AvatarSize = "xs" | "s" | "m" | "l" | "xl";

/** Soft disc colours, same in light and dark (the faces are drawn for light grounds). */
const DISCS = ["ffd6e0", "d7e3ff", "d9f2e4", "fff0c7", "e8dcff", "ffe0cc"];

type StyleModule = { create: unknown; meta?: unknown; schema?: unknown };
type CoreModule = typeof import("@dicebear/core");

const STYLE_LOADERS: Record<AvatarStyle, () => Promise<StyleModule>> = {
  thumbs: () => import("@dicebear/thumbs") as Promise<StyleModule>,
  lorelei: () => import("@dicebear/lorelei") as Promise<StyleModule>,
  notionists: () => import("@dicebear/notionists") as Promise<StyleModule>,
  "open-peeps": () => import("@dicebear/open-peeps") as Promise<StyleModule>,
  "pixel-art": () => import("@dicebear/pixel-art") as Promise<StyleModule>,
};

let corePromise: Promise<CoreModule> | undefined;
const stylePromises = new Map<AvatarStyle, Promise<StyleModule>>();
const uriCache = new Map<string, Promise<string>>();
const CACHE_MAX = 800;

export function isAvatarStyle(s: unknown): s is AvatarStyle {
  return typeof s === "string" && (AVATAR_STYLES as readonly string[]).includes(s);
}

function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

/** Renders `seed` in `style` and resolves to a data:image/svg+xml URI. Cached. */
export function avatarDataUri(style: string, seed: string): Promise<string> {
  const st: AvatarStyle = isAvatarStyle(style) ? style : DEFAULT_AVATAR_STYLE;
  const key = `${st}|${seed}`;
  const hit = uriCache.get(key);
  if (hit) return hit;
  corePromise ??= import("@dicebear/core");
  let sp = stylePromises.get(st);
  if (!sp) {
    sp = STYLE_LOADERS[st]();
    stylePromises.set(st, sp);
  }
  const p = Promise.all([corePromise, sp]).then(([core, mod]) => {
    const avatar = core.createAvatar(mod as Parameters<CoreModule["createAvatar"]>[0], {
      seed,
      backgroundColor: DISCS,
      backgroundType: ["solid"],
    });
    return avatar.toDataUri();
  });
  p.catch(() => uriCache.delete(key));
  uriCache.set(key, p);
  if (uriCache.size > CACHE_MAX) {
    const first = uriCache.keys().next().value;
    if (first !== undefined) uriCache.delete(first);
  }
  return p;
}

// ---------- live elements ----------

let currentStyle: AvatarStyle = DEFAULT_AVATAR_STYLE;
let level: AnimationLevel = "subtle";
const live = new Set<HTMLElement>();

const PIC_RE = /^https:\/\/cdn\.discordapp\.com\/avatars\/\d{1,32}\/(?:a_)?[0-9a-f]{1,64}\.png\?size=128$/;

/** A Discord picture URL (the server's DiscordPicURL), drawn as-is instead of a DiceBear face. */
export function isPicUrl(s: string): boolean {
  return PIC_RE.test(s);
}

function paint(el: HTMLElement): void {
  const seed = el.dataset.seed ?? "";
  const style = currentStyle;
  el.dataset.style = style;
  const img = el.firstElementChild as HTMLImageElement | null;
  if (!img) return;
  if (isPicUrl(seed)) {
    el.classList.add("av--pic");
    img.referrerPolicy = "no-referrer";
    img.onload = () => el.dataset.seed === seed && el.classList.add("is-ready");
    img.onerror = () => {
      // picture gone (changed on Discord): fall back to a face from the URL
      if (el.dataset.seed !== seed) return;
      el.classList.remove("av--pic");
      avatarDataUri(style, seed).then((uri) => el.dataset.seed === seed && ((img.src = uri), el.classList.add("is-ready")), () => undefined);
    };
    if (img.getAttribute("src") !== seed) img.src = seed;
    else if (img.complete && img.naturalWidth) el.classList.add("is-ready");
    return;
  }
  el.classList.remove("av--pic");
  img.onload = img.onerror = null;
  avatarDataUri(style, seed).then(
    (uri) => {
      if (el.dataset.seed !== seed || el.dataset.style !== style) return;
      if (img.getAttribute("src") !== uri) img.src = uri;
      el.classList.add("is-ready");
    },
    () => el.classList.remove("is-ready"),
  );
}

function prune(): void {
  for (const el of live) if (!el.isConnected) live.delete(el);
}

/**
 * An avatar disc: a coloured placeholder at once, the DiceBear image when it is ready. Re-renders
 * itself when the active style changes. `playerId` lets avatarActivity() find it.
 */
export function avatarEl(seed: string, size: AvatarSize, playerId?: string): HTMLElement {
  const el = document.createElement("span");
  el.className = `av av--${size}`;
  el.setAttribute("aria-hidden", "true");
  if (playerId) el.dataset.pid = playerId;
  const img = document.createElement("img");
  img.alt = "";
  img.decoding = "async";
  img.draggable = false;
  el.appendChild(img);
  setAvatarSeed(el, seed);
  if (live.size > 600) prune();
  live.add(el);
  return el;
}

/** Point an existing avatar element at another seed (no-op when unchanged). */
export function setAvatarSeed(el: HTMLElement, seed: string): void {
  if (el.dataset.seed === seed && el.dataset.style === currentStyle) return;
  const h = hash(seed);
  el.dataset.seed = seed;
  el.dataset.c = String((h % DISCS.length) + 1);
  // desynchronise idle motion so a wall of 30 faces never bobs in unison
  el.style.setProperty("--av-delay", `${-((h >>> 8) % 3000)}ms`);
  el.classList.remove("is-ready");
  paint(el);
}

export function avatarStyle(): AvatarStyle {
  return currentStyle;
}

export function setAvatarStyle(style: string): void {
  if (!isAvatarStyle(style) || style === currentStyle) return;
  currentStyle = style;
  document.documentElement.dataset.avStyle = style;
  for (const el of live) paint(el);
  prune();
}

export function setAnimationLevel(l: AnimationLevel): void {
  level = l === "off" || l === "lively" ? l : "subtle";
  document.documentElement.dataset.anim = level;
}

export function animationLevel(): AnimationLevel {
  return level;
}

const REDUCED = matchMedia("(prefers-reduced-motion: reduce)");
const lastBounce = new Map<string, number>();

/**
 * One-shot reaction on every avatar of a player (lively level only, never with reduced motion):
 * "bounce" when they draw / chat / vote, "wobble" when they are voted out.
 */
export function avatarActivity(playerId: string, kind: "bounce" | "wobble"): void {
  if (level !== "lively" || REDUCED.matches || !playerId) return;
  const now = performance.now();
  if (kind === "bounce") {
    if (now - (lastBounce.get(playerId) ?? 0) < 1400) return;
    lastBounce.set(playerId, now);
  }
  const cls = kind === "bounce" ? "av-bounce" : "av-wobble";
  for (const el of document.querySelectorAll<HTMLElement>(`.av[data-pid="${CSS.escape(playerId)}"]`)) {
    el.classList.remove("av-bounce", "av-wobble");
    void el.offsetWidth; // restart the animation
    el.classList.add(cls);
    el.addEventListener("animationend", () => el.classList.remove(cls), { once: true });
  }
}

document.documentElement.dataset.avStyle = currentStyle;
document.documentElement.dataset.anim = level;
