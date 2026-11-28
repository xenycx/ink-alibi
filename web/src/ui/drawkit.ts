// Drawing kit: my drawable board (CanvasView + DrawInput kept in sync with me.canDraw),
// the tool bar (colours, tool rail, context options, colour picker) and the prompt banner.
import type { RoomView } from "../net/types";
import { CanvasView } from "../canvas/view";
import { DrawInput } from "../canvas/input";
import { isClosedShape, type BrushTool, type DrawTool } from "../canvas/shapes";
import type { BoardModel } from "../canvas/model";
import { PALETTE, PAPER, blockIndices } from "../canvas/palette";
import { MAX_WIDTH, type RGBA } from "../net/codec";
import { setFrame } from "./cosmetics";
import { ColorPicker, hexOf, parseHex } from "./colorpicker";
import { confirmTwice, h, setText, setVar } from "./dom";
import { icon, type IconName } from "./icons";
import { t, type Key } from "../i18n";
import { myStatus, type Ctx } from "./ctx";

type RGB = [number, number, number];
type ShapePick = Exclude<DrawTool, BrushTool | "bucket" | "picker">;

/** Tool state: survives screens and rounds, and is saved per browser. */
interface ToolState {
  tool: DrawTool;
  /** Last shape picked (shown on the shapes button). */
  shape: ShapePick;
  rgb: RGB;
  opacity: number; // 0..255
  widths: Record<string, number>;
  stabilizer: number;
  dynamic: boolean;
  filled: boolean;
  dashed: boolean;
  mirror: number;
  tolerance: number;
  recent: string[];
}

const STORE_KEY = "inkalibi.drawtool.v2";
const DEFAULTS: ToolState = {
  tool: "pen",
  shape: "rect",
  rgb: [27, 27, 31],
  opacity: 255,
  widths: { pen: 10, marker: 18, highlighter: 28, eraser: 40, shape: 8 },
  stabilizer: 1,
  dynamic: false,
  filled: false,
  dashed: false,
  mirror: 0,
  tolerance: 40,
  recent: [],
};

function loadState(): ToolState {
  try {
    const raw = localStorage.getItem(STORE_KEY);
    if (raw) {
      const v = JSON.parse(raw) as Partial<ToolState>;
      return { ...DEFAULTS, ...v, widths: { ...DEFAULTS.widths, ...(v.widths ?? {}) }, recent: Array.isArray(v.recent) ? v.recent.slice(0, 12) : [] };
    }
  } catch {
    /* storage blocked or bad JSON */
  }
  return { ...DEFAULTS, widths: { ...DEFAULTS.widths } };
}

const tool: ToolState = loadState();

function saveState(): void {
  try {
    localStorage.setItem(STORE_KEY, JSON.stringify(tool));
  } catch {
    /* ignore */
  }
}

function widthKey(id: DrawTool): string {
  return id === "pen" || id === "marker" || id === "highlighter" || id === "eraser" ? id : "shape";
}

/** Tools in rail order with icon and shortcut key. */
interface ToolDef { id: DrawTool; icon: IconName; key: string }
const BRUSHES: readonly ToolDef[] = [
  { id: "pen", icon: "pen", key: "P" },
  { id: "marker", icon: "marker", key: "M" },
  { id: "highlighter", icon: "highlighter", key: "H" },
  { id: "eraser", icon: "eraser", key: "E" },
];
const SHAPES: readonly (ToolDef & { id: ShapePick })[] = [
  { id: "line", icon: "line", key: "L" },
  { id: "arrow", icon: "arrow", key: "A" },
  { id: "rect", icon: "rect", key: "R" },
  { id: "ellipse", icon: "ellipse", key: "O" },
  { id: "triangle", icon: "triangle", key: "T" },
  { id: "star", icon: "star", key: "S" },
  { id: "polygon", icon: "polygon", key: "G" },
  { id: "lasso", icon: "lasso", key: "Q" },
];
const EXTRAS: readonly ToolDef[] = [
  { id: "bucket", icon: "bucket", key: "B" },
  { id: "picker", icon: "picker", key: "I" },
];
const ALL_TOOLS: readonly ToolDef[] = [...BRUSHES, ...SHAPES, ...EXTRAS];

