// Economy client: the anonymous profile credential (localStorage), the /api/ economy calls and a
// small observable store of "me" + the shop catalog so every screen sees the same wallet.
//
// The credential "<id>.<key>" is made on first use (POST /api/profile) and sent as
// "Authorization: Profile …" and in hello create/join. If the economy is unreachable the game
// still works: helloProfile() resolves to "" (play as a guest) after a short timeout.
import type { Item, MeProfile, ShopView, Slot, Wallet, WordDeck } from "./types";

const KEY = "inkalibi.profile";
const HELLO_WAIT_MS = 2500;
const RETURN_KEY = "inkalibi.discordReturn";

/** The room code the player left from to link Discord (read once). */
export function takeDiscordReturn(): string {
  try {
    const v = sessionStorage.getItem(RETURN_KEY) ?? "";
    sessionStorage.removeItem(RETURN_KEY);
    return v;
  } catch {
    return "";
  }
}

function load(): string {
  try {
    return window.localStorage.getItem(KEY) ?? "";
  } catch {
    return "";
  }
}

function store(cred: string): void {
  try {
    if (cred) window.localStorage.setItem(KEY, cred);
    else window.localStorage.removeItem(KEY);
  } catch {
    /* storage unavailable: a new guest profile per visit */
  }
}

export class ApiError extends Error {
  constructor(readonly code: string, readonly status: number) {
    super(code);
  }
}

async function call<T>(method: string, path: string, body?: unknown, auth = true, extra?: Record<string, string>): Promise<T> {
  const headers: Record<string, string> = { ...extra };
  if (auth) {
    const cred = await credential();
    if (!cred) throw new ApiError("unauthorized", 401);
    headers["Authorization"] = `Profile ${cred}`;
  }
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const init: RequestInit = { method, headers, credentials: "same-origin" };
  if (body !== undefined) init.body = JSON.stringify(body);
  const res = await fetch(path, init);
  let data: unknown = null;
  try {
    data = await res.json();
  } catch {
    /* empty */
  }
  if (!res.ok) {
    const code = data && typeof data === "object" && "error" in data ? String((data as { error: unknown }).error) : "internal";
    if (res.status === 401 && auth) forget(); // the profile was deleted or the key revoked
    throw new ApiError(code, res.status);
  }
  return data as T;
}

let creating: Promise<string> | null = null;

/** The profile credential, creating a profile on first use ("" when that is impossible). */
export function credential(): Promise<string> {
  const c = load();
  if (c) return Promise.resolve(c);
  if (!creating) {
    creating = call<{ credential: string }>("POST", "/api/profile", undefined, false)
      .then((r) => {
        store(r.credential);
        return r.credential;
      })
      .catch(() => "")
      .finally(() => {
        creating = null;
      });
  }
  return creating;
}

/** Credential for hello: never waits more than HELLO_WAIT_MS (then the player is a guest). */
export function helloProfile(): Promise<string> {
  return Promise.race([credential(), new Promise<string>((r) => setTimeout(() => r(""), HELLO_WAIT_MS))]);
}

function forget(): void {
  store("");
  state.me = null;
  emit();
}

// ---- observable store ----

interface State {
  me: MeProfile | null;
  shop: ShopView | null;
}
const state: State = { me: null, shop: null };
const subs = new Set<() => void>();
function emit(): void {
  subs.forEach((f) => f());
}

