// Canvas tiles: a <canvas> rendered by CanvasView from a BoardModel of the shared CanvasModel.
// Tiles survive state updates; sync() re-attaches only if the model replaced the board (reset).
import { h, setText } from "./dom";
import { icon } from "./icons";
import { CanvasView } from "../canvas/view";
import type { BoardModel } from "../canvas/model";
import { t } from "../i18n";
import type { Cos, PlayerView, Role } from "../net/types";
import { setFrame, tipEl } from "./cosmetics";
import { playerAvatar, syncPlayerAvatar } from "./myavatar";
import { rolePill } from "./pills";

/** Where a tile gets its board from (live CanvasModel or a ReplayPlayer's model). */
export type BoardSource = (slot: number) => BoardModel;

export class BoardTile {
  readonly el: HTMLElement;
  readonly canvas: HTMLCanvasElement;
  private view: CanvasView;
  private nameEl: HTMLElement;
  private tagEl: HTMLElement;
  private av: HTMLElement | null = null;
  private roleSlot: HTMLElement;
  private role: Role | undefined;
  private board: BoardModel;
  private paperEl: HTMLElement;
  private pen = "";

  constructor(
    private source: BoardSource,
    readonly slot: number,
    opts: { name: string; onOpen?: (tile: BoardTile) => void; className?: string; player?: PlayerView },
  ) {
    this.canvas = h("canvas", { class: "board-canvas", "aria-hidden": "true" });
    this.nameEl = h("span", { class: "tile-name", text: opts.name });
    this.tagEl = h("span", { class: "tile-tag" });
    this.roleSlot = h("span", { class: "tile-role" });
    if (opts.player) this.av = playerAvatar(opts.player, "xs");
    const frame = h("div", { class: "tile-paper" }, this.canvas, this.roleSlot);
    this.paperEl = frame;
    if (opts.onOpen) {
      const btn = h(
        "button",
        { class: `tile ${opts.className ?? ""}`, type: "button", "aria-label": t("draw.enlarge", { name: opts.name }) },
        frame,
        h("span", { class: "tile-label" }, this.av, this.nameEl, this.tagEl),
      );
      btn.addEventListener("click", () => opts.onOpen?.(this));
      this.el = btn;
    } else {
      this.el = h(
        "figure",
        { class: `tile ${opts.className ?? ""}` },
        frame,
        h("figcaption", { class: "tile-label" }, this.av, this.nameEl, this.tagEl),
      );
    }
    this.board = source(slot);
    this.view = new CanvasView(this.canvas, this.board);
  }

  get name(): string {
    return this.nameEl.textContent ?? "";
  }

  setName(name: string): void {
    setText(this.nameEl, name);
    if (this.el instanceof HTMLButtonElement) this.el.setAttribute("aria-label", t("draw.enlarge", { name }));
  }

  setTag(text: string, cls = ""): void {
    setText(this.tagEl, text);
    this.tagEl.className = `tile-tag ${cls}`;
    this.tagEl.hidden = !text;
  }

  /** Keep the avatar in step with the player (seed changes, death). */
  setPlayer(p: PlayerView, dead = false): void {
    if (this.av) syncPlayerAvatar(this.av, p, { dead });
  }

  /** Owner's cosmetics: paper, frame and (live boards only) the pen tip. */
  setCos(cos: Cos | undefined, live = false): void {
    this.view.setPaper(cos?.paper);
    setFrame(this.el, cos);
    const pen = live ? (cos?.pen ?? "") : "";
    if (pen === this.pen) return;
    this.pen = pen;
    this.paperEl.querySelector(".pen-tip")?.remove();
    const tip = tipEl(live ? cos : undefined);
    if (tip) this.paperEl.appendChild(tip);
    this.view.setTip(tip);
  }

  /** A CREW / IMPOSTOR pill on the paper (gameover replay, fellow impostors). */
  setRole(role: Role | undefined): void {
    if (role === this.role) return;
    this.role = role;
    this.roleSlot.replaceChildren(...(role ? [rolePill(role, "s")] : []));
  }

  /** Re-attach if the model replaced this slot's board (model reset). Cheap; call on every update. */
  sync(): void {
    const b = this.source(this.slot);
    if (b !== this.board) {
      this.board = b;
      this.view.attach(b);
    }
  }

  destroy(): void {
    this.view.destroy();
    this.el.remove();
  }
}

/** Temporary enlarged view of a board (modal <dialog>, Esc / backdrop / button closes). */
export class Loupe {
  private dlg: HTMLDialogElement;
  private canvas: HTMLCanvasElement;
  private title: HTMLElement;
  private view: CanvasView | undefined;
  private slot = -1;
  private board: BoardModel | undefined;

  constructor(private source: BoardSource) {
    this.canvas = h("canvas", { class: "board-canvas" });
    this.title = h("h2", { class: "loupe-title" });
    const close = h("button", { class: "btn btn--icon loupe-x", type: "button", "aria-label": t("draw.close") }, icon("close"));
    this.dlg = h(
      "dialog",
      { class: "loupe" },
      h("div", { class: "loupe-head" }, this.title, close),
      h("div", { class: "tile-paper loupe-paper" }, this.canvas),
    );
    close.addEventListener("click", () => this.close());
    this.dlg.addEventListener("click", (e) => {
      if (e.target === this.dlg) this.close();
    });
    this.dlg.addEventListener("close", () => {
      this.view?.destroy();
      this.view = undefined;
    });
    document.body.appendChild(this.dlg);
  }

  open(slot: number, name: string, cos?: Cos): void {
    this.slot = slot;
    this.title.textContent = name;
    this.view?.destroy();
    if (!this.dlg.open) this.dlg.showModal();
    this.board = this.source(slot);
    this.view = new CanvasView(this.canvas, this.board);
    this.view.setPaper(cos?.paper);
  }

  sync(): void {
    if (!this.view) return;
    const b = this.source(this.slot);
    if (b !== this.board) {
      this.board = b;
      this.view.attach(b);
    }
  }

  close(): void {
    if (this.dlg.open) this.dlg.close();
  }

  destroy(): void {
    this.close();
    this.view?.destroy();
    this.dlg.remove();
  }
}