function toolName(id: DrawTool): string {
  return t(`draw.tool.${id}` as Key);
}

function toolTitle(d: ToolDef): string {
  const name = `${toolName(d.id)} (${d.key})`;
  if (d.id === "polygon") return `${name} · ${t("draw.polyHint")}`;
  return SHAPES.some((x) => x.id === d.id) && d.id !== "lasso" ? `${name} · ${t("draw.shiftHint")}` : name;
}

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
  private zoomBtn: HTMLButtonElement;
  /** Set by the toolbar: colour picked with the eyedropper (null = paper). */
  onPick: ((c: RGBA | null) => void) | null = null;

  constructor(private ctx: Ctx, private canvasSlot: number, private mySlot: number, drawable: boolean, label: string) {
    this.drawable = drawable;
    this.canvas = h("canvas", { class: "board-canvas board-canvas--mine", "aria-label": label, role: "img" });
    this.zoomBtn = h("button", { class: "zoom-reset", type: "button", "aria-label": t("draw.zoomReset"), title: `${t("draw.zoomReset")} (0)`, hidden: "" }, icon("zoomout"));
    this.zoomBtn.addEventListener("click", () => this.resetZoom());
    this.el = h("div", { class: "tile-paper my-paper" }, this.canvas, this.zoomBtn);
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
    this.input = new DrawInput(this.canvas, this.board, {
      slot: this.mySlot,
      send: (b) => this.ctx.sendBinary(b),
      view: this.view,
      onPick: (c) => this.onPick?.(c),
      onZoom: (k) => {
        this.zoomBtn.hidden = k <= 1.001;
      },
    });
    this.applyTool();
    this.input.enabled = this.enabled;
  }

  applyTool(): void {
    this.el.dataset.tool = tool.tool;
    const inp = this.input;
    if (!inp) return;
    inp.tool = tool.tool;
    inp.rgba = [tool.rgb[0], tool.rgb[1], tool.rgb[2], tool.opacity];
    inp.width = tool.widths[widthKey(tool.tool)] ?? 10;
    inp.stabilizer = tool.stabilizer;
    inp.dynamic = tool.dynamic;
    inp.filled = tool.filled;
    inp.dashed = tool.dashed;
    inp.mirror = tool.mirror;
    inp.tolerance = tool.tolerance;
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
  redo(): void {
    this.input?.redo();
  }
  clear(): void {
    this.input?.clear();
  }
  resetZoom(): void {
    this.input?.resetZoom();
    this.zoomBtn.hidden = true;
  }

  destroy(): void {
    this.input?.destroy();
    this.view.destroy();
  }
}

/** A popover anchored to a button; closes on outside press and Escape. */
class Popover {
  readonly el: HTMLElement;
  private readonly onDocDown: (e: PointerEvent) => void;
  constructor(readonly btn: HTMLButtonElement, readonly body: HTMLElement, cls: string) {
    body.classList.add("popover-body");
    this.el = h("div", { class: `popover ${cls}` }, btn, body);
    btn.setAttribute("aria-expanded", "false");
    btn.addEventListener("click", () => (this.isOpen ? this.close() : this.open()));
    this.onDocDown = (e: PointerEvent) => {
      if (!this.el.contains(e.target as Node | null)) this.close();
    };
  }
  get isOpen(): boolean {
    return this.el.classList.contains("is-open");
  }
  open(): void {
    if (this.isOpen) return;
    this.el.classList.add("is-open");
    this.btn.setAttribute("aria-expanded", "true");
    document.addEventListener("pointerdown", this.onDocDown, true);
  }
  close(): void {
    if (!this.isOpen) return;
    this.el.classList.remove("is-open");
    this.btn.setAttribute("aria-expanded", "false");
    document.removeEventListener("pointerdown", this.onDocDown, true);
  }
}

