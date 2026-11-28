// Chat panel with channels (Everyone / Impostors / Ghosts), unread badges and rule-aware composer.
// Message text is rendered with textContent only.
// With the server's AI translation on, a message in the other language (by its letters) gets a
// small "Translate" action: the translation shows under the message and toggles back.
import type { ChatChannel, ChatMsg, Lang, RoomView } from "../net/types";
import { h, setText } from "./dom";
import { icon } from "./icons";
import { t, tn, formatNum, lang, type Key } from "../i18n";
import type { Ctx } from "./ctx";
import { playerAvatar } from "./myavatar";

const MAX_KEEP = 200;
const TRANSLATE_TIMEOUT_MS = 30_000;

/** Language of a message by its letters ("" when it has none of either script). */
function textLang(text: string): Lang | "" {
  let ka = 0;
  let latin = 0;
  for (const ch of text) {
    if (/[\u10A0-\u10FF\u1C90-\u1CBF\u2D00-\u2D2F]/.test(ch)) ka++;
    else if (/[A-Za-z\u00C0-\u024F]/.test(ch)) latin++;
  }
  if (!ka && !latin) return "";
  return ka > latin ? "ka" : "en";
}

interface Translation {
  text?: string;   // the translation, once it arrived
  showing: boolean;
  pending: boolean;
}
const ROUND_PHASES = new Set(["reveal", "drawing", "voting", "night", "guess"]);

export class ChatStore {
  readonly msgs: ChatMsg[] = [];
  private subs = new Set<(m: ChatMsg) => void>();
  add(m: ChatMsg): void {
    if (this.msgs.some((x) => x.id === m.id && x.channel === m.channel && x.from === m.from)) return;
    this.msgs.push(m);
    if (this.msgs.length > MAX_KEEP * 3) this.msgs.splice(0, this.msgs.length - MAX_KEEP * 3);
    this.subs.forEach((f) => f(m));
  }
  clear(): void {
    this.msgs.length = 0;
  }
  /** Drops the impostor and ghost channels (a new game: last game's roles must not show). */
  dropPrivate(): void {
    const keep = this.msgs.filter((m) => m.channel === "all");
    this.msgs.length = 0;
    this.msgs.push(...keep);
  }
  on(fn: (m: ChatMsg) => void): () => void {
    this.subs.add(fn);
    return () => this.subs.delete(fn);
  }
}

interface TabState {
  btn: HTMLButtonElement;
  badge: HTMLElement;
  unread: number;
}

export class ChatPanel {
  readonly el: HTMLElement;
  private list: HTMLOListElement;
  private empty: HTMLElement;
  private input: HTMLInputElement;
  private sendBtn: HTMLButtonElement;
  private note: HTMLElement;
  private counter: HTMLElement;
  private tabs: Record<ChatChannel, TabState>;
  private active: ChatChannel = "all";
  private off: () => void;
  private room: RoomView | undefined;
  private lastPreferred: ChatChannel | undefined;
  private visible = true;
  private canTranslate = false;
  private translations = new Map<number, Translation>();
  private trTimer: ReturnType<typeof setTimeout> | undefined;
  private offAI: (() => void)[] = [];
  /** called with total unread count whenever it changes */
  onUnread: (n: number) => void = () => undefined;
  onClose: () => void = () => undefined;
  private closeBtn!: HTMLButtonElement;

  /** Docked column: the ✕ minimises instead of closing a sheet. */
  setDocked(docked: boolean): void {
    const label = t(docked ? "chat.minimize" : "chat.close");
    this.closeBtn.setAttribute("aria-label", label);
    this.closeBtn.title = label;
  }

