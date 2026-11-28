// Admin-controlled presentation: avatar style, animation level, sound pack.
// Fetched once from GET /api/look on page load and replaced by every `look` socket message.
// Any failure (old server, 404, offline) keeps the defaults.
import type { LookView } from "../net/types";
import { DEFAULT_AVATAR_STYLE, isAvatarStyle, setAnimationLevel, setAvatarStyle } from "../avatars";
import { sound } from "../audio";

export const DEFAULT_LOOK: LookView = {
  avatarStyle: DEFAULT_AVATAR_STYLE,
  animation: "subtle",
  sounds: { pack: "builtin", version: 0, files: {} },
};

let current: LookView = DEFAULT_LOOK;

export function look(): LookView {
  return current;
}

export function applyLook(l: Partial<LookView> | null | undefined): void {
  if (!l || typeof l !== "object") return;
  const next: LookView = {
    avatarStyle: isAvatarStyle(l.avatarStyle) ? l.avatarStyle : current.avatarStyle,
    animation: l.animation === "off" || l.animation === "subtle" || l.animation === "lively" ? l.animation : current.animation,
    sounds: l.sounds && typeof l.sounds === "object" ? { pack: String(l.sounds.pack ?? "builtin"), version: Number(l.sounds.version ?? 0), files: l.sounds.files ?? {} } : current.sounds,
  };
  current = next;
  setAvatarStyle(next.avatarStyle);
  setAnimationLevel(next.animation);
  try {
    sound.setLook(next.sounds);
  } catch (err) {
    console.warn("sound.setLook failed", err);
  }
}

export async function fetchLook(): Promise<void> {
  try {
    const res = await fetch("/api/look", { cache: "no-cache", credentials: "same-origin" });
    if (!res.ok) return;
    const type = res.headers.get("content-type") ?? "";
    if (!type.includes("json")) return; // SPA fallback served index.html: old server
    applyLook((await res.json()) as Partial<LookView>);
  } catch {
    /* keep defaults */
  }
}

/** Defaults first (so the sound engine has a pack), then the server's choice. */
export function initLook(): void {
  setAnimationLevel(current.animation);
  try {
    sound.setLook(current.sounds);
  } catch {
    /* ignore */
  }
  void fetchLook();
}