export const economy = {
  get me(): MeProfile | null {
    return state.me;
  },
  get shop(): ShopView | null {
    return state.shop;
  },
  /** Subscribe to me/shop changes; returns the unsubscribe function. */
  on(fn: () => void): () => void {
    subs.add(fn);
    return () => subs.delete(fn);
  },
  item(id: string | undefined): Item | undefined {
    return id ? state.shop?.items.find((i) => i.id === id) : undefined;
  },
  owns(id: string): boolean {
    return !!state.me?.owned.includes(id);
  },
  async refresh(): Promise<MeProfile | null> {
    // the shop view is public: load it even when the profile call fails (it also tells the
    // home screen whether Discord sign-in is offered)
    if (!state.shop) {
      void loadShop().then((shop) => {
        if (shop && !state.shop) {
          state.shop = shop;
          emit();
        }
      });
    }
    try {
      const [me, shop] = await Promise.all([call<MeProfile>("GET", "/api/me"), state.shop ? Promise.resolve(state.shop) : loadShop()]);
      state.me = me;
      state.shop = shop;
      if (shop && Date.now() >= shop.nextDay) state.shop = await loadShop();
      emit();
      return me;
    } catch {
      return null;
    }
  },
  /** Apply a wallet from a reward / purchase without a round trip. */
  setWallet(w: Wallet): void {
    if (!state.me) return;
    state.me = { ...state.me, ink: w.ink, nibs: w.nibs };
    emit();
  },
  async buy(item: string): Promise<void> {
    const r = await call<{ wallet: Wallet }>("POST", "/api/shop/buy", { item });
    this.setWallet(r.wallet);
    await this.refresh();
  },
  async sketchbook(): Promise<string> {
    const r = await call<{ item: string; wallet: Wallet }>("POST", "/api/shop/sketchbook");
    await this.refresh();
    return r.item;
  },
  async equip(item: string): Promise<void> {
    const it = this.item(item);
    if (state.me && it) {
      state.me = { ...state.me, equipped: { ...state.me.equipped, [it.slot as Slot]: item } };
      emit();
    }
    await call("POST", "/api/equip", { item });
  },
  async recoveryCode(): Promise<string> {
    return (await call<{ code: string }>("POST", "/api/profile/recovery")).code;
  },
  /** Sign this device into the profile of a recovery code. */
  async redeem(code: string): Promise<void> {
    const r = await call<{ credential: string }>("POST", "/api/profile/redeem", { code }, false);
    store(r.credential);
    await this.refresh();
  },
  async deleteProfile(): Promise<void> {
    await call("DELETE", "/api/profile");
    forget();
  },
  async discordStart(): Promise<void> {
    const r = await call<{ url: string }>("POST", "/api/auth/discord/start");
    try {
      // come back to the room link we left from (the callback returns to /?discord=1)
      const room = new URLSearchParams(location.search).get("room");
      if (room) sessionStorage.setItem(RETURN_KEY, room);
      else sessionStorage.removeItem(RETURN_KEY);
    } catch {
      /* ignore */
    }
    location.assign(r.url);
  },
  /** Show (or hide) the linked Discord picture in rooms. */
  async setUsePic(on: boolean): Promise<void> {
    if (state.me) {
      state.me = { ...state.me, usePic: on };
      emit();
    }
    try {
      await call("PUT", "/api/auth/discord/pic", { on });
    } finally {
      await this.refresh(); // on failure this puts the switch back
    }
  },
  async discordUnlink(): Promise<void> {
    await call("DELETE", "/api/auth/discord");
    await this.refresh();
  },
  /** After the Discord redirect: pick up the outcome (and a new credential when switched). */
  async discordClaim(): Promise<string> {
    try {
      const r = await call<{ outcome: string; credential: string }>("POST", "/api/profile/claim", undefined, false, { "X-Ink": "1" });
      if (r.credential) store(r.credential);
      await this.refresh();
      return r.outcome;
    } catch {
      return "failed";
    }
  },
  async decks(): Promise<{ decks: WordDeck[]; slots: number }> {
    return call("GET", "/api/decks");
  },
  async saveDeck(d: WordDeck): Promise<{ decks: WordDeck[]; slots: number }> {
    return call("PUT", "/api/decks", d);
  },
};

/** Level, XP into it and XP needed for the next (mirrors economy.LevelFor). */
export function levelFor(xp: number): [number, number, number] {
  let level = 1;
  while (level < 100) {
    const need = 100 + 25 * (level - 1);
    if (xp < need) return [level, xp, need];
    xp -= need;
    level++;
  }
  return [100, 0, 0];
}

async function loadShop(): Promise<ShopView | null> {
  try {
    return await call<ShopView>("GET", "/api/shop", undefined, false);
  } catch {
    return null;
  }
}
