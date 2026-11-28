// How the chat shows, saved in localStorage "inkalibi.chat":
//   open — docked as a column on wide screens (a sheet behind the header button on phones)
//   min  — minimised: only the header button (with unread badge) until opened
//   off  — turned off: no button, no badge; turn it back on from the menu
export type ChatMode = "open" | "min" | "off";

const KEY = "inkalibi.chat";
const subs = new Set<(m: ChatMode) => void>();

export function chatMode(): ChatMode {
  try {
    const v = localStorage.getItem(KEY);
    return v === "min" || v === "off" ? v : "open";
  } catch {
    return "open";
  }
}

export function setChatMode(m: ChatMode): void {
  try {
    if (m === "open") localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, m);
  } catch {
    /* not saved: applies to this visit */
  }
  subs.forEach((f) => f(m));
}

export function onChatMode(fn: (m: ChatMode) => void): () => void {
  subs.add(fn);
  return () => subs.delete(fn);
}
