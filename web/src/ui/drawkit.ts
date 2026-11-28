// Drawing kit: my drawable board (CanvasView + DrawInput kept in sync with me.canDraw),
// the tool bar, and the always-visible prompt / hint banner.
import type { RoomView } from "../net/types";
import { CanvasView } from "../canvas/view";
import { DrawInput } from "../canvas/input";
import type { BoardModel } from "../canvas/model";
import { PALETTE } from "../canvas/palette";
import { confirmTwice, h, setText, setVar } from "./dom";
import { icon } from "./icons";
import { t, formatNum } from "../i18n";
import { myStatus, type Ctx } from "./ctx";

/** Tool choice survives screens and rounds. */
const tool = { color: 1, size: 1, eraser: false };
const ERASER_SIZE = 3;

/** A canvas I can draw on. Recreates DrawInput if the model replaced the board. */
export class MyBoard {
  readonly el: HTMLElement;
  readonly canvas: HTMLCanvasElement;
  private view: CanvasView;
  private input: DrawInput | undefined;
  private board: BoardModel;
  private enabled = false;
  private drawable: boolean;

  constructor(private ctx: Ctx, private canvasSlot: number, private mySlot: number, drawable: boolean, label: string) {
    this.drawable = drawable;
    this.canvas = h("canvas", { class: "board-canvas board-canvas--mine", "aria-label": label, role: "img" });
    this.el = h("div", { class: "tile-paper my-paper" }, this.canvas);
    this.board = ctx.model.board(canvasSlot);
    this.view = new CanvasView(this.canvas, this.board);
    if (drawable) this.makeInput();
    // stop page scroll / pull-to-refresh / text selection while a finger is on the canvas
    const block = (e: TouchEvent) => {
      if (this.enabled) e.preventDefault();
    };
    this.canvas.addEventListener("touchstart", block, { passive: false });
    this.canvas.addEventListener("touchmove", block, { passive: false });
    this.canvas.addEventListener("contextmenu", (e) => e.preventDefault());
  }

  private makeInput(): void {
    this.input?.destroy();
    this.input = new DrawInput(this.canvas, this.board, { slot: this.mySlot, send: (b) => this.ctx.sendBinary(b) });
    this.applyTool();
    this.input.enabled = this.enabled;
  }

  applyTool(): void {
    if (!this.input) return;
    this.input.color = tool.eraser ? 0 : tool.color;
    this.input.size = tool.eraser ? ERASER_SIZE : tool.size;
    this.el.dataset.tool = tool.eraser ? "eraser" : "pen";
  }

  sync(room: RoomView): void {
    const b = this.ctx.model.board(this.canvasSlot);
    if (b !== this.board) {
      this.board = b;
      this.view.attach(b);
      if (this.drawable) this.makeInput();
    }
    this.mySlot = room.me.slot;
    this.enabled = this.drawable && room.me.canDraw;
    if (this.input && this.input.enabled !== this.enabled) this.input.enabled = this.enabled;
    this.el.classList.toggle("is-live", this.enabled);
  }

  undo(): void {
    this.input?.undo();
  }
  clear(): void {
    this.input?.clear();
  }

  destroy(): void {
    this.input?.destroy();
    this.view.destroy();
  }
}

/** Palette (index 0 is the eraser tool), three sizes, undo, optional clear. */
export class Toolbar {
  readonly el: HTMLElement;
  private swatches: HTMLButtonElement[] = [];
  private sizes: HTMLButtonElement[] = [];
  private eraser: HTMLButtonElement;
  private disabled = false;

