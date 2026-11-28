// Game over, in three steps the table can skip through: the winner (big headline, confetti, every
// player's role), the awards, then the words + replay. "Play again" stays in the hero throughout.
import type { Award, PlayerView, Role, RoomView } from "../../net/types";
import type { LogFrame } from "../../net/codec";
import { ReplayPlayer } from "../../canvas/replay";
import { h, prefersReducedMotion, setText, setVar } from "../dom";
import { icon } from "../icons";
import { t, tn, formatNum, type Key } from "../../i18n";
import { BoardTile } from "../boards";
import type { Ctx, Screen } from "../ctx";
import { playerAvatar } from "../myavatar";
import { rolePill } from "../pills";
import { animationLevel } from "../../avatars";
import { sound } from "../../audio";
import { SHARED } from "./onecanvas";
import { RewardsPanel, StampsPanel } from "./rewards";
import { economy } from "../../net/profile";

function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

class ReplayPanel {
  readonly el: HTMLElement;
  private select: HTMLSelectElement;
  private loadBtn: HTMLButtonElement;
  private status: HTMLElement;
  private stage: HTMLElement;
  private grid: HTMLElement;
  private playBtn: HTMLButtonElement;
  private scrub: HTMLInputElement;
  private timeEl: HTMLElement;
  private speedBtns: HTMLButtonElement[] = [];
  private speed = 2;
  private player: ReplayPlayer | undefined;
  private tiles: BoardTile[] = [];
  private offTick: (() => void) | undefined;
  private offReplay: () => void;
  private wanted = 0;
  private roundsKey = "";
  /** role of the player drawing on a canvas slot, for the pill on replay tiles */
  roleBySlot: (slot: number) => Role | undefined = () => undefined;

  constructor(private ctx: Ctx) {
    const selId = "replay-round";
    this.select = h("select", { class: "field select", id: selId });
    this.loadBtn = h("button", { class: "btn btn--accent", type: "button" }, icon("play"), h("span", { text: t("over.replay") }));
    this.loadBtn.addEventListener("click", () => this.request(Number(this.select.value)));
    this.status = h("p", { class: "replay-status", role: "status" });
    this.playBtn = h("button", { class: "btn btn--icon btn--accent replay-play", type: "button", "aria-label": t("over.play") }, icon("play"));
    this.playBtn.addEventListener("click", () => this.togglePlay());
    this.scrub = h("input", { class: "range replay-scrub", type: "range", min: 0, max: 1000, step: 50, "aria-label": t("over.scrub"), props: { value: "0" } });
    this.scrub.addEventListener("input", () => {
      this.player?.seek(Number(this.scrub.value));
      this.paintTime();
    });
    this.timeEl = h("span", { class: "replay-time" });
    const speeds = h("div", { class: "replay-speed", role: "group", "aria-label": t("over.speed") });
    for (const sp of [1, 2, 4]) {
      const b = h("button", { class: "lang-btn", type: "button", "aria-pressed": String(sp === 2), text: `${formatNum(sp)}×` });
      b.addEventListener("click", () => {
        this.speed = sp;
        this.speedBtns.forEach((x, i) => x.setAttribute("aria-pressed", String([1, 2, 4][i] === sp)));
        if (this.player?.playing) this.player.play(sp);
      });
      this.speedBtns.push(b);
      speeds.appendChild(b);
    }
    this.grid = h("div", { class: "replay-grid" });
    this.stage = h(
      "div",
      { class: "replay-stage", hidden: true },
      h("div", { class: "replay-controls" }, this.playBtn, this.scrub, this.timeEl, speeds),
      this.grid,
    );
    this.el = h(
      "section",
      { class: "replay sheet", "aria-labelledby": "replay-h" },
      h("h2", { class: "sheet-h", id: "replay-h" }, icon("play"), h("span", { text: t("over.replay") })),
      h("div", { class: "replay-pick" }, h("label", { class: "field-label", for: selId, text: t("over.replayRound") }), h("div", { class: "replay-pick-row" }, this.select, this.loadBtn)),
      this.status,
      this.stage,
    );
    this.offReplay = ctx.onReplay((log) => this.onLog(log));
  }

  setRounds(rounds: number[]): void {
    const key = rounds.join(",");
    if (key === this.roundsKey) return;
    this.roundsKey = key;
    this.select.replaceChildren(...rounds.map((r) => h("option", { value: r, text: t("over.round", { n: formatNum(r) }) })));
    if (rounds.length) this.select.value = String(rounds[rounds.length - 1]);
    this.el.hidden = rounds.length === 0;
  }