function toggleBtn(ic: IconName, label: string, onClick: () => void): HTMLButtonElement {
  const b = h("button", { class: "tool tool--opt", type: "button", "aria-pressed": "false", "aria-label": label, title: label }, icon(ic));
  b.addEventListener("click", onClick);
  return b;
}

function slider(label: string, min: number, max: number, cls: string, onInput: (v: number) => void): { el: HTMLElement; input: HTMLInputElement } {
  const input = h("input", { type: "range", min: String(min), max: String(max), step: "1", "aria-label": label, title: label });
  input.addEventListener("input", () => onInput(Number(input.value)));
  return { el: h("label", { class: `opt-slider ${cls}` }, input), input };
}

/** Colours, tool rail (brushes, shapes, bucket, eyedropper), context options, undo/redo/clear. */
export class Toolbar {
  readonly el: HTMLElement;
  private swatches: { el: HTMLButtonElement; hex: string }[] = [];
  private toolBtns = new Map<DrawTool, HTMLButtonElement>();
  private shapeBtns = new Map<DrawTool, HTMLButtonElement>();
  private shapePop: Popover;
  private colorPop: Popover;
  private helpPop: Popover;
  private picker: ColorPicker;
  private colorBtn: HTMLButtonElement;
  private size: { el: HTMLElement; input: HTMLInputElement };
  private sizeDot: HTMLElement;
  private opacity: { el: HTMLElement; input: HTMLInputElement };
  private tol: { el: HTMLElement; input: HTMLInputElement };
  private stabBtn: HTMLButtonElement;
  private dynBtn: HTMLButtonElement;
  private fillBtn: HTMLButtonElement;
  private dashBtn: HTMLButtonElement;
  private mirrorBtn: HTMLButtonElement;
  private moreBtn: HTMLButtonElement;
  private ctxRow: HTMLElement;
  private disabled = false;
  private beforePicker: DrawTool = "pen";
  private onKey: (e: KeyboardEvent) => void;

