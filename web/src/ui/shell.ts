// Room shell: header (room code, big phase heading, timer card, role pill, sound, chat, menu),
// banners, phase stage and chat. Owns the current phase Screen and swaps it (soft lift/settle
// transition) when the screen key changes; otherwise updates it in place.
import type { RoomView } from "../net/types";
import type { SocketStatus } from "../net/socket";
import { h, prefersReducedMotion, setText } from "./dom";
import { icon } from "./icons";
import { t, tn, formatNum, type Key } from "../i18n";
import { ChatPanel, type ChatStore } from "./chat";
import { chatMode, onChatMode, setChatMode, type ChatMode } from "./chatpref";
import { myStatus, phaseTotalMs, type Ctx, type Screen } from "./ctx";
import { Countdown } from "./timer";
import { menuButton, soundButton } from "./menu";
import { setNightChrome } from "./theme";
import { playerAvatar, syncPlayerAvatar } from "./myavatar";
import { sound } from "../audio";
import { langToggle } from "./langtoggle";
import { shopButton } from "./shop/shop";
import { applyTheme } from "./cosmetics";
import { blobs, staggerIn } from "./blobs";
import { LobbyScreen } from "./screens/lobby";
import { RevealScreen } from "./screens/reveal";
import { DrawingScreen } from "./screens/drawing";
import { OneCanvasScreen } from "./screens/onecanvas";
import { VotingScreen } from "./screens/voting";
import { ResultScreen } from "./screens/result";
import { NightScreen } from "./screens/night";
import { GameOverScreen } from "./screens/gameover";
import { GuessScreen } from "./screens/guess";

const WIDE = matchMedia("(min-width: 1100px)");

function screenKey(room: RoomView): string {
  if (room.phase === "drawing") return room.settings.mode === "onecanvas" ? "drawing-one" : "drawing";
  return room.phase;
}

function makeScreen(key: string, ctx: Ctx): Screen {
  switch (key) {
    case "lobby":
      return new LobbyScreen(ctx);
    case "reveal":
      return new RevealScreen(ctx);
    case "drawing":
      return new DrawingScreen(ctx);
    case "drawing-one":
      return new OneCanvasScreen(ctx);
    case "voting":
      return new VotingScreen(ctx);
    case "result":
      return new ResultScreen(ctx);
    case "night":
      return new NightScreen(ctx);
    case "guess":
      return new GuessScreen(ctx);
    default:
      return new GameOverScreen(ctx);
  }
}

export class Shell {
  readonly el: HTMLElement;
  private stage: HTMLElement;
  private screen: Screen | undefined;
  private key = "";
  private chat: ChatPanel;
  private live: HTMLElement;
  private codeEl: HTMLElement;
  private phaseEl: HTMLElement;
  private roundEl: HTMLElement;
  private roleChip: HTMLElement;
  private meAv: HTMLElement;
  private timer: Countdown;
  private connDot: HTMLElement;
  private connBanner: HTMLElement;
  private annBanner: HTMLElement;
  private annText: HTMLElement;
  private annDismissed = "";
  private announcement = "";
  private chatBtn: HTMLButtonElement;
  private chatBadge: HTMLElement;
  private chatOpen = false;
  private mode: ChatMode = chatMode();
  private offMode: () => void = () => undefined;
  private lastPhase = "";
  private onWide = () => this.layoutChat();