  private request(round: number): void {
    if (!round) return;
    this.wanted = round;
    setText(this.status, t("over.replayLoading"));
    this.status.hidden = false;
    this.ctx.send({ t: "replay", round });
  }

  private onLog(log: LogFrame): void {
    if (log.kind !== 1 || (this.wanted && log.round !== this.wanted)) return;
    this.teardown();
    if (log.entries.length === 0) {
      setText(this.status, t("over.replayEmpty"));
      this.stage.hidden = true;
      return;
    }
    this.status.hidden = true;
    const player = new ReplayPlayer(log);
    this.player = player;
    const slots = [...new Set(log.entries.map((e) => e.frame.canvas))].sort((a, b) => a - b);
    this.tiles = slots.map((slot) => {
      const p = slot === SHARED ? undefined : this.ctx.playerBySlot(slot);
      const name = slot === SHARED ? t("draw.shared") : (p?.name ?? "?");
      const tile = new BoardTile((s) => player.model.board(s), slot, p ? { name, player: p } : { name });
      tile.setRole(slot === SHARED ? undefined : this.roleBySlot(slot));
      tile.setCos(p?.cos);
      return tile;
    });
    this.grid.replaceChildren(...this.tiles.map((x) => x.el));
    this.grid.classList.toggle("is-one", slots.length === 1);
    this.scrub.max = String(Math.max(1, player.duration));
    this.scrub.value = "0";
    this.stage.hidden = false;
    this.offTick = player.onTick((ms) => {
      this.scrub.value = String(ms);
      for (const tile of this.tiles) tile.sync();
      this.paintTime();
      if (!player.playing) this.paintPlay();
    });
    player.seek(0);
    player.play(this.speed);
    this.paintPlay();
    this.paintTime();
  }

  private togglePlay(): void {
    const p = this.player;
    if (!p) return;
    if (p.playing) p.pause();
    else {
      if (p.time >= p.duration) p.seek(0);
      p.play(this.speed);
    }
    this.paintPlay();
  }

  private paintPlay(): void {
    const playing = !!this.player?.playing;
    this.playBtn.replaceChildren(icon(playing ? "pause" : "play"));
    this.playBtn.setAttribute("aria-label", t(playing ? "over.pause" : "over.play"));
  }

  private paintTime(): void {
    const p = this.player;
    if (!p) return;
    setText(this.timeEl, `${clock(p.time)} / ${clock(p.duration)}`);
    setVar(this.scrub, "--p", (p.duration ? p.time / p.duration : 0).toFixed(4));
  }

  private teardown(): void {
    this.offTick?.();
    this.offTick = undefined;
    for (const tile of this.tiles) tile.destroy();
    this.tiles = [];
    this.player?.destroy();
    this.player = undefined;
  }

  destroy(): void {
    this.offReplay();
    this.teardown();
  }
}

type Step = "result" | "awards" | "rewards" | "stamps" | "more";

const AWARD_ICON: Record<Award["id"], "eye" | "target" | "mask" | "shield"> = {
  sharpest_eye: "eye",
  most_suspected: "target",
  master_bluffer: "mask",
  survivor: "shield",
};

function awardValue(a: Award): string {
  switch (a.id) {
    case "sharpest_eye":
      return t("award.sharpest_eye.value", { n: formatNum(a.value) });
    case "most_suspected":
      return t("award.most_suspected.value", { n: formatNum(a.value) });
    case "master_bluffer":
      return tn("award.master_bluffer.value", a.value);
    default:
      return t("award.survivor.value");
  }
}

const CONFETTI = 42;