  constructor(private ctx: Ctx, private store: ChatStore) {
    const mkTab = (ch: ChatChannel, key: Key): TabState => {
      const badge = h("span", { class: "badge", hidden: true });
      const btn = h(
        "button",
        { class: `chat-tab chat-tab--${ch}`, type: "button", role: "tab", "aria-selected": "false", id: `chat-tab-${ch}` },
        h("span", { text: t(key) }),
        badge,
      );
      btn.addEventListener("click", () => this.select(ch));
      return { btn, badge, unread: 0 };
    };
    this.tabs = { all: mkTab("all", "chat.all"), imp: mkTab("imp", "chat.imp"), ghost: mkTab("ghost", "chat.ghost") };

    this.list = h("ol", { class: "chat-list", "aria-live": "polite", "aria-relevant": "additions" });
    this.empty = h("p", { class: "chat-empty", text: t("chat.empty") });
    this.input = h("input", {
      class: "field chat-input",
      type: "text",
      maxlength: 200,
      autocomplete: "off",
      enterkeyhint: "send",
      placeholder: t("chat.placeholder"),
      "aria-label": t("chat.placeholder"),
    });
    this.counter = h("span", { class: "chat-counter", "aria-hidden": "true" });
    this.sendBtn = h("button", { class: "btn btn--icon btn--accent", type: "submit", "aria-label": t("chat.send") }, icon("send"));
    this.note = h("p", { class: "chat-note", hidden: true });
    const form = h("form", { class: "chat-form" }, this.input, this.counter, this.sendBtn);
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      this.submit();
    });
    this.input.addEventListener("input", () => this.updateCounter());

    const closeBtn = h("button", { class: "btn btn--icon chat-x", type: "button", "aria-label": t("chat.close") }, icon("close"));
    closeBtn.addEventListener("click", () => this.onClose());
    this.closeBtn = closeBtn;

    this.el = h(
      "section",
      { class: "chat", "aria-labelledby": "chat-h" },
      h(
        "div",
        { class: "chat-head" },
        h("h2", { class: "chat-h", id: "chat-h", text: t("chat.title") }),
        h("div", { class: "chat-tabs", role: "tablist" }, this.tabs.all.btn, this.tabs.imp.btn, this.tabs.ghost.btn),
        closeBtn,
      ),
      h("div", { class: "chat-scroll", role: "tabpanel" }, this.empty, this.list),
      this.note,
      form,
    );
    this.off = store.on((m) => this.onMsg(m));
    this.offAI = [
      ctx.onTranslation((m) => {
        this.translations.set(m.id, { text: m.text, showing: true, pending: false });
        this.repaintMsg(m.id);
      }),
      ctx.onError(() => this.clearPending()), // the error itself is toasted by the app
    ];
    this.render();
  }

  /** Panel visible to the user (desktop column or open sheet). */
  setVisible(v: boolean): void {
    this.visible = v;
    if (v) this.markRead(this.active);
  }

  focusInput(): void {
    if (!this.input.disabled) this.input.focus();
  }

  update(room: RoomView): void {
    this.room = room;
    const can = !!room.ai.features?.translate;
    if (can !== this.canTranslate) {
      this.canTranslate = can;
      this.render();
    }
    const avail = this.available(room);
    for (const ch of ["all", "imp", "ghost"] as const) this.tabs[ch].btn.hidden = !avail.includes(ch);
    const pref = this.preferred(room);
    if (!avail.includes(this.active) || pref !== this.lastPreferred) this.select(pref);
    this.lastPreferred = pref;
    this.updateComposer();
  }

  private preferred(room: RoomView): ChatChannel {
    const alive = this.aliveMe(room);
    if (!alive && ROUND_PHASES.has(room.phase)) return "ghost";
    return "all";
  }

  private aliveMe(room: RoomView): boolean {
    const me = room.players.find((p) => p.id === room.me.id);
    return !!me && me.alive && !me.spectator;
  }

  private available(room: RoomView): ChatChannel[] {
    const out: ChatChannel[] = ["all"];
    const inGame = room.phase !== "lobby" && room.phase !== "gameover";
    const alive = this.aliveMe(room);
    const hasImp = this.store.msgs.some((m) => m.channel === "imp");
    const hasGhost = this.store.msgs.some((m) => m.channel === "ghost");
    if ((inGame && room.me.role === "impostor") || hasImp) out.push("imp");
    if ((inGame && !alive) || room.phase === "gameover" || hasGhost) out.push("ghost");
    return out;
  }

  /** Returns null when sending is allowed, else the explanation key. */
  private blockReason(room: RoomView, ch: ChatChannel): Key | null {
    const alive = this.aliveMe(room);
    const round = ROUND_PHASES.has(room.phase);
    const me = room.players.find((p) => p.id === room.me.id);
    if (ch === "all") {
      if (round && !alive) return me?.spectator ? "chat.off.spectator" : "chat.off.living";
      return null;
    }
    if (ch === "imp") {
      const inGame = room.phase !== "lobby" && room.phase !== "gameover";
      return inGame && alive && room.me.role === "impostor" ? null : "chat.off.imp";
    }
    // ghost: sent as "all" by a dead player / spectator during a round; the server re-routes it
    return round && !alive ? null : "chat.off.ghostIdle";
  }

  private updateComposer(): void {
    if (!this.room) return;
    const reason = this.blockReason(this.room, this.active);
    this.input.disabled = reason !== null;
    this.sendBtn.disabled = reason !== null;
    this.note.hidden = reason === null;
    if (reason) setText(this.note, t(reason));
    this.updateCounter();
  }

  private updateCounter(): void {
    const left = 200 - this.input.value.length;
    setText(this.counter, left <= 40 ? formatNum(left) : "");
  }

  private submit(): void {
    const text = this.input.value.trim();
    if (!text || !this.room) return;
    if (this.blockReason(this.room, this.active)) return;
    const channel = this.active === "imp" ? "imp" : "all";
    this.ctx.send({ t: "chat", text: text.slice(0, 200), channel });
    this.input.value = "";
    this.updateCounter();
  }

  private select(ch: ChatChannel): void {
    this.active = ch;
    for (const c of ["all", "imp", "ghost"] as const) {
      const on = c === ch;
      this.tabs[c].btn.setAttribute("aria-selected", String(on));
      this.tabs[c].btn.tabIndex = on ? 0 : -1;
    }
    this.el.dataset.channel = ch;
    this.render();
    if (this.visible) this.markRead(ch); // a hidden chat keeps its unread badge
    this.updateComposer();
  }

  private markRead(ch: ChatChannel): void {
    this.tabs[ch].unread = 0;
    this.renderBadges();
  }

  private onMsg(m: ChatMsg): void {
    if (this.room) {
      const avail = this.available(this.room);
      for (const c of ["all", "imp", "ghost"] as const) this.tabs[c].btn.hidden = !avail.includes(c);
    }
    if (m.channel === this.active) {
      this.appendMsg(m);
      this.empty.hidden = true;
      if (!this.visible && m.from !== this.room?.me.id) this.tabs[m.channel].unread++;
    } else if (m.from !== this.room?.me.id) {
      this.tabs[m.channel].unread++;
    }
    this.renderBadges();
  }

  private renderBadges(): void {
    let total = 0;
    for (const c of ["all", "imp", "ghost"] as const) {
      const st = this.tabs[c];
      total += st.unread;
      st.badge.hidden = st.unread === 0;
      setText(st.badge, st.unread > 99 ? "99+" : formatNum(st.unread));
      if (st.unread) st.badge.setAttribute("aria-label", tn("chat.unread", st.unread));
    }
    this.onUnread(total);
  }

  private render(): void {
    const msgs = this.store.msgs.filter((m) => m.channel === this.active).slice(-MAX_KEEP);
    this.list.replaceChildren(...msgs.map((m) => this.msgEl(m)));
    this.empty.hidden = msgs.length > 0;
    this.scrollDown(true);
  }

  private appendMsg(m: ChatMsg): void {
    const scroller = this.list.parentElement;
    const nearBottom = !scroller || scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 80;
    this.list.appendChild(this.msgEl(m));
    while (this.list.children.length > MAX_KEEP) this.list.firstElementChild?.remove();
    this.scrollDown(nearBottom);
  }

  private msgEl(m: ChatMsg): HTMLLIElement {
    const mine = m.from === this.room?.me.id;
    const time = new Date(m.ts).toLocaleTimeString(lang(), { hour: "2-digit", minute: "2-digit" });
    const li = h(
      "li",
      { class: `msg${mine ? " msg--mine" : ""}${m.from === "" ? " msg--system" : ""}` },
      m.from ? playerAvatar(this.ctx.player(m.from) ?? { id: m.from }, "xs", m.from) : h("span", { class: "msg-av-gap" }),
      h("span", { class: "msg-name", text: m.name }),
      h("time", { class: "msg-time", datetime: new Date(m.ts).toISOString(), text: time }),
      h("p", { class: "msg-text", text: m.text }),
      this.translateEl(m, mine),
    );
    li.dataset.id = String(m.id);
    return li;
  }

  /** The translate action (+ the translation) of a message, or null when there is nothing to offer. */
  private translateEl(m: ChatMsg, mine: boolean): HTMLElement | null {
    const tr = this.translations.get(m.id);
    const src = textLang(m.text);
    if (mine || !m.from || !src || src === lang() || (!this.canTranslate && !tr?.text)) return null;
    const showing = !!tr?.showing && !!tr.text;
    const btn = h(
      "button",
      { class: "msg-tr-btn", type: "button", disabled: !!tr?.pending, "aria-pressed": String(showing) },
      h("span", { text: t(tr?.pending ? "chat.translating" : showing ? "chat.original" : "chat.translate") }),
    );
    btn.addEventListener("click", () => this.toggleTranslation(m));
    const out = showing ? h("p", { class: "msg-tr-text", lang: lang(), "aria-label": t("chat.translation"), text: tr?.text ?? "" }) : null;
    return h("div", { class: "msg-tr" }, out, btn);
  }

  private toggleTranslation(m: ChatMsg): void {
    const tr = this.translations.get(m.id);
    if (tr?.pending) return;
    if (tr?.text) {
      tr.showing = !tr.showing;
    } else {
      if (!this.canTranslate) return;
      this.translations.set(m.id, { showing: false, pending: true });
      this.ctx.send({ t: "translate", id: m.id, channel: m.channel, lang: lang() });
      clearTimeout(this.trTimer);
      this.trTimer = setTimeout(() => this.clearPending(), TRANSLATE_TIMEOUT_MS);
    }
    this.repaintMsg(m.id);
  }

  private clearPending(): void {
    for (const [id, tr] of this.translations) {
      if (!tr.pending) continue;
      if (tr.text) tr.pending = false;
      else this.translations.delete(id);
      this.repaintMsg(id);
    }
  }

  /** Re-renders one message in place (keeps the focus on its translate button). */
  private repaintMsg(id: number): void {
    const old = this.list.querySelector<HTMLLIElement>(`li[data-id="${id}"]`);
    const m = this.store.msgs.find((x) => x.id === id);
    if (!old || !m) return;
    const hadFocus = old.contains(document.activeElement);
    const next = this.msgEl(m);
    old.replaceWith(next);
    if (hadFocus) next.querySelector<HTMLButtonElement>(".msg-tr-btn")?.focus();
  }

  private scrollDown(force: boolean): void {
    const scroller = this.list.parentElement;
    if (scroller && force) scroller.scrollTop = scroller.scrollHeight;
  }

  destroy(): void {
    this.off();
    this.offAI.forEach((f) => f());
    clearTimeout(this.trTimer);
  }
}