  constructor(private ctx: Ctx, store: ChatStore, handlers: { leave(): void }) {
    this.codeEl = h("span", { class: "hdr-code-v" });
    this.phaseEl = h("span", { class: "hdr-phase" });
    this.roundEl = h("span", { class: "hdr-round" }, h("span", { class: "hdr-round-full" }), h("span", { class: "hdr-round-short", "aria-hidden": "true" }));
    this.roleChip = h("span", { class: "role-chip", hidden: true });
    this.meAv = playerAvatar(undefined, "s");
    this.meAv.classList.add("hdr-av");
    this.connDot = h("span", { class: "conn-dot", role: "img" });
    this.timer = new Countdown({
      now: ctx.now,
      variant: "card",
      label: t("timer.label"),
      say: (text) => {
        const ph = this.ctx.room().phase;
        if (ph === "drawing" || ph === "voting" || ph === "night") this.say(text);
      },
      onSecond: (sec) => {
        const ph = this.ctx.room().phase;
        if ((ph === "drawing" || ph === "voting") && sec >= 1 && sec <= 5) sound.play("tick");
        if (ph !== "lobby" && ph !== "gameover" && sec >= 1 && sec <= 5) blobs.pulse();
      },
    });

    this.chatBadge = h("span", { class: "badge", hidden: true });
    this.chatBtn = h(
      "button",
      { class: "btn btn--icon hdr-chat", type: "button", "aria-expanded": "false", "aria-controls": "chat-panel", "aria-label": t("hdr.chat") },
      icon("chat"),
      this.chatBadge,
    );
    this.chatBtn.addEventListener("click", () => this.toggleChat(!this.chatOpen));

    const header = h(
      "header",
      { class: "hdr" },
      h("div", { class: "hdr-code" }, h("span", { class: "hdr-code-l", text: t("hdr.room") }), this.codeEl),
      h("div", { class: "hdr-mid" }, this.phaseEl, h("div", { class: "hdr-sub" }, this.roleChip, this.roundEl)),
      this.timer.el,
      h(
        "div",
        { class: "hdr-end" },
        this.meAv,
        this.connDot,
        shopButton("hdr-shop"),
        soundButton().el,
        langToggle({ compact: true, class: "hdr-lang" }),
        this.chatBtn,
        menuButton({ leave: () => handlers.leave() }).el,
      ),
    );

    this.connBanner = h("div", { class: "banner banner--conn", role: "status", hidden: true }, h("span", { class: "spinner", "aria-hidden": "true" }), h("span", { text: t("conn.reconnecting") }));
    this.annText = h("p", { class: "banner-text" });
    const annX = h("button", { class: "btn btn--icon btn--quiet", type: "button", "aria-label": t("announce.dismiss") }, icon("close"));
    annX.addEventListener("click", () => {
      this.annDismissed = this.announcement;
      this.annBanner.hidden = true;
    });
    this.annBanner = h(
      "aside",
      { class: "banner banner--ann", hidden: true, "aria-label": t("announce.label"), role: "status" },
      icon("spark"),
      this.annText,
      annX,
    );

    this.stage = h("main", { class: "stage", id: "main" });
    this.chat = new ChatPanel(ctx, store);
    this.chat.el.id = "chat-panel";
    this.chat.onUnread = (n) => {
      this.chatBadge.hidden = n === 0;
      setText(this.chatBadge, n > 99 ? "99+" : formatNum(n));
      this.chatBtn.setAttribute("aria-label", n ? `${t("hdr.chat")} (${tn("chat.unread", n)})` : t("hdr.chat"));
    };
    // on a wide screen the docked chat's ✕ minimises it; otherwise it closes the sheet
    this.chat.onClose = () => (this.docked() ? setChatMode("min") : this.toggleChat(false));
    this.live = h("div", { class: "sr-only", "aria-live": "polite", "aria-atomic": "true" });

    this.el = h(
      "div",
      { class: "shell" },
      header,
      h("div", { class: "banners" }, this.connBanner, this.annBanner),
      h("div", { class: "shell-body" }, this.stage, this.chat.el),
      this.live,
    );
    WIDE.addEventListener("change", this.onWide);
    this.offMode = onChatMode((m) => {
      this.mode = m;
      if (m !== "open") this.chatOpen = false;
      this.el.classList.toggle("chat-open", this.chatOpen);
      this.chatBtn.setAttribute("aria-expanded", String(this.chatOpen));
      this.layoutChat();
    });
    this.layoutChat();
  }

  say(text: string): void {
    // re-set so identical consecutive messages are announced again
    this.live.textContent = "";
    requestAnimationFrame(() => (this.live.textContent = text));
  }

  setConn(status: SocketStatus): void {
    const bad = status === "reconnecting" || status === "connecting";
    this.connBanner.hidden = !bad;
    this.connDot.dataset.status = status;
    this.connDot.setAttribute("aria-label", bad ? t("conn.reconnecting") : t("conn.online"));
    this.el.classList.toggle("is-offline", bad);
  }

  setAnnouncement(text: string): void {
    text = text.trim();
    if (text === this.announcement) return;
    this.announcement = text;
    setText(this.annText, text);
    this.annBanner.hidden = !text || text === this.annDismissed;
  }

  /** The chat is a docked column (wide screen, not minimised or off). */
  private docked(): boolean {
    return WIDE.matches && this.mode === "open";
  }