export class GameOverScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private reason: HTMLElement;
  private mine: HTMLElement;
  private confetti: HTMLElement;
  private roles: HTMLUListElement;
  private awards: HTMLOListElement;
  private rounds: HTMLOListElement;
  private recap: HTMLElement;
  private recapText: HTMLElement;
  private replay: ReplayPanel;
  private againBtn: HTMLButtonElement;
  private waitNote: HTMLElement;
  private stepBtns = new Map<Step, HTMLButtonElement>();
  private panels = new Map<Step, HTMLElement>();
  private nextBtn: HTMLButtonElement;
  private step: Step = "result";
  private steps: Step[] = ["result", "more"];
  private auto: ReturnType<typeof setTimeout> | undefined;
  private manual = false;
  private key = "";
  private celebrated = false;
  private rewardsPanel: RewardsPanel;
  private stampsPanel: StampsPanel;
  private hasAwards = false;
  private offReward: () => void;
  private room: RoomView | undefined;

  constructor(private ctx: Ctx) {
    this.focusEl = h("h1", { class: "over-h", tabindex: -1 });
    this.reason = h("p", { class: "over-reason" });
    this.mine = h("p", { class: "over-mine", hidden: true });
    this.confetti = h("div", { class: "confetti", "aria-hidden": "true" });
    this.roles = h("ul", { class: "role-grid" });
    this.awards = h("ol", { class: "award-list" });
    this.rounds = h("ol", { class: "over-rounds" });
    // AI recap (host setting): a few sentences about the match, on top of the result
    this.recapText = h("p", { class: "recap-text" });
    this.recap = h("aside", { class: "recap", hidden: true, "aria-label": t("over.recap") },
      h("span", { class: "recap-label" }, icon("spark"), h("span", { text: t("over.recap") })), this.recapText);
    this.replay = new ReplayPanel(ctx);
    this.againBtn = h("button", { class: "btn btn--accent btn--big over-again", type: "button" }, icon("play"), h("span", { text: t("over.again") }));
    this.againBtn.addEventListener("click", () => {
      sound.play("click");
      this.ctx.send({ t: "again" });
    });
    this.waitNote = h("p", { class: "wait-note" }, h("span", { class: "pulse-dot", "aria-hidden": "true" }), h("span"));

    const nav = h("nav", { class: "over-steps", "aria-label": t("phase.gameover") });
    const mkStep = (s: Step, key: Key, ic: "users" | "trophy" | "play" | "drop" | "stamp") => {
      const b = h("button", { class: "step-pill", type: "button", "aria-pressed": "false" }, icon(ic), h("span", { text: t(key) }));
      b.addEventListener("click", () => this.go(s, true));
      this.stepBtns.set(s, b);
      nav.appendChild(b);
    };
    mkStep("result", "over.step.result", "users");
    mkStep("awards", "over.step.awards", "trophy");
    mkStep("rewards", "over.step.rewards", "drop");
    mkStep("stamps", "over.step.stamps", "stamp");
    mkStep("more", "over.step.more", "play");

    this.nextBtn = h("button", { class: "btn btn--soft over-next", type: "button" }, h("span", { text: t("over.next") }), icon("next"));
    this.nextBtn.addEventListener("click", () => {
      const i = this.steps.indexOf(this.step);
      const n = this.steps[i + 1];
      if (n) this.go(n, true);
    });

    const resultPanel = h(
      "section",
      { class: "over-panel", "aria-labelledby": "roles-h" },
      this.recap,
      h("h2", { class: "panel-h", id: "roles-h", text: t("over.roles") }),
      this.roles,
    );
    const awardsPanel = h(
      "section",
      { class: "over-panel", "aria-labelledby": "awards-h" },
      h("h2", { class: "panel-h", id: "awards-h", text: t("over.awards") }),
      this.awards,
    );
    const morePanel = h(
      "div",
      { class: "over-panel over-more" },
      h("section", { class: "sheet", "aria-labelledby": "rounds-h" }, h("h2", { class: "sheet-h", id: "rounds-h" }, icon("brush"), h("span", { text: t("over.rounds") })), this.rounds),
      this.replay.el,
    );
    this.rewardsPanel = new RewardsPanel();
    this.stampsPanel = new StampsPanel(ctx);
    this.panels.set("result", resultPanel);
    this.panels.set("awards", awardsPanel);
    this.panels.set("rewards", this.rewardsPanel.el);
    this.panels.set("stamps", this.stampsPanel.el);
    this.panels.set("more", morePanel);

    this.el = h(
      "section",
      { class: "over" },
      h(
        "header",
        { class: "over-hero" },
        this.confetti,
        h("div", { class: "over-hero-text" }, this.focusEl, this.reason, this.mine),
        h("div", { class: "over-actions" }, this.againBtn, this.waitNote),
      ),
      nav,
      resultPanel,
      awardsPanel,
      this.rewardsPanel.el,
      this.stampsPanel.el,
      morePanel,
      h("div", { class: "over-foot" }, this.nextBtn),
    );
    // any touch inside the panels means someone is reading: stop auto-advancing
    for (const p of this.panels.values()) p.addEventListener("pointerdown", () => this.stopAuto());
    for (const r of ctx.rewards()) this.rewardsPanel.add(r);
    this.offReward = ctx.onReward((r) => {
      this.rewardsPanel.add(r);
      this.restep();
    });
    this.go("result", false);
  }

  /** result → awards? → rewards? → stamps? → more. */
  private restep(): void {
    const room = this.room;
    const player = !!room && !room.me.observer && !!room.end?.roles.some((r) => r.id === room.me.id);
    const steps: Step[] = ["result"];
    if (this.hasAwards) steps.push("awards");
    if (player && (economy.me || this.ctx.rewards().length)) steps.push("rewards");
    if (player && room?.stamps) steps.push("stamps");
    steps.push("more");
    if (steps.join() === this.steps.join()) return;
    this.steps = steps;
    this.go(this.steps.includes(this.step) ? this.step : "more", false);
  }

  private stopAuto(): void {
    this.manual = true;
    if (this.auto) clearTimeout(this.auto);
    this.auto = undefined;
  }

  private go(step: Step, byUser: boolean): void {
    if (!this.steps.includes(step)) step = "more";
    if (byUser) this.stopAuto();
    this.step = step;
    this.el.dataset.step = step;
    for (const [s, b] of this.stepBtns) {
      b.hidden = !this.steps.includes(s);
      b.setAttribute("aria-pressed", String(s === step));
      if (s === step) b.setAttribute("aria-current", "step");
      else b.removeAttribute("aria-current");
    }
    for (const [s, p] of this.panels) p.hidden = s !== step;
    const last = this.steps.indexOf(step) === this.steps.length - 1;
    this.nextBtn.hidden = last;
    this.schedule();
  }

  /** Winner → awards → replay, unless someone took over. */
  private schedule(): void {
    if (this.auto) clearTimeout(this.auto);
    this.auto = undefined;
    if (this.manual) return;
    const i = this.steps.indexOf(this.step);
    const next = this.steps[i + 1];
    if (!next) return;
    let ms = this.step === "result" ? 7000 : 6000 + 1500 * this.awards.children.length;
    if (this.step === "rewards") ms = 4000 + 420 * this.rewardsPanel.count;
    if (this.step === "stamps") ms = 20000;
    this.auto = setTimeout(() => this.go(next, false), ms);
  }

  private celebrate(winner: string): void {
    if (this.celebrated || winner === "none") return;
    this.celebrated = true;
    if (prefersReducedMotion() || animationLevel() === "off") return;
    const pieces: HTMLElement[] = [];
    for (let i = 0; i < CONFETTI; i++) {
      const p = h("i", { class: `cf cf--${(i % 5) + 1}` });
      setVar(p, "--x", `${((i * 37) % 100) + Math.random() * 2}%`);
      setVar(p, "--d", `${Math.round(Math.random() * 1400)}ms`);
      setVar(p, "--t", `${2600 + Math.round(Math.random() * 1600)}ms`);
      setVar(p, "--r", `${Math.round(Math.random() * 720 - 360)}deg`);
      setVar(p, "--sx", `${Math.round(Math.random() * 60 - 30)}px`);
      pieces.push(p);
    }
    this.confetti.replaceChildren(...pieces);
    setTimeout(() => this.confetti.replaceChildren(), 6000);
  }

  update(room: RoomView): void {
    const canAgain = room.me.isHost && !room.adminHosted;
    this.againBtn.hidden = !canAgain;
    this.waitNote.hidden = canAgain;
    setText(this.waitNote.lastElementChild as HTMLElement, room.adminHosted ? t("over.waitAdmin") : t("over.waitAgain"));
    this.room = room;
    const end = room.end;
    if (end) {
      const present = new Set(room.players.map((p) => p.id));
      const all = [...room.players, ...end.roles.filter((r) => !present.has(r.id)).map((r) => this.ctx.knownPlayer(r.id)).filter((p): p is PlayerView => !!p)];
      this.stampsPanel.update(room, all);
    }
    // the recap arrives a few seconds after the game ends
    this.recap.hidden = !room.recap;
    if (room.recap && this.recapText.textContent !== room.recap) setText(this.recapText, room.recap);
    const key = JSON.stringify([end, room.players.map((p) => [p.id, p.name, p.alive, p.avatar])]);
    if (key === this.key) return;
    this.key = key;
    if (!end) {
      setText(this.focusEl, t("phase.gameover"));
      return;
    }
    this.el.dataset.winner = end.winner;
    setText(this.focusEl, t(`over.${end.winner}` as Key));
    setText(this.reason, t(`over.reason.${end.reason}` as Key));
    if (end.reason === "impostor_guessed" && room.guess?.correct) {
      const who = this.ctx.player(room.guess.by)?.name ?? "?";
      setText(this.reason, t("guess.right", { name: who, word: room.guess.prompt ?? "" }));
    }
    const myRole = end.roles.find((r) => r.id === room.me.id)?.role;
    this.mine.hidden = !myRole || end.winner === "none";
    if (myRole && end.winner !== "none") {
      const won = (end.winner === "crew") === (myRole === "crew");
      setText(this.mine, t(won ? "over.youWon" : "over.youLost"));
      this.mine.dataset.won = String(won);
    }
    this.celebrate(end.winner);

    const byId = new Map(end.roles.map((r) => [r.id, r]));
    // players who left / timed out mid-game are no longer in room.players: show them from the
    // last known view so the reveal never hides an impostor who quit.
    const present = new Set(room.players.map((p) => p.id));
    const gone: PlayerView[] = [];
    for (const r of end.roles) {
      if (present.has(r.id)) continue;
      const k = this.ctx.knownPlayer(r.id);
      if (k) gone.push({ ...k, alive: false, connected: false });
    }
    const everyone = [...room.players, ...gone];
    const ordered = everyone.filter((p) => byId.has(p.id)).sort((a, b) => {
      const ra = byId.get(a.id)?.role === "impostor" ? 0 : 1;
      const rb = byId.get(b.id)?.role === "impostor" ? 0 : 1;
      return ra - rb || a.slot - b.slot;
    });
    this.roles.replaceChildren(
      ...ordered.map((p, i) => {
        const r = byId.get(p.id);
        const imp = r?.role === "impostor";
        const av = playerAvatar(p, "l", p.id);
        av.classList.toggle("is-dead", !p.alive);
        const li = h(
          "li",
          { class: `role-card${imp ? " is-imp" : ""}${p.id === room.me.id ? " is-me" : ""}` },
          av,
          h("span", { class: "role-card-name", text: p.id === room.me.id ? `${p.name} (${t("lobby.you")})` : p.name }),
          rolePill(imp ? "impostor" : "crew", "s"),
          h(
            "span",
            { class: "role-card-tags" },
            r?.twin ? h("span", { class: "tag tag--twin", text: t("over.twin") }) : null,
            r?.infected ? h("span", { class: "tag tag--inf", text: t("over.infected") }) : null,
            !p.alive ? h("span", { class: "tag tag--off", text: t("over.dead") }) : null,
          ),
        );
        setVar(li, "--i", String(i));
        return li;
      }),
    );

    // awards (servers without awards send none: that step is skipped)
    const awards = (end.awards ?? []).filter((a) => a && a.id in AWARD_ICON);
    const find = (id: string) => everyone.find((p) => p.id === id) ?? this.ctx.knownPlayer(id);
    this.awards.replaceChildren(
      ...awards.map((a, i) => {
        const p = find(a.player);
        const li = h(
          "li",
          { class: `award award--${a.id}` },
          h("span", { class: "award-ic", "aria-hidden": "true" }, icon(AWARD_ICON[a.id])),
          playerAvatar(p, "xl", a.player),
          h("h3", { class: "award-title", text: t(`award.${a.id}` as Key) }),
          h("p", { class: "award-name", text: p?.name ?? "?" }),
          h("p", { class: "award-value", text: awardValue(a) }),
        );
        setVar(li, "--i", String(i));
        return li;
      }),
    );
    this.hasAwards = awards.length > 0;
    this.restep();

    this.rounds.replaceChildren(
      ...end.rounds.map((r) =>
        h(
          "li",
          { class: "over-round" },
          h("span", { class: "over-round-n", text: t("over.round", { n: formatNum(r.round) }) }),
          h("span", { class: "over-prompt", text: r.prompt }),
          h("span", { class: "over-cat", text: r.category }),
          r.twinPrompt ? h("span", { class: "over-twin", text: t("over.twinPrompt", { p: r.twinPrompt }) }) : null,
        ),
      ),
    );
    const slotRole = new Map<number, Role>();
    for (const p of everyone) {
      const r = byId.get(p.id);
      if (r) slotRole.set(p.slot, r.role);
    }
    this.replay.roleBySlot = (slot) => slotRole.get(slot);
    this.replay.setRounds(end.rounds.map((r) => r.round));
    this.ctx.say(`${this.focusEl.textContent ?? ""}. ${this.reason.textContent ?? ""}`);
  }

  destroy(): void {
    if (this.auto) clearTimeout(this.auto);
    this.offReward();
    this.rewardsPanel.destroy();
    this.stampsPanel.destroy();
    this.replay.destroy();
  }
}