  constructor(private board: MyBoard, opts: { clear: boolean }) {
    // ---- colours ----
    this.picker = new ColorPicker((rgb, final) => this.setColor(rgb, final));
    this.colorBtn = h("button", { class: "swatch swatch--custom", type: "button", "aria-label": t("draw.colorPick"), title: t("draw.colorPick") });
    this.colorPop = new Popover(this.colorBtn, this.picker.el, "color-pop");
    const pal = h("div", { class: "palette", role: "group", "aria-label": t("draw.colors") }, this.colorPop.el);
    for (const i of [...Array.from({ length: 15 }, (_, k) => k + 1), ...blockIndices(board.paletteBlock())]) {
      const hex = PALETTE[i] ?? "#000000";
      const sw = h("button", { class: i >= 16 ? "swatch swatch--extra" : "swatch", type: "button", "aria-label": hex, title: hex, "aria-pressed": "false" });
      setVar(sw, "--sw", hex);
      sw.addEventListener("click", () => {
        const rgb = parseHex(hex);
        if (rgb) this.setColor(rgb, false);
      });
      this.swatches.push({ el: sw, hex });
      pal.appendChild(sw);
    }

    // ---- tool rail ----
    const mkTool = (d: ToolDef, cls = "tool tool--draw"): HTMLButtonElement => {
      const b = h("button", { class: cls, type: "button", "aria-pressed": "false", "aria-label": toolName(d.id), title: toolTitle(d), "aria-keyshortcuts": d.key }, icon(d.icon));
      b.dataset.tool = d.id;
      return b;
    };
    const brushes = h("div", { class: "draw-tools", role: "group", "aria-label": t("draw.tools") });
    for (const d of BRUSHES) {
      const b = mkTool(d);
      b.addEventListener("click", () => this.setTool(d.id));
      this.toolBtns.set(d.id, b);
      brushes.appendChild(b);
    }
    const shapeGrid = h("div", { class: "shape-grid", role: "group", "aria-label": t("draw.shapes") });
    for (const d of SHAPES) {
      const b = mkTool(d);
      b.addEventListener("click", () => {
        this.setTool(d.id);
        this.shapePop.close();
      });
      this.shapeBtns.set(d.id, b);
      shapeGrid.appendChild(b);
    }
    const shapeBtn = h("button", { class: "tool tool--shapes", type: "button", "aria-label": t("draw.shapes"), title: t("draw.shapes") });
    this.shapePop = new Popover(shapeBtn, shapeGrid, "shape-pop");
    const extras = h("div", { class: "draw-tools", role: "group" }, this.shapePop.el);
    for (const d of EXTRAS) {
      const b = mkTool(d);
      b.addEventListener("click", () => this.setTool(d.id));
      this.toolBtns.set(d.id, b);
      extras.appendChild(b);
    }
    const undo = h("button", { class: "tool", type: "button", "aria-label": t("draw.undo"), title: `${t("draw.undo")} (Ctrl+Z)` }, icon("undo"));
    undo.addEventListener("click", () => board.undo());
    const redo = h("button", { class: "tool", type: "button", "aria-label": t("draw.redo"), title: `${t("draw.redo")} (Ctrl+Shift+Z)` }, icon("redo"));
    redo.addEventListener("click", () => board.redo());
    let clear: HTMLButtonElement | null = null;
    if (opts.clear) {
      clear = h("button", { class: "tool tool--clear", type: "button", "aria-label": t("draw.clear"), title: t("draw.clear") }, icon("trash"));
      confirmTwice(clear, () => t("draw.clearConfirm"), () => board.clear());
    }
    const helpBtn = h("button", { class: "tool tool--help", type: "button", "aria-label": t("draw.shortcuts"), title: `${t("draw.shortcuts")} (?)` }, icon("help"));
    this.helpPop = new Popover(helpBtn, this.shortcutSheet(), "help-pop");
    this.moreBtn = h("button", { class: "tool tool--more", type: "button", "aria-label": t("draw.more"), title: t("draw.more"), "aria-pressed": "false" }, icon("sliders"));
    this.moreBtn.addEventListener("click", () => {
      const open = !this.ctxRow.classList.contains("is-open");
      this.ctxRow.classList.toggle("is-open", open);
      this.moreBtn.setAttribute("aria-pressed", String(open));
    });
    const rail = h("div", { class: "toolbar-row toolbar-rail" }, brushes, extras, h("span", { class: "toolbar-gap" }), undo, redo, clear, this.moreBtn, this.helpPop.el);

    // ---- context options ----
    this.sizeDot = h("span", { class: "size-dot", "aria-hidden": "true" });
    this.size = slider(t("draw.width"), 1, MAX_WIDTH, "opt-size", (v) => {
      tool.widths[widthKey(tool.tool)] = v;
      this.refresh();
    });
    this.size.el.prepend(this.sizeDot);
    this.opacity = slider(t("draw.opacity"), 10, 255, "opt-opacity", (v) => {
      tool.opacity = v;
      this.refresh();
    });
    this.tol = slider(t("draw.tolerance"), 0, 160, "opt-tol", (v) => {
      tool.tolerance = v;
      this.refresh();
    });
    this.tol.el.prepend(icon("bucket"));
    this.stabBtn = toggleBtn("wave", t("draw.stabilizer"), () => {
      tool.stabilizer = (tool.stabilizer + 1) % 4;
      this.refresh();
    });
    this.stabBtn.append(h("span", { class: "opt-level", "aria-hidden": "true" }));
    this.dynBtn = toggleBtn("brush", t("draw.dynamic"), () => {
      tool.dynamic = !tool.dynamic;
      this.refresh();
    });
    this.fillBtn = toggleBtn("drop", t("draw.filled"), () => {
      tool.filled = !tool.filled;
      this.refresh();
    });
    this.dashBtn = toggleBtn("dashed", t("draw.dashed"), () => {
      tool.dashed = !tool.dashed;
      this.refresh();
    });
    this.mirrorBtn = toggleBtn("mirror", t("draw.mirror.0"), () => {
      tool.mirror = (tool.mirror + 1) % 4;
      this.refresh();
    });
    this.ctxRow = h(
      "div",
      { class: "toolbar-row toolbar-ctx" },
      this.size.el,
      this.opacity.el,
      this.tol.el,
      h("div", { class: "ctx-toggles" }, this.stabBtn, this.dynBtn, this.fillBtn, this.dashBtn, this.mirrorBtn),
    );

    this.el = h("div", { class: "toolbar", role: "toolbar", "aria-label": t("draw.tools") }, pal, rail, this.ctxRow);

    board.onPick = (c) => {
      const rgb: RGB = c ? [c[0], c[1], c[2]] : (parseHex(PAPER) ?? [255, 255, 255]);
      this.setColor(rgb, true);
      if (tool.tool === "picker") this.setTool(this.beforePicker);
    };

    this.onKey = (e: KeyboardEvent) => this.key(e);
    document.addEventListener("keydown", this.onKey);
    this.refresh();
  }