  constructor(private board: MyBoard, opts: { clear: boolean }) {
    const pal = h("div", { class: "palette", role: "group", "aria-label": t("draw.colors") });
    for (let i = 1; i < PALETTE.length; i++) {
      const sw = h("button", { class: "swatch", type: "button", "aria-label": t("draw.color", { n: formatNum(i) }), "aria-pressed": "false" });
      setVar(sw, "--sw", PALETTE[i] ?? "#000");
      sw.addEventListener("click", () => {
        tool.color = i;
        tool.eraser = false;
        this.refresh();
      });
      this.swatches[i] = sw;
      pal.appendChild(sw);
    }
    this.eraser = h("button", { class: "tool tool--eraser", type: "button", "aria-pressed": "false", "aria-label": t("draw.eraser"), title: t("draw.eraser") }, icon("eraser"));
    this.eraser.addEventListener("click", () => {
      tool.eraser = !tool.eraser;
      this.refresh();
    });
    pal.prepend(this.eraser);
    const sizes = h("div", { class: "sizes", role: "group", "aria-label": t("draw.sizes") });
    for (let i = 0; i < 3; i++) {
      const b = h(
        "button",
        { class: `tool tool--size size-${i}`, type: "button", "aria-pressed": "false", "aria-label": t(`draw.size.${i}` as "draw.size.0"), title: t(`draw.size.${i}` as "draw.size.0") },
        h("span", { class: "size-dot", "aria-hidden": "true" }),
      );
      b.addEventListener("click", () => {
        tool.size = i;
        tool.eraser = false;
        this.refresh();
      });
      this.sizes.push(b);
      sizes.appendChild(b);
    }
    const undo = h("button", { class: "tool", type: "button", "aria-label": t("draw.undo"), title: t("draw.undo") }, icon("undo"));
    undo.addEventListener("click", () => board.undo());
    let clear: HTMLButtonElement | null = null;
    if (opts.clear) {
      clear = h("button", { class: "tool tool--clear", type: "button", "aria-label": t("draw.clear"), title: t("draw.clear") }, icon("trash"));
      confirmTwice(clear, () => t("draw.clearConfirm"), () => board.clear());
    }
    this.el = h("div", { class: "toolbar", role: "toolbar", "aria-label": t("draw.tools") }, pal, h("div", { class: "toolbar-row" }, sizes, h("span", { class: "toolbar-gap" }), undo, clear));
    // keyboard shortcuts while the board is on screen: Ctrl/Cmd+Z = undo, E = eraser
    this.onKey = (e: KeyboardEvent) => {
      if (this.disabled) return;
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA")) return;
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "z") {
        e.preventDefault();
        board.undo();
      } else if (!e.ctrlKey && !e.metaKey && !e.altKey && e.key.toLowerCase() === "e") {
        tool.eraser = !tool.eraser;
        this.refresh();
      }
    };
    document.addEventListener("keydown", this.onKey);
    this.refresh();
  }
  private onKey: (e: KeyboardEvent) => void;

  setDisabled(d: boolean): void {
    this.disabled = d;
    this.el.classList.toggle("is-disabled", d);
  }

  private refresh(): void {
    this.swatches.forEach((sw, i) => sw?.setAttribute("aria-pressed", String(!tool.eraser && tool.color === i)));
    this.sizes.forEach((b, i) => b.setAttribute("aria-pressed", String(!tool.eraser && tool.size === i)));
    this.eraser.setAttribute("aria-pressed", String(tool.eraser));
    setVar(this.el, "--ink", PALETTE[tool.color] ?? "#000");
    this.board.applyTool();
  }

  destroy(): void {
    document.removeEventListener("keydown", this.onKey);
  }
}

/** "Draw: prompt" for crew, "Hint: N____ e____" for impostors, a watcher line otherwise. */
export class PromptBanner {
  readonly el: HTMLElement;
  private label: HTMLElement;
  private text: HTMLElement;
  private cat: HTMLElement;

  constructor() {
    this.label = h("span", { class: "pb-label" });
    this.text = h("span", { class: "pb-text" });
    this.cat = h("span", { class: "pb-cat" });
    this.el = h("div", { class: "prompt-banner" }, this.label, this.text, this.cat);
  }

  update(room: RoomView): void {
    const st = myStatus(room);
    this.el.dataset.role = st;
    if (st === "crew") {
      setText(this.label, t("draw.prompt"));
      setText(this.text, room.me.prompt ?? "");
    } else if (st === "impostor") {
      setText(this.label, t("draw.hint"));
      setText(this.text, room.me.hint || room.me.category || "");
    } else {
      setText(this.label, "");
      setText(this.text, t("draw.watching"));
    }
    this.label.hidden = !this.label.textContent;
    const showCat = !!room.me.category && !(st === "impostor" && !room.me.hint);
    this.cat.hidden = !showCat;
    if (showCat) setText(this.cat, room.me.category ?? "");
  }
}
