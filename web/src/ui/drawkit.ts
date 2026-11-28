// Drawing kit: my drawable board (CanvasView + DrawInput kept in sync with me.canDraw),
// the tool bar, and the always-visible prompt / hint banner.
import type { RoomView } from "../net/types";
import { CanvasView } from "../canvas/view";
import { DrawInput } from "../canvas/input";
import type { DrawTool } from "../canvas/shapes";
import type { BoardModel } from "../canvas/model";
import { PALETTE, blockIndices } from "../canvas/palette";
import { setFrame } from "./cosmetics";
import { confirmTwice, h, setText, setVar } from "./dom";
import { icon, type IconName } from "./icons";
import { t, formatNum } from "../i18n";
import { myStatus, type Ctx } from "./ctx";

/** Tool choice survives screens and rounds. The eraser always draws freehand. */
const tool: { color: number; size: number; eraser: boolean; shape: DrawTool } = { color: 1, size: 1, eraser: false, shape: "pen" };
const ERASER_SIZE = 3;

/** Draw tools in picker order, with their icon and desktop shortcut key. */
const TOOLS: readonly { id: DrawTool; icon: IconName; key: string }[] = [
  { id: "pen", icon: "pen", key: "P" },
  { id: "line", icon: "line", key: "L" },
  { id: "rect", icon: "rect", key: "R" },
  { id: "ellipse", icon: "ellipse", key: "O" },
];

function toolTitle(id: DrawTool, key: string): string {
  const name = t(`draw.tool.${id}` as "draw.tool.pen");
  return id === "pen" ? `${name} (${key})` : `${name} (${key}) · ${t("draw.shiftHint")}`;
}

let toolbarSeq = 0;