  private layoutChat(): void {
    const docked = this.docked();
    this.el.classList.toggle("is-wide", docked);
    this.el.classList.toggle("is-roomy", WIDE.matches);
    this.el.classList.toggle("chat-off", this.mode === "off");
    this.chatBtn.hidden = docked || this.mode === "off";
    this.chat.setDocked(docked);
    this.chat.setVisible(this.chatVisible());
  }

  private toggleChat(open: boolean): void {
    if (this.mode === "off") open = false;
    // a minimised chat on a wide screen docks again when opened from the header
    if (open && WIDE.matches && this.mode === "min") {
      setChatMode("open");
      this.chat.focusInput();
      return;
    }
    this.chatOpen = open;
    this.el.classList.toggle("chat-open", open);
    this.chatBtn.setAttribute("aria-expanded", String(open));
    this.chat.setVisible(this.chatVisible());
    if (open) this.chat.focusInput();
    else if (!this.docked() && !this.chatBtn.hidden) this.chatBtn.focus();
  }

  update(room: RoomView): void {
    const status = myStatus(room);
    this.el.dataset.phase = room.phase;
    this.el.dataset.role = status;
    this.el.dataset.mode = room.settings.mode;
    setText(this.codeEl, room.code);
    this.codeEl.setAttribute("aria-label", room.code.split("").join(" "));
    this.timer.set(room.deadline, phaseTotalMs(room));
    const meP = room.players.find((p) => p.id === room.me.id);
    this.meAv.hidden = !meP;
    if (meP) syncPlayerAvatar(this.meAv, meP, { dead: status === "dead" });
    setText(this.phaseEl, t(`phase.${room.phase}` as Key));
    const showRound = room.round > 0;
    this.roundEl.hidden = !showRound;
    if (showRound) {
      const n = formatNum(room.round);
      const max = formatNum(room.settings.maxRounds);
      setText(this.roundEl.firstElementChild as HTMLElement, t("hdr.round", { n, max }));
      setText(this.roundEl.lastElementChild as HTMLElement, `${n}/${max}`);
    }
    const chipKey: Key | null =
      status === "lobby" ? null : status === "spectator" ? "role.spectator" : status === "dead" ? "role.dead" : status === "impostor" ? "role.impostor" : "role.crew";
    this.roleChip.hidden = chipKey === null;
    if (chipKey) {
      setText(this.roleChip, t(chipKey));
      this.roleChip.dataset.role = status;
    }
    if (room.announcement !== undefined) this.setAnnouncement(room.announcement);

    setNightChrome(room.phase === "night");
    blobs.scene(room.phase === "guess" ? "result" : room.phase);
    applyTheme(this.el, room.theme);
    const key = screenKey(room);
    if (key !== this.key) this.swap(key, room);
    else this.screen?.update(room);
    this.chat.update(room);
    if (room.phase !== this.lastPhase) {
      if (this.lastPhase) this.say(t(`phase.${room.phase}` as Key));
      this.lastPhase = room.phase;
    }
  }

  private swap(key: string, room: RoomView): void {
    const old = this.screen;
    const first = this.key === "";
    this.key = key;
    const next = makeScreen(key, this.ctx);
    this.screen = next;
    next.el.classList.add("screen");
    if (old) {
      if (prefersReducedMotion() || first) {
        old.destroy();
        old.el.remove();
      } else {
        old.el.inert = true;
        old.el.classList.add("screen-out");
        setTimeout(() => {
          old.destroy();
          old.el.remove();
        }, 260);
      }
    }
    if (!first && !prefersReducedMotion()) next.el.classList.add("screen-in");
    this.stage.appendChild(next.el);
    next.update(room);
    if (!prefersReducedMotion()) staggerIn(next.el);
    const active = document.activeElement;
    const typing = active instanceof HTMLElement && this.chat.el.contains(active);
    if (!typing) next.focusEl?.focus({ preventScroll: false });
  }

  /** Forget the current screen so the next update rebuilds it (language change). */
  rebuildFrom(room: RoomView): void {
    this.screen?.destroy();
    this.screen?.el.remove();
    this.screen = undefined;
    this.key = "";
    this.update(room);
  }

  /** Chat panel currently on screen (desktop column or open sheet). */
  chatVisible(): boolean {
    return this.mode !== "off" && (this.docked() || this.chatOpen);
  }

  destroy(): void {
    WIDE.removeEventListener("change", this.onWide);
    this.offMode();
    this.timer.destroy();
    setNightChrome(false);
    this.screen?.destroy();
    this.chat.destroy();
    this.el.remove();
  }
}
