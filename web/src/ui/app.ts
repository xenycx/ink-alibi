// App controller: owns the socket, the live CanvasModel, chat history and the current view
// (home / room shell / terminal). Every server `state` flows: socket → App.onState → Shell.update
// → current phase Screen.update(room). See DESIGN.md "State → screen".
import { GameSocket, type Hello, type SocketStatus } from "../net/socket";
import { loadSession, clearSession } from "../net/session";
import type { LogFrame } from "../net/codec";
import { savedHostSettings } from "./lobby/saved";
import { chatMode } from "./chatpref";
import type { AIWordsMsg, ChatMsg, ClientMsg, ErrorCode, PlayerView, RewardSummary, RoomView, TranslationMsg } from "../net/types";
import { economy, helloProfile, takeDiscordReturn } from "../net/profile";
import { resetShop } from "./shop/shop";
import { CanvasModel } from "../canvas/model";
import { t, errorText, hasKey, onLangChange, lang, type Key } from "../i18n";
import { ChatStore } from "./chat";
import type { Ctx } from "./ctx";
import { Home, normaliseCode, rememberName, savedName } from "./home";
import { Shell } from "./shell";
import { terminalScreen, type TerminalKind } from "./terminal";
import { toast } from "./toast";
import { setWakeLock } from "./wakelock";
import { applyLook, initLook } from "./look";
import { randomSeed, saveAvatar, savedAvatar } from "./myavatar";
import { avatarActivity } from "../avatars";
import { sound } from "../audio";
import { blobs, staggerIn } from "./blobs";
import { autoBindRanges } from "./controls";

/** My avatar seed for hello create/join (made and saved on first use). */
function helloAvatar(): string {
  let seed = savedAvatar();
  if (!seed) {
    seed = randomSeed();
    saveAvatar(seed);
  }
  return seed;
}

type View = { kind: "home"; home: Home } | { kind: "room"; shell: Shell } | { kind: "terminal"; el: HTMLElement; type: TerminalKind; detail: string | null };

export class App {
  private socket: GameSocket | undefined;
  private offs: (() => void)[] = [];
  private model = new CanvasModel();
  private epoch = 0;
  private modelRound = -1;
  private room: RoomView | undefined;
  /** Every player seen in this room, so names survive a player leaving mid-game (result, gameover). */
  private known = new Map<string, PlayerView>();
  private chat = new ChatStore();
  private view: View | undefined;
  private replaySubs = new Set<(l: LogFrame) => void>();
  private rewards: RewardSummary[] = [];
  private rewardSubs = new Set<(r: RewardSummary) => void>();
  private reactSubs = new Set<(r: { from: string; target: string; sticker: string }) => void>();
  private aiWordsSubs = new Set<(m: AIWordsMsg) => void>();
  private translationSubs = new Set<(m: TranslationMsg) => void>();
  private errorSubs = new Set<(code: ErrorCode) => void>();
  private connectSeq = 0;
  private leaving = false;
  private lastBye: "restart" | "closed" | "replaced" | undefined;
  private lastError: string | null = null;
  private announcement = "";
  private status: SocketStatus = "idle";
  private homeDraft = { name: savedName(), code: "" };
  private say = (text: string) => {
    if (this.view?.kind === "room") this.view.shell.say(text);
  };
  readonly ctx: Ctx;

  constructor(private root: HTMLElement) {
    const self = this;
    this.ctx = {
      room: () => {
        if (!self.room) throw new Error("no room");
        return self.room;
      },
      now: () => self.socket?.serverNow() ?? Date.now(),
      send: (m: ClientMsg) => self.socket?.send(m),
      sendBinary: (b: Uint8Array) => self.socket?.sendBinary(b),
      model: this.model,
      epoch: () => self.epoch,
      player: (id) => (id ? (self.room?.players.find((p) => p.id === id) ?? self.known.get(id)) : undefined),
      knownPlayer: (id) => self.known.get(id),
      playerBySlot: (slot) => self.room?.players.find((p) => p.slot === slot),
      toast: (text, kind) => toast(text, kind),
      say: (text) => self.say(text),
      onReplay: (fn) => {
        self.replaySubs.add(fn);
        return () => self.replaySubs.delete(fn);
      },
      rewards: () => self.rewards,
      onReward: (fn) => {
        self.rewardSubs.add(fn);
        return () => self.rewardSubs.delete(fn);
      },
      onReact: (fn) => {
        self.reactSubs.add(fn);
        return () => self.reactSubs.delete(fn);
      },
      onAIWords: (fn) => {
        self.aiWordsSubs.add(fn);
        return () => self.aiWordsSubs.delete(fn);
      },
      onTranslation: (fn) => {
        self.translationSubs.add(fn);
        return () => self.translationSubs.delete(fn);
      },
      onError: (fn) => {
        self.errorSubs.add(fn);
        return () => self.errorSubs.delete(fn);
      },
    };
    onLangChange(() => this.rerender());
  }

