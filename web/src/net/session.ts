// sessionStorage helpers for the resumable player session.
// Every access is guarded: Safari private mode and sandboxed iframes can throw on storage access.

export interface SavedSession { code: string; token: string; name: string }

const KEY = "inkalibi.session";

export function loadSession(): SavedSession | null {
  try {
    const raw = window.sessionStorage.getItem(KEY);
    if (!raw) return null;
    const v: unknown = JSON.parse(raw);
    if (typeof v !== "object" || v === null) return null;
    const o = v as Record<string, unknown>;
    if (typeof o["code"] !== "string" || typeof o["token"] !== "string") return null;
    return { code: o["code"], token: o["token"], name: typeof o["name"] === "string" ? o["name"] : "" };
  } catch {
    return null;
  }
}

export function saveSession(s: SavedSession): void {
  try {
    window.sessionStorage.setItem(KEY, JSON.stringify({ code: s.code, token: s.token, name: s.name }));
  } catch {
    /* storage unavailable: session simply won't survive a reload */
  }
}

export function clearSession(): void {
  try {
    window.sessionStorage.removeItem(KEY);
  } catch {
    /* ignore */
  }
}
