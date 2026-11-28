// One Canvas drawing: one shared board (canvas 255), turn indicator with per-turn countdown and
// the upcoming order (learned as turns pass — TurnView only names the current drawer).
import type { RoomView } from "../../net/types";
import { h, setText } from "../dom";
import { icon } from "../icons";
import { t, formatNum } from "../../i18n";
import { Countdown } from "../timer";
import { MyBoard, PromptBanner, Toolbar } from "../drawkit";
import { isAliveMe, type Ctx, type Screen } from "../ctx";
import { playerAvatar, syncPlayerAvatar } from "../myavatar";

export const SHARED = 255;

export class OneCanvasScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private banner = new PromptBanner();
  private whoAv: HTMLElement;
  private turnCd: Countdown;
  private board: MyBoard | undefined;
  private tools: Toolbar | undefined;
  private boardWrap: HTMLElement;
  private who: HTMLElement;
  private count: HTMLElement;
  private next: HTMLOListElement;
  private turnBox: HTMLElement;
  private order: string[] = [];
  private round = -1;
  private alive: boolean | undefined;
  private lastTurnId = "";

  constructor(private ctx: Ctx) {
    this.turnCd = new Countdown({ now: ctx.now, variant: "inline" });
    this.whoAv = playerAvatar(undefined, "m");
    this.focusEl = h("h1", { class: "sr-only", tabindex: -1, text: t("draw.shared") });
    this.who = h("p", { class: "turn-who", "aria-live": "polite" });
    this.count = h("p", { class: "turn-count" });
    this.next = h("ol", { class: "turn-next", "aria-label": t("draw.upNext") });
    this.turnBox = h(
      "div",
      { class: "turn" },
      h("div", { class: "turn-main" }, this.whoAv, this.who, h("span", { class: "turn-clock" }, icon("brush"), this.turnCd.el)),
      h("div", { class: "turn-meta" }, this.count, this.next),
    );
    this.boardWrap = h("div", { class: "shared" });
    this.el = h(
      "section",
      { class: "drawing drawing--one" },
      this.focusEl,
      h("div", { class: "draw-top" }, this.banner.el),
      this.turnBox,
      this.boardWrap,
    );
  }

  update(room: RoomView): void {
    this.banner.update(room);
    if (room.round !== this.round) {
      this.round = room.round;
      this.order = [];
    }
    const alive = isAliveMe(room);
    if (alive !== this.alive || !this.board) {
      this.alive = alive;
      this.tools?.destroy();
      this.board?.destroy();
      this.board = new MyBoard(this.ctx, SHARED, room.me.slot, alive, t("draw.shared"));
      this.tools = alive ? new Toolbar(this.board, { clear: false }) : undefined;
      this.boardWrap.replaceChildren(this.board.el, this.tools?.el ?? h("p", { class: "watch-note", text: t("draw.watching") }));
    }
    this.board.sync(room);
    this.tools?.setDisabled(!room.me.canDraw);

    const turn = room.turn;
    this.turnBox.hidden = !turn;
    if (!turn) return;
    const lap = Math.max(1, Math.round(turn.total / Math.max(1, room.settings.laps)));
    if (turn.order?.length) this.order = [...turn.order];
    else this.order[turn.index % lap] = turn.id;
    const mine = turn.id === room.me.id;
    this.turnBox.classList.toggle("is-mine", mine);
    const drawer = this.ctx.player(turn.id);
    const name = drawer?.name ?? "?";
    syncPlayerAvatar(this.whoAv, drawer);
    setText(this.who, mine ? t("draw.turnYou") : t("draw.turnOther", { name }));
    setText(this.count, t("draw.turnCount", { i: formatNum(turn.index + 1), n: formatNum(turn.total) }));
    this.turnCd.set(turn.deadline, room.settings.turnSec * 1000);
    if (turn.id !== this.lastTurnId) {
      this.lastTurnId = turn.id;
      if (mine && "vibrate" in navigator) navigator.vibrate?.(60);
    }
    const upcoming: HTMLElement[] = [];
    for (let k = 1; k <= 4 && turn.index + k < turn.total; k++) {
      const id = this.order[(turn.index + k) % lap];
      if (!id) break;
      const p = this.ctx.player(id);
      upcoming.push(
        h("li", { class: `turn-chip${id === room.me.id ? " is-me" : ""}` }, playerAvatar(p, "xs", id), h("span", { text: id === room.me.id ? t("hdr.you") : (p?.name ?? "?") })),
      );
    }
    this.next.replaceChildren(...upcoming);
    this.next.hidden = upcoming.length === 0;
  }

  destroy(): void {
    this.turnCd.destroy();
    this.tools?.destroy();
    this.board?.destroy();
  }
}
