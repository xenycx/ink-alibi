// Voting: every alive player's final drawing as a vote card (a real <button>). My vote is
// stamped; changing is allowed until the deadline. Skip button, progress and countdown.
import type { RoomView } from "../../net/types";
import { h, setText } from "../dom";
import { icon } from "../icons";
import { t, formatNum } from "../../i18n";
import { sound } from "../../audio";
import { playerAvatar, syncPlayerAvatar } from "../myavatar";
import { CanvasView } from "../../canvas/view";
import type { BoardModel } from "../../canvas/model";
import { Loupe } from "../boards";
import { isAliveMe, type Ctx, type Screen } from "../ctx";
import { SHARED } from "./onecanvas";
import { setFrame } from "../cosmetics";
import { floatSticker, reactButton } from "../react";

interface Card {
  li: HTMLLIElement;
  btn: HTMLButtonElement;
  name: HTMLElement;
  av: HTMLElement;
  view: CanvasView | undefined;
  board: BoardModel | undefined;
  slot: number;
  react: HTMLElement | undefined;
}

export class VotingScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private progress: HTMLElement;
  private bar: HTMLElement;
  private grid: HTMLUListElement;
  private cards = new Map<string, Card>();
  private skip: HTMLButtonElement;
  private skipBar: HTMLButtonElement;
  private status: HTMLElement;
  private shared: HTMLElement | undefined;
  private sharedView: CanvasView | undefined;
  private sharedBoard: BoardModel | undefined;
  private loupe: Loupe;
  private pending: string | undefined;
  private one = false;
  private offReact: () => void;
  private offError: () => void;

  constructor(private ctx: Ctx) {
    // a rejected vote (target left, phase ended) must not leave my local pick highlighted
    this.offError = ctx.onError(() => {
      if (this.pending === undefined) return;
      this.pending = undefined;
      this.update(ctx.room());
    });
    this.offReact = ctx.onReact((r) => {
      const c = this.cards.get(r.target);
      if (c) floatSticker(c.li, r.sticker);
    });
    this.focusEl = h("h1", { class: "screen-h", tabindex: -1, text: t("vote.title") });
    this.progress = h("p", { class: "vote-progress", "aria-live": "polite" });
    this.bar = h("span", { class: "vote-meter-fill" });
    this.grid = h("ul", { class: "vote-grid" });
    this.skip = h("button", { class: "btn btn--ink vote-skip", type: "button", "aria-pressed": "false" }, icon("skip"), h("span", { text: t("vote.skip") }));
    this.skip.addEventListener("click", () => this.vote("skip"));
    // big rooms on phones: Skip rides in the sticky turnout bar so it never scrolls away
    this.skipBar = h("button", { class: "btn btn--dark btn--small vote-skip vote-skip--bar", type: "button", "aria-pressed": "false" }, icon("skip"), h("span", { text: t("vote.skip") }));
    this.skipBar.addEventListener("click", () => this.vote("skip"));
    this.status = h("p", { class: "vote-status" });
    this.loupe = new Loupe((slot) => ctx.model.board(slot));
    this.el = h(
      "section",
      { class: "voting" },
      h(
        "header",
        { class: "screen-head" },
        h("div", { class: "screen-head-text" }, this.focusEl, h("p", { class: "screen-sub", text: t("vote.help") })),
      ),
      // time + turnout travel together; in big rooms on phones this bar sticks under the header
      h("div", { class: "vote-bar" }, h("div", { class: "vote-meter" }, h("span", { class: "vote-meter-track", "aria-hidden": "true" }, this.bar), this.progress), this.skipBar),
      this.grid,
      h("div", { class: "vote-foot" }, this.skip, this.status),
    );
  }

  private vote(target: string): void {
    const room = this.ctx.room();
    if (!isAliveMe(room) || room.phase !== "voting") return;
    if (target !== (this.pending ?? room.me.vote)) sound.play("vote");
    this.pending = target;
    this.ctx.send({ t: "vote", target });
    this.paintVote(room);
  }

  update(room: RoomView): void {
    const v = room.votes;
    if (v) {
      setText(this.progress, t("vote.progress", { cast: formatNum(v.cast), eligible: formatNum(v.eligible) }));
      this.bar.style.setProperty("--p", String(v.eligible ? v.cast / v.eligible : 0));
    }
    this.one = room.settings.mode === "onecanvas";
    if (this.one && !this.shared) {
      const canvas = h("canvas", { class: "board-canvas", role: "img", "aria-label": t("draw.shared") });
      this.shared = h("div", { class: "tile-paper vote-shared" }, canvas);
      this.sharedBoard = this.ctx.model.board(SHARED);
      this.sharedView = new CanvasView(canvas, this.sharedBoard);
      this.grid.before(this.shared);
      this.el.classList.add("voting--one");
    }
    if (this.sharedView) {
      const b = this.ctx.model.board(SHARED);
      if (b !== this.sharedBoard) {
        this.sharedBoard = b;
        this.sharedView.attach(b);
      }
    }

    const canVote = isAliveMe(room);
    const targets = room.players.filter((p) => p.alive && !p.spectator);
    const seen = new Set<string>();
    let prev: Element | null = null;
    for (const p of targets) {
      seen.add(p.id);
      let c = this.cards.get(p.id);
      if (!c) {
        c = this.makeCard(p.id, p.slot);
        c.av.dataset.pid = p.id;
        this.cards.set(p.id, c);
      }
      const self = p.id === room.me.id;
      setText(c.name, self ? `${p.name} (${t("lobby.you")})` : p.name);
      syncPlayerAvatar(c.av, p);
      c.btn.disabled = !canVote || self;
      c.btn.setAttribute("aria-label", (self ? t("vote.self") : t("vote.for", { name: p.name })) + (p.voted ? `. ${t("vote.voted")}` : ""));
      c.li.classList.toggle("has-voted", !!p.voted);
      c.li.classList.toggle("is-self", self);
      c.li.classList.toggle("is-off", !p.connected);
      c.view?.setPaper(p.cos?.paper);
      setFrame(c.li, p.cos);
      if (c.react) c.react.hidden = !canVote || self;
      if (c.view) {
        const b = this.ctx.model.board(c.slot);
        if (b !== c.board) {
          c.board = b;
          c.view.attach(b);
        }
      }
      const want: Element | null = prev ? prev.nextElementSibling : this.grid.firstElementChild;
      if (want !== c.li) this.grid.insertBefore(c.li, want);
      prev = c.li;
    }
    for (const [id, c] of this.cards) {
      if (!seen.has(id)) {
        c.view?.destroy();
        c.li.remove();
        this.cards.delete(id);
      }
    }
    // big rooms: denser grid on phones, sticky timer + progress (mirrors drawing.ts)
    this.el.classList.toggle("is-crowded", targets.length > 12);
    // few drawings on a wide screen: a balanced grid of big tiles instead of one thin row
    const n = targets.length;
    const cols = n <= 4 ? n : n <= 6 ? 3 : n <= 8 ? 4 : 0;
    if (cols && !this.one) this.grid.dataset.cols = String(cols);
    else delete this.grid.dataset.cols;
    this.skip.disabled = !canVote;
    this.skipBar.disabled = !canVote;
    if (room.me.vote !== undefined && room.me.vote === this.pending) this.pending = undefined;
    this.paintVote(room);
    this.status.hidden = canVote;
    if (!canVote) setText(this.status, t("vote.watch"));
    this.loupe.sync();
  }

  private paintVote(room: RoomView): void {
    const mine = this.pending ?? room.me.vote;
    for (const [id, c] of this.cards) {
      const on = mine === id;
      c.li.classList.toggle("is-mine", on);
      c.btn.setAttribute("aria-pressed", String(on));
    }
    for (const b of [this.skip, this.skipBar]) {
      b.setAttribute("aria-pressed", String(mine === "skip"));
      b.classList.toggle("is-mine", mine === "skip");
    }
  }

  private makeCard(id: string, slot: number): Card {
    const name = h("span", { class: "vote-name" });
    const av = playerAvatar(this.ctx.player(id), "s", id);
    const stamp = h("span", { class: "vote-stamp", "aria-hidden": "true" }, icon("check"), h("span", { text: t("vote.yourVote") }));
    // an icon, not a word: the text label truncated long (Georgian) names on the card
    const voted = h("span", { class: "vote-voted", role: "img", "aria-label": t("vote.voted"), title: t("vote.voted") }, icon("check"));
    let view: CanvasView | undefined;
    let board: BoardModel | undefined;
    let paper: HTMLElement | null = null;
    if (!this.one) {
      const canvas = h("canvas", { class: "board-canvas", "aria-hidden": "true" });
      paper = h("span", { class: "tile-paper" }, canvas);
      board = this.ctx.model.board(slot);
      view = new CanvasView(canvas, board);
    }
    const btn = h("button", { class: "vote-card", type: "button", "aria-pressed": "false" }, paper, h("span", { class: "vote-label" }, av, name, voted), stamp);
    btn.addEventListener("click", () => this.vote(id));
    const zoom = this.one ? null : h("button", { class: "btn btn--icon vote-zoom", type: "button", "aria-label": t("draw.enlarge", { name: this.ctx.player(id)?.name ?? "" }) }, icon("expand"));
    zoom?.addEventListener("click", () => this.loupe.open(slot, this.ctx.player(id)?.name ?? ""));
    const react = reactButton(this.ctx.player(id)?.name ?? "", (sticker) => this.ctx.send({ t: "react", target: id, sticker }));
    const li = h("li", { class: "vote-item" }, btn, zoom, react);
    return { li, btn, name, av, view, board, slot, react };
  }

  destroy(): void {
    this.offReact();
    this.offError();
    this.sharedView?.destroy();
    for (const c of this.cards.values()) c.view?.destroy();
    this.loupe.destroy();
  }
}