  private shortcutSheet(): HTMLElement {
    const row = (keys: string, label: string): HTMLElement =>
      h("div", { class: "kbd-row" }, h("span", { class: "kbd-keys" }, ...keys.split(" ").map((k) => h("kbd", {}, k))), h("span", {}, label));
    return h(
      "div",
      { class: "kbd-sheet", role: "dialog", "aria-label": t("draw.shortcuts") },
      h("strong", {}, t("draw.shortcuts")),
      ...ALL_TOOLS.map((d) => row(d.key, toolName(d.id))),
      row("Ctrl+Z", t("draw.key.undo")),
      row("Ctrl+Shift+Z Ctrl+Y", t("draw.key.redo")),
      row("[ ]", t("draw.key.size")),
      row("F", t("draw.key.fill")),
      row("Alt+click", t("draw.key.pick")),
      row("0", t("draw.key.zoom")),
      row("Space+drag", t("draw.key.pan")),
    );
  }

  private key(e: KeyboardEvent): void {
    if (isTyping(e.target)) return;
    if (e.key === "Escape") {
      for (const p of [this.colorPop, this.shapePop, this.helpPop]) p.close();
      return;
    }
    if (this.disabled) return;
    const k = e.key.toLowerCase();
    if ((e.ctrlKey || e.metaKey) && (k === "y" || (k === "z" && e.shiftKey))) {
      e.preventDefault();
      this.board.redo();
      return;
    }
    if ((e.ctrlKey || e.metaKey) && k === "z") {
      e.preventDefault();
      this.board.undo();
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === "?") {
      if (this.helpPop.isOpen) this.helpPop.close();
      else this.helpPop.open();
      return;
    }
    if (e.key === "[" || e.key === "]") {
      const wk = widthKey(tool.tool);
      const cur = tool.widths[wk] ?? 10;
      const step = Math.max(1, Math.round(cur * 0.15));
      tool.widths[wk] = Math.min(MAX_WIDTH, Math.max(1, cur + (e.key === "]" ? step : -step)));
      this.refresh();
      return;
    }
    if (e.repeat) return;
    if (k === "0") {
      this.board.resetZoom();
      return;
    }
    if (k === "f") {
      tool.filled = !tool.filled;
      this.refresh();
      return;
    }
    const d = ALL_TOOLS.find((x) => x.key.toLowerCase() === k);
    if (d) this.setTool(d.id === "eraser" && tool.tool === "eraser" ? "pen" : d.id);
  }

  private setTool(id: DrawTool): void {
    if (id === "picker" && tool.tool !== "picker") this.beforePicker = tool.tool;
    tool.tool = id;
    if (SHAPES.some((s) => s.id === id)) tool.shape = id as ShapePick;
    this.refresh();
  }

  private setColor(rgb: RGB, final: boolean): void {
    tool.rgb = rgb;
    if (tool.tool === "eraser" || tool.tool === "picker") tool.tool = tool.tool === "picker" ? this.beforePicker : "pen";
    if (final) {
      const hex = hexOf(rgb);
      tool.recent = [hex, ...tool.recent.filter((x) => x !== hex)].slice(0, 12);
    }
    this.refresh(!this.colorPop.isOpen);
  }

