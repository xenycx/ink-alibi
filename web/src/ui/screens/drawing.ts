// Drawing (Classic / Twins / Infection): my board + tools, and a live wall of everyone else.
// Canvases persist for the whole phase; tiles are added/removed as players live or die.
import { BLIND_SEC, DELAY_SEC, type RoomView } from "../../net/types";
import { h, setText } from "../dom";
import { t, tn, formatNum } from "../../i18n";
import { BoardTile, Loupe } from "../boards";
import { MyBoard, PromptBanner, Toolbar } from "../drawkit";
import { isAliveMe, type Ctx, type Screen } from "../ctx";

export class DrawingScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private banner = new PromptBanner();
  private mine: MyBoard | undefined;
  private tools: Toolbar | undefined;
  private mineWrap: HTMLElement;
  private wall: HTMLElement;
  private wallHead: HTMLElement;
  private wallCount: HTMLElement;
  private tiles = new Map<string, BoardTile>();
  private loupe: Loupe;
  private alive: boolean | undefined;
  private fog: HTMLElement;
  private fogTimer: ReturnType<typeof setInterval>;

  constructor(private ctx: Ctx) {
    // anti-copy note above the wall: blind start countdown, "every 5 s", or "at voting"
    this.fog = h("p", { class: "wall-fog", role: "status", hidden: true });
    this.fogTimer = setInterval(() => this.paintFog(), 500);
    this.focusEl = h("h1", { class: "sr-only", tabindex: -1, text: t("phase.drawing") });
    this.mineWrap = h("div", { class: "mine" });
    this.wallCount = h("span", { class: "sheet-count" });
    this.wallHead = h("h2", { class: "wall-h" }, h("span", { text: t("draw.others") }), this.wallCount);
    this.wall = h("div", { class: "wall" });
    this.loupe = new Loupe((slot) => ctx.model.board(slot));
    this.el = h(
      "section",
      { class: "drawing" },
      this.focusEl,
      h("div", { class: "draw-top" }, this.banner.el),
      h("div", { class: "draw-body" }, this.mineWrap, h("section", { class: "wall-wrap", "aria-label": t("draw.others") }, this.wallHead, this.fog, this.wall)),
    );
  }

  /** The visibility note; the server holds the strokes back, this only explains it. */
  private paintFog(): void {
    let room: RoomView;
    try {
      room = this.ctx.room();
    } catch {
      return;
    }
    const s = room.settings;
    const watching = !isAliveMe(room) || room.phase !== "drawing";
    let text = "";
    let mode = s.visibility ?? "live";
    if (watching) mode = "live";
    if (mode === "blind") {
      const start = room.deadline - s.drawSec * 1000;
      const left = Math.ceil((start + BLIND_SEC * 1000 - this.ctx.now()) / 1000);
      if (left > 0) text = t("draw.fog.blind", { s: formatNum(left) });
      else mode = "live";
    } else if (mode === "delayed") text = t("draw.fog.delayed", { s: formatNum(DELAY_SEC) });
    else if (mode === "hidden") text = t("draw.fog.hidden");
    this.fog.hidden = !text;
    if (text && this.fog.textContent !== text) setText(this.fog, text);
    this.wall.dataset.fog = mode === "live" ? "" : mode;
    this.wall.classList.toggle("is-blurred", !!s.blur && !watching);
  }

  update(room: RoomView): void {
    this.banner.update(room);
    const alive = isAliveMe(room);
    if (alive !== this.alive) {
      this.alive = alive;
      this.tools?.destroy();
      this.mine?.destroy();
      this.mine = undefined;
      this.tools = undefined;
      this.mineWrap.replaceChildren();
      if (alive) {
        this.mine = new MyBoard(this.ctx, room.me.slot, room.me.slot, true, t("draw.mine"));
        this.tools = new Toolbar(this.mine, { clear: true });
        this.mineWrap.append(this.mine.el, this.tools.el);
      }
      this.el.classList.toggle("is-watching", !alive);
    }
    this.mine?.sync(room);
    this.tools?.setDisabled(!room.me.canDraw);

    // wall: every other alive player
    const others = room.players.filter((p) => p.alive && !p.spectator && p.id !== room.me.id);
    const seen = new Set<string>();
    let prev: Element | null = null;
    for (const p of others) {
      seen.add(p.id);
      let tile = this.tiles.get(p.id);
      if (!tile) {
        tile = new BoardTile((s) => this.ctx.model.board(s), p.slot, {
          name: p.name,
          player: p,
          onOpen: (tl) => this.loupe.open(tl.slot, tl.name, this.ctx.player(p.id)?.cos),
        });
        this.tiles.set(p.id, tile);
      }
      tile.setName(p.name);
      tile.setPlayer(p);
      tile.setCos(p.cos, true);
      // impostors see their teammates marked; nobody else gets a role on the wall
      tile.setRole(room.me.role === "impostor" && p.role === "impostor" ? "impostor" : undefined);
      tile.el.classList.toggle("is-off", !p.connected);
      tile.sync();
      const want: Element | null = prev ? prev.nextElementSibling : this.wall.firstElementChild;
      if (want !== tile.el) this.wall.insertBefore(tile.el, want);
      prev = tile.el;
    }
    for (const [id, tile] of this.tiles) {
      if (!seen.has(id)) {
        tile.destroy();
        this.tiles.delete(id);
      }
    }
    setText(this.wallCount, tn("count.players", others.length));
    this.wall.dataset.n = String(Math.min(others.length, 30));
    this.el.classList.toggle("is-crowded", others.length > 8);
    this.loupe.sync();
    this.paintFog();
  }

  destroy(): void {
    clearInterval(this.fogTimer);
    this.tools?.destroy();
    this.mine?.destroy();
    for (const tile of this.tiles.values()) tile.destroy();
    this.loupe.destroy();
  }
}
