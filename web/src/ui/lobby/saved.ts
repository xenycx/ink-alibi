// The host's last lobby settings (mode, toggles, timers, word list…), saved in
// localStorage "inkalibi.settings" whenever the host changes them and sent with
// hello create, so a new room starts the way the last one was set up.
import type { Settings } from "../../net/types";

const KEY = "inkalibi.settings";

export function saveHostSettings(s: Settings): void {
  try {
    localStorage.setItem(KEY, JSON.stringify(s));
  } catch {
    /* storage full or blocked: settings just won't carry over */
  }
}

export function savedHostSettings(): Settings | undefined {
  try {
    const raw = localStorage.getItem(KEY);
    if (!raw) return undefined;
    const v = JSON.parse(raw) as unknown;
    return v && typeof v === "object" && !Array.isArray(v) ? (v as Settings) : undefined;
  } catch {
    return undefined;
  }
}