  start(): void {
    initLook();
    autoBindRanges(document.body);
    const unlock = () => {
      sound.unlock();
      removeEventListener("pointerdown", unlock, true);
      removeEventListener("keydown", unlock, true);
    };
    addEventListener("pointerdown", unlock, true);
    addEventListener("keydown", unlock, true);
    const params = new URLSearchParams(location.search);
    if (params.has("discord")) {
      const back = normaliseCode(takeDiscordReturn());
      if (back) params.set("room", back);
      history.replaceState(null, "", back ? `/?room=${encodeURIComponent(back)}` : "/");
      void economy.discordClaim().then((o) => toast(t(`profile.discord.${o}` as Key), o === "failed" || o === "taken" ? "error" : "ok", 6000));
    } else void economy.refresh();
    const linkCode = normaliseCode(params.get("room") ?? "");
    this.homeDraft.code = linkCode;
    const saved = loadSession();
    if (saved && (!linkCode || linkCode === saved.code)) {
      this.showHome();
      if (this.view?.kind === "home") this.view.home.setBusy(t("home.resuming", { code: saved.code }));
      this.connect({ action: "resume", code: saved.code, token: saved.token });
      return;
    }
    this.showHome();
  }

  // ---------- connection ----------

  private connect(hello: Hello): void {
    this.disconnect();
    this.leaving = false;
    this.lastBye = undefined;
    this.lastError = null;
    const s = new GameSocket();
    this.socket = s;
    this.offs = [
      s.on("status", (st) => this.onStatus(st)),
      s.on("welcome", (w) => {
        history.replaceState(null, "", `/?room=${encodeURIComponent(w.code)}`);
      }),
      s.on("state", ({ room }) => this.onState(room)),
      s.on("chat", (m) => this.onChat(m)),
      s.on("look", (l) => applyLook(l)),
      s.on("error", (e) => {
        this.onError(e.code);
        this.errorSubs.forEach((f) => f(e.code));
      }),
      s.on("aiwords", (m) => this.aiWordsSubs.forEach((f) => f(m))),
      s.on("translation", (m) => this.translationSubs.forEach((f) => f(m))),
      s.on("kicked", () => {
        clearSession();
        this.showTerminal("kicked", null);
      }),
      s.on("bye", (b) => {
        this.lastBye = b.reason;
        if (b.reason === "closed") {
          clearSession();
          this.showTerminal("closed", null);
        } else if (b.reason === "replaced") {
          this.showTerminal("replaced", null);
        }
      }),
      s.on("announce", (text) => {
        this.announcement = text;
        if (this.view?.kind === "room") this.view.shell.setAnnouncement(text);
      }),
      s.on("notice", (n) => {
        const key = `notice.${n.key}`;
        const params = n.params ?? {};
        toast(hasKey(key) ? t(key, params) : t("notice.generic"), "info", n.key === "admin_message" ? 9000 : 4200);
      }),
      s.on("relay", (f) => {
        this.model.apply(f);
        if (f.op === 1) {
          const p = this.room?.players.find((x) => x.slot === f.author);
          if (p) avatarActivity(p.id, "bounce");
        }
      }),
      s.on("log", (log) => this.onLog(log)),
      s.on("reward", (r) => {
        if (!this.rewards.some((x) => x.kind === r.kind)) this.rewards.push(r);
        economy.setWallet(r.wallet);
        this.rewardSubs.forEach((f) => f(r));
        void economy.refresh();
      }),
      s.on("react", (r) => this.reactSubs.forEach((f) => f(r))),
    ];
    s.connect(hello);
  }

  private disconnect(): void {
    this.offs.forEach((f) => f());
    this.offs = [];
    this.socket?.close();
    this.socket = undefined;
  }