/** Keys typed into fields must never switch tools. */
function isTyping(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return target.isContentEditable || target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.tagName === "SELECT";
}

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
    this.input.tool = tool.eraser ? "pen" : tool.shape;
    this.el.dataset.tool = tool.eraser ? "eraser" : tool.shape;
  }

  sync(room: RoomView): void {
    const b = this.ctx.model.board(this.canvasSlot);
    if (b !== this.board) {
      this.board = b;
      this.view.attach(b);
      if (this.drawable) this.makeInput();
    }
    this.mySlot = room.me.slot;
    const me = room.players.find((p) => p.id === room.me.id);
    if (this.canvasSlot === this.mySlot) {
      this.view.setPaper(me?.cos?.paper);
      setFrame(this.el, me?.cos);
    }
    this.enabled = this.drawable && room.me.canDraw;
    if (this.input && this.input.enabled !== this.enabled) this.input.enabled = this.enabled;
    this.el.classList.toggle("is-live", this.enabled);
  }

  /** My equipped extra palette block (0 = base colours only). */
  paletteBlock(): number {
    const room = this.ctx.room();
    return room.players.find((p) => p.id === room.me.id)?.cos?.palette ?? 0;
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
  private toolBtns = new Map<DrawTool, HTMLButtonElement>();
  private pick: HTMLElement;
  private pickBtn: HTMLButtonElement;
  private disabled = false;

  constructor(private board: MyBoard, opts: { clear: boolean }) {
    const pal = h("div", { class: "palette", role: "group", "aria-label": t("draw.colors") });
    const block = blockIndices(board.paletteBlock());
    if (tool.color >= 16 && !block.includes(tool.color)) tool.color = 1; // palette taken off
    for (const i of [...Array.from({ length: 15 }, (_, k) => k + 1), ...block]) {
      const sw = h("button", { class: i >= 16 ? "swatch swatch--extra" : "swatch", type: "button", "aria-label": t("draw.color", { n: formatNum(i) }), "aria-pressed": "false" });
      setVar(sw, "--sw", PALETTE[i] ?? "#000");
      sw.addEventListener("click", () => {
        tool.color = i;
        tool.eraser = false;
        this.refresh();
      });
      this.swatches[i] = sw;
      pal.appendChild(sw);
    }
    this.eraser = h(
      "button",
      { class: "tool tool--eraser", type: "button", "aria-pressed": "false", "aria-label": t("draw.eraser"), title: `${t("draw.eraser")} (E)`, "aria-keyshortcuts": "E" },
      icon("eraser"),
    );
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
    // Tool picker: a segmented group; on phones it folds into one button + popover row.
    const groupId = `draw-tools-${++toolbarSeq}`;
    const group = h("div", { class: "draw-tools", role: "group", "aria-label": t("draw.tools"), id: groupId });
    for (const d of TOOLS) {
      const b = h(
        "button",
        { class: "tool tool--draw", type: "button", "aria-pressed": "false", "aria-label": t(`draw.tool.${d.id}` as "draw.tool.pen"), title: toolTitle(d.id, d.key), "aria-keyshortcuts": d.key },
        icon(d.icon),
      );
      b.dataset.tool = d.id;
      b.addEventListener("click", () => {
        this.setTool(d.id);
        this.closePick();
      });
      this.toolBtns.set(d.id, b);
      group.appendChild(b);
    }
    this.pickBtn = h("button", { class: "tool tool-pick-btn", type: "button", "aria-expanded": "false", "aria-controls": groupId, "aria-label": t("draw.tools") });
    this.pickBtn.addEventListener("click", () => {
      if (this.pick.classList.contains("is-open")) this.closePick();
      else this.openPick();
    });
    this.pick = h("div", { class: "tool-pick" }, this.pickBtn, group);
    this.onDocDown = (e: PointerEvent) => {
      if (!this.pick.contains(e.target as Node | null)) this.closePick();
    };
    const undo = h("button", { class: "tool", type: "button", "aria-label": t("draw.undo"), title: t("draw.undo") }, icon("undo"));
    undo.addEventListener("click", () => board.undo());
    let clear: HTMLButtonElement | null = null;
    if (opts.clear) {
      clear = h("button", { class: "tool tool--clear", type: "button", "aria-label": t("draw.clear"), title: t("draw.clear") }, icon("trash"));
      confirmTwice(clear, () => t("draw.clearConfirm"), () => board.clear());
    }
    this.el = h("div", { class: "toolbar", role: "toolbar", "aria-label": t("draw.tools") }, pal, h("div", { class: "toolbar-row" }, this.pick, sizes, h("span", { class: "toolbar-gap" }), undo, clear));
    // keyboard shortcuts while the board is on screen: Ctrl/Cmd+Z = undo, E = eraser,
    // P / L / R / O = pen / line / rectangle / circle; Escape closes the phone tool popover
    this.onKey = (e: KeyboardEvent) => {
      if (isTyping(e.target)) return;
      if (e.key === "Escape" && this.pick.classList.contains("is-open")) {
        this.closePick();
        this.pickBtn.focus();
        return;
      }
      if (this.disabled) return;
      const k = e.key.toLowerCase();
      if ((e.ctrlKey || e.metaKey) && k === "z") {
        e.preventDefault();
        board.undo();
        return;
      }
      if (e.ctrlKey || e.metaKey || e.altKey || e.repeat) return;
      if (k === "e") {
        tool.eraser = !tool.eraser;
        this.refresh();
        return;
      }
      const d = TOOLS.find((x) => x.key.toLowerCase() === k);
      if (d) this.setTool(d.id);
    };
    document.addEventListener("keydown", this.onKey);
    this.refresh();
  }
  private onKey: (e: KeyboardEvent) => void;
  private onDocDown: (e: PointerEvent) => void;

  private setTool(id: DrawTool): void {
    tool.shape = id;
    tool.eraser = false;
    this.refresh();
  }

  private openPick(): void {
    this.pick.classList.add("is-open");
    this.pickBtn.setAttribute("aria-expanded", "true");
    document.addEventListener("pointerdown", this.onDocDown, true);
    (this.toolBtns.get(tool.shape) ?? this.toolBtns.get("pen"))?.focus();
  }

  private closePick(): void {
    if (!this.pick.classList.contains("is-open")) return;
    this.pick.classList.remove("is-open");
    this.pickBtn.setAttribute("aria-expanded", "false");
    document.removeEventListener("pointerdown", this.onDocDown, true);
  }

  setDisabled(d: boolean): void {
    this.disabled = d;
    this.el.classList.toggle("is-disabled", d);
  }

  private refresh(): void {
    this.swatches.forEach((sw, i) => sw?.setAttribute("aria-pressed", String(!tool.eraser && tool.color === i)));
    this.sizes.forEach((b, i) => b.setAttribute("aria-pressed", String(!tool.eraser && tool.size === i)));
    this.eraser.setAttribute("aria-pressed", String(tool.eraser));
    for (const [id, b] of this.toolBtns) b.setAttribute("aria-pressed", String(!tool.eraser && tool.shape === id));
    const cur = TOOLS.find((d) => d.id === tool.shape) ?? TOOLS[0];
    if (cur) {
      const name = t(`draw.tool.${cur.id}` as "draw.tool.pen");
      this.pickBtn.replaceChildren(icon(cur.icon));
      this.pickBtn.setAttribute("aria-label", `${t("draw.tools")}: ${name}`);
      this.pickBtn.title = toolTitle(cur.id, cur.key);
      this.pickBtn.classList.toggle("is-current", !tool.eraser);
    }
    setVar(this.el, "--ink", PALETTE[tool.color] ?? "#000");
    this.board.applyTool();
  }

  destroy(): void {
    this.closePick();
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
      this.text.classList.toggle("pb-text--clue", isClue(room));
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

/** The impostor's hint is an AI clue (hint level "clue" and not the letters fallback). */
export function isClue(room: RoomView): boolean {
  return room.settings.hint === "clue" && !!room.me.hint && !room.me.hint.includes("_");
}