  setDisabled(d: boolean): void {
    this.disabled = d;
    this.el.classList.toggle("is-disabled", d);
  }

  private refresh(syncPicker = true): void {
    const cur = tool.tool;
    const hex = hexOf(tool.rgb);
    for (const sw of this.swatches) sw.el.setAttribute("aria-pressed", String(cur !== "eraser" && sw.hex.toLowerCase() === hex));
    for (const [id, b] of this.toolBtns) b.setAttribute("aria-pressed", String(cur === id));
    for (const [id, b] of this.shapeBtns) b.setAttribute("aria-pressed", String(cur === id));
    const shapeDef = SHAPES.find((s) => s.id === tool.shape) ?? SHAPES[2];
    const shapeActive = SHAPES.some((s) => s.id === cur);
    if (shapeDef) {
      this.shapePop.btn.replaceChildren(icon(shapeDef.icon));
      this.shapePop.btn.setAttribute("aria-label", `${t("draw.shapes")}: ${toolName(shapeDef.id)}`);
      this.shapePop.btn.classList.toggle("is-current", shapeActive);
    }
    setVar(this.colorBtn, "--sw", `rgba(${tool.rgb.join(",")},${(tool.opacity / 255).toFixed(2)})`);
    setVar(this.el, "--ink", hex);
    if (syncPicker) this.picker.set(tool.rgb);
    const presets = [...Array.from({ length: 15 }, (_, k) => PALETTE[k + 1] ?? "#000"), ...blockIndices(this.board.paletteBlock()).map((i) => PALETTE[i] ?? "#000")];
    this.picker.setSwatches(tool.recent, presets);

    // Context options that apply to the current tool.
    const brush = cur === "pen" || cur === "marker" || cur === "highlighter" || cur === "eraser";
    const closed = isClosedShape(cur);
    const width = tool.widths[widthKey(cur)] ?? 10;
    this.size.input.value = String(width);
    const dot = Math.max(3, Math.min(30, width * 0.45));
    this.sizeDot.style.width = this.sizeDot.style.height = `${dot.toFixed(1)}px`;
    this.size.el.hidden = cur === "bucket" || cur === "picker";
    this.opacity.input.value = String(tool.opacity);
    this.opacity.el.hidden = cur === "eraser" || cur === "picker";
    this.tol.input.value = String(tool.tolerance);
    this.tol.el.hidden = cur !== "bucket";
    this.stabBtn.hidden = !brush;
    this.stabBtn.setAttribute("aria-pressed", String(tool.stabilizer > 0));
    this.stabBtn.dataset.level = String(tool.stabilizer);
    const stabLabel = t(`draw.stab.${tool.stabilizer}` as Key);
    this.stabBtn.title = stabLabel;
    this.stabBtn.setAttribute("aria-label", stabLabel);
    this.dynBtn.hidden = !(cur === "pen" || cur === "marker");
    this.dynBtn.setAttribute("aria-pressed", String(tool.dynamic));
    this.fillBtn.hidden = !closed;
    this.fillBtn.setAttribute("aria-pressed", String(tool.filled));
    this.dashBtn.hidden = !(cur === "pen" || cur === "marker" || (SHAPES.some((s) => s.id === cur) && !(closed && tool.filled)));
    this.dashBtn.setAttribute("aria-pressed", String(tool.dashed));
    this.mirrorBtn.hidden = cur === "bucket" || cur === "picker";
    this.mirrorBtn.setAttribute("aria-pressed", String(tool.mirror > 0));
    this.mirrorBtn.dataset.mirror = String(tool.mirror);
    const mirrorLabel = t(`draw.mirror.${tool.mirror}` as Key);
    this.mirrorBtn.title = mirrorLabel;
    this.mirrorBtn.setAttribute("aria-label", mirrorLabel);
    this.el.dataset.tool = cur;
    saveState();
    this.board.applyTool();
  }

  destroy(): void {
    for (const p of [this.colorPop, this.shapePop, this.helpPop]) p.close();
    document.removeEventListener("keydown", this.onKey);
    this.board.onPick = null;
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