  private onStatus(st: SocketStatus): void {
    this.status = st;
    if (this.view?.kind === "room") this.view.shell.setConn(st);
    // Rejoining from the home screen and the server can't be reached: say so (Cancel stays).
    if (st === "reconnecting" && this.view?.kind === "home") this.view.home.setBusy(t("home.retrying"));
    if (st !== "closed") return;
    if (this.leaving) return;
    if (this.view?.kind === "home") {
      this.view.home.setBusy(null);
      return;
    }
    if (this.view?.kind === "room") {
      setWakeLock(false);
      this.showTerminal(this.lastBye === "restart" ? "restart" : "lost", this.lastError);
    }
  }

  private onError(code: string): void {
    const text = errorText(code);
    this.lastError = text;
    if (this.view?.kind === "home") {
      this.view.home.setBusy(null);
      toast(text, "error", 6000);
    } else if (this.view?.kind === "room") {
      toast(text, "error");
    }
  }

  private onLog(log: LogFrame): void {
    if (log.kind === 2) {
      // strokes the visibility setting held back: add them to the live boards
      if (log.round === this.modelRound) for (const e of log.entries) this.model.apply(e.frame);
      return;
    }
    if (log.kind === 0) {
      this.model.reset();
      this.epoch++;
      for (const e of log.entries) this.model.apply(e.frame);
      this.modelRound = log.round;
      if (this.room && this.view?.kind === "room") this.view.shell.update(this.room);
    } else {
      this.replaySubs.forEach((f) => f(log));
    }
  }

  private onChat(m: ChatMsg): void {
    const fresh = !this.chat.msgs.some((x) => x.id === m.id && x.channel === m.channel && x.from === m.from);
    this.chat.add(m);
    if (!fresh || !this.room || m.from === this.room.me.id) return;
    if (m.from) avatarActivity(m.from, "bounce");
    if (this.view?.kind === "room" && !this.view.shell.chatVisible() && chatMode() !== "off") sound.play("chat");
  }

  /** Sounds + avatar reactions for what changed between two states of the same room. */
  private cues(prev: RoomView, room: RoomView): void {
    const me = room.me.id;
    const before = new Set(prev.players.map((p) => p.id));
    const now = new Set(room.players.map((p) => p.id));
    if (room.players.some((p) => !before.has(p.id) && p.id !== me)) sound.play("join");
    else if (prev.players.some((p) => !now.has(p.id) && p.id !== me)) sound.play("leave");
    const entered = room.phase !== prev.phase;
    if (entered) {
      if (prev.phase === "drawing") sound.play("drawEnd");
      if (room.phase === "reveal") {
        if (prev.phase === "lobby") {
          sound.play("start");
          setTimeout(() => sound.play("reveal"), 900);
        } else sound.play("reveal");
      } else if (room.phase === "night") sound.play("night");
      else if (room.phase === "result" && room.result?.target) {
        sound.play("eliminated");
        const target = room.result.target;
        if (!room.result.infected) setTimeout(() => avatarActivity(target, "wobble"), 350);
      } else if (room.phase === "gameover" && room.end && room.end.winner !== "none") {
        const mine = room.end.roles.find((r) => r.id === me)?.role;
        if (mine) {
          const won = (room.end.winner === "crew") === (mine === "crew");
          sound.play(won ? "win" : "lose");
        }
      }
    }
    if (room.turn && room.turn.id === me && prev.turn?.id !== me) sound.play("turn");
    // the voted-out impostor's last guess is in: say how it went (a right guess ends the game)
    const g = room.guess;
    if (g?.done && !prev.guess?.done && !g.correct) {
      const name = (room.players.find((p) => p.id === g.by) ?? this.known.get(g.by))?.name ?? "?";
      toast(g.text ? t("guess.wrong", { name, text: g.text, word: g.prompt ?? "" }) : t("guess.none", { name, word: g.prompt ?? "" }), "info", 7000);
    }
    if (room.phase === "voting") {
      const was = new Map(prev.players.map((p) => [p.id, !!p.voted]));
      for (const p of room.players) if (p.voted && was.get(p.id) === false && p.id !== me) avatarActivity(p.id, "bounce");
    }
  }

