// My avatar seed: saved in localStorage "inkalibi.avatar", sent in hello create/join and with
// {t:"avatar"} when shuffled in the lobby. Players without a seed are drawn from their id.
import type { PlayerView } from "../net/types";
import { avatarEl, isPicUrl, setAvatarSeed, type AvatarSize } from "../avatars";

const KEY = "inkalibi.avatar";
const SEED_RE = /^[A-Za-z0-9_-]{1,32}$/;
const ALPHABET = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";

export function randomSeed(): string {
  const bytes = new Uint8Array(8);
  crypto.getRandomValues(bytes);
  let s = "";
  for (const b of bytes) s += ALPHABET[b % ALPHABET.length];
  return s;
}

export function savedAvatar(): string | undefined {
  try {
    const v = localStorage.getItem(KEY);
    return v && SEED_RE.test(v) ? v : undefined;
  } catch {
    return undefined;
  }
}

export function saveAvatar(seed: string): void {
  try {
    localStorage.setItem(KEY, seed);
  } catch {
    /* ignore */
  }
}

/** The seed to draw a player with (a linked Discord picture URL wins over the face). */
export function seedOf(p: Pick<PlayerView, "id" | "avatar" | "pic"> | undefined, fallback = "?"): string {
  if (!p) return fallback;
  if (p.pic && isPicUrl(p.pic)) return p.pic;
  return p.avatar && SEED_RE.test(p.avatar) ? p.avatar : p.id;
}

export function playerAvatar(p: Pick<PlayerView, "id" | "avatar" | "pic"> | undefined, size: AvatarSize, fallbackSeed = "?"): HTMLElement {
  return avatarEl(seedOf(p, fallbackSeed), size, p?.id);
}

export function syncPlayerAvatar(el: HTMLElement, p: Pick<PlayerView, "id" | "avatar" | "pic" | "alive" | "spectator"> | undefined, opts: { dead?: boolean } = {}): void {
  setAvatarSeed(el, seedOf(p));
  if (p) el.dataset.pid = p.id;
  el.classList.toggle("is-dead", opts.dead ?? false);
}