  private onState(room: RoomView): void {
    if (this.room && this.room.code !== room.code) {
      this.chat.clear();
      this.known.clear();
    }
    const prev = this.room && this.room.code === room.code ? this.room : undefined;
    // play again: last game's impostor/ghost chat would otherwise keep those tabs showing
    if (prev && prev.phase !== "lobby" && room.phase === "lobby") this.chat.dropPrivate();
    if (room.phase !== "gameover") this.rewards = [];
    this.room = room;
    for (const p of room.players) this.known.set(p.id, p);
    if (room.round !== this.modelRound) {
      this.model.reset();
      this.epoch++;
      this.modelRound = room.round;
    }
    if (room.announcement !== undefined) this.announcement = room.announcement;
    if (this.view?.kind !== "room") this.showRoom();
    if (this.view?.kind === "room") this.view.shell.update(room);
    setWakeLock(room.phase !== "lobby" && room.phase !== "gameover");
    if (prev) this.cues(prev, room);
  }

  // ---------- views ----------

  private mount(el: HTMLElement, focusEl?: HTMLElement): void {
    blobs.attach(el);
    this.root.replaceChildren(el);
    focusEl?.focus({ preventScroll: true });
  }

  private teardownView(): void {
    const v = this.view;
    if (!v) return;
    if (v.kind === "home") {
      this.homeDraft = v.home.values();
      v.home.destroy();
    } else if (v.kind === "room") v.shell.destroy();
    else v.el.remove();
    this.view = undefined;
  }

  private showHome(): void {
    this.teardownView();
    const home = new Home(
      {
        create: (name) => {
          rememberName(name);
          home.setBusy(t("home.connecting"));
          sound.play("click");
          const seq = ++this.connectSeq;
          void helloProfile().then((profile) => {
            if (seq === this.connectSeq) this.connect({ action: "create", name, lang: lang(), avatar: helloAvatar(), profile, settings: savedHostSettings() });
          });
        },
        join: (code, name) => {
          rememberName(name);
          home.setBusy(t("home.connecting"));
          sound.play("click");
          const seq = ++this.connectSeq;
          void helloProfile().then((profile) => {
            if (seq === this.connectSeq) this.connect({ action: "join", code, name, avatar: helloAvatar(), profile });
          });
        },
        cancel: () => {
          this.connectSeq++;
          this.leaving = true;
          this.disconnect();
          clearSession();
          home.setBusy(null);
        },
      },
      this.homeDraft,
    );
    this.view = { kind: "home", home };
    document.title = t("app.name");
    blobs.scene("home");
    this.mount(home.el);
    staggerIn(home.el, ".home-mast, .home-sheet, .how");
    home.focusFirst();
  }

  private showRoom(): void {
    this.teardownView();
    const shell = new Shell(this.ctx, this.chat, { leave: () => this.leave() });
    this.view = { kind: "room", shell };
    shell.setConn(this.status);
    shell.setAnnouncement(this.announcement);
    this.mount(shell.el);
  }

  private showTerminal(type: TerminalKind, detail: string | null): void {
    this.teardownView();
    setWakeLock(false);
    const { el, focusEl } = terminalScreen(type, detail, () => this.goHome());
    this.view = { kind: "terminal", el, type, detail };
    blobs.scene("end");
    this.mount(el, focusEl);
    staggerIn(el);
  }

  private goHome(): void {
    this.leaving = true;
    this.disconnect();
    this.room = undefined;
    this.known.clear();
    this.chat.clear();
    this.model.reset();
    this.epoch++;
    this.modelRound = -1;
    history.replaceState(null, "", "/");
    this.homeDraft.code = "";
    this.showHome();
  }

  private leave(): void {
    this.leaving = true;
    this.socket?.leave();
    this.offs.forEach((f) => f());
    this.offs = [];
    this.socket = undefined;
    clearSession();
    setWakeLock(false);
    this.goHome();
  }

  private rerender(): void {
    resetShop();
    const v = this.view;
    if (!v) return;
    if (v.kind === "home") {
      const busy = v.home.el.classList.contains("is-busy");
      this.showHome();
      if (busy && this.view?.kind === "home") this.view.home.setBusy(t("home.connecting"));
    } else if (v.kind === "room" && this.room) {
      this.showRoom();
      if (this.view?.kind === "room") this.view.shell.update(this.room);
    } else if (v.kind === "terminal") {
      this.showTerminal(v.type, v.detail);
    }
  }
}
