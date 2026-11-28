// DrawInput — pointer input for MY board.
// Draws locally at once (author = opts.slot), sends BEGIN immediately, POINTS batched every
// 40 ms, END on release. Strokes longer than 2000 points are split automatically.
//
// Shape tools (line / rect / ellipse): pointerdown sets the anchor, moves redraw a live preview
// on a pointer-transparent overlay canvas placed above the board (nothing is sent meanwhile),
// pointerup commits the outline as ONE ordinary stroke (BEGIN + POINTS + END, sent at once) and
// applies it to the BoardModel, so undo / relay / replay treat it like any freehand stroke.
// Shift constrains (45° lines, squares, circles). Cancel / disable / destroy discard the preview.

import { encodeBegin, encodeClear, encodeEnd, encodePoints, encodeUndo } from "../net/codec";
import type { BoardModel } from "./model";
import { BOARD_H, BOARD_W, PALETTE, SIZES } from "./palette";
import { fitBoard } from "./view";
import { constrain, shapePoints, tooSmall, tracePath, type DrawTool, type ShapeTool } from "./shapes";

const BATCH_MS = 40;
const MIN_DIST = 2;
const MAX_STROKE_POINTS = 2000;

export interface DrawInputOptions { slot: number; send: (b: Uint8Array) => void }

export class DrawInput {
  color = 1;
  size = 1;
  /** Active tool. Shapes use the current color and size. */
  tool: DrawTool = "pen";

  private readonly el: HTMLCanvasElement;
  private readonly board: BoardModel;
  private readonly slot: number;
  private readonly sendFn: (b: Uint8Array) => void;
  private _enabled = true;

  private pointerId: number | null = null;
  private rect = { left: 0, top: 0, w: 1, h: 1 };
  private pending: number[] = [];
  private strokePoints = 0;
  private lastX = 0;
  private lastY = 0;
  private timer: ReturnType<typeof setInterval> | null = null;
  private readonly off: (() => void)[] = [];

  /** Shape in progress (null while drawing freehand or idle). */
  private shape: { tool: ShapeTool; color: number; size: number; ax: number; ay: number; x: number; y: number; shift: boolean } | null = null;
  private overlay: HTMLCanvasElement | null = null;
  private onKey: ((e: KeyboardEvent) => void) | null = null;

  constructor(el: HTMLCanvasElement, board: BoardModel, opts: DrawInputOptions) {
    this.el = el;
    this.board = board;
    this.slot = opts.slot;
    this.sendFn = opts.send;
    el.style.touchAction = "none";
    this.listen("pointerdown", (e) => this.onDown(e));
    this.listen("pointermove", (e) => this.onMove(e));
    this.listen("pointerup", (e) => this.onUp(e, true));
    this.listen("pointercancel", (e) => this.onUp(e, false));
    this.listen("lostpointercapture", (e) => this.onUp(e, false));
    // Shift pressed / released mid-shape updates the preview without moving the pointer;
    // Escape abandons the shape.
    this.onKey = (e: KeyboardEvent): void => {
      if (!this.shape) return;
      if (e.key === "Escape" && e.type === "keydown") {
        this.finishStroke();
        return;
      }
      if (e.key !== "Shift") return;
      this.shape.shift = e.type === "keydown";
      this.preview();
    };
    window.addEventListener("keydown", this.onKey);
    window.addEventListener("keyup", this.onKey);
  }

  get enabled(): boolean {
    return this._enabled;
  }
  set enabled(v: boolean) {
    this._enabled = v;
    if (!v) this.finishStroke();
  }

  undo(): void {
    this.finishStroke();
    this.board.undo(this.slot);
    this.sendFn(encodeUndo());
  }

  clear(): void {
    this.finishStroke();
    this.board.clear();
    this.sendFn(encodeClear());
  }

  destroy(): void {
    this.finishStroke();
    for (const f of this.off) f();
    this.off.length = 0;
    if (this.onKey) {
      window.removeEventListener("keydown", this.onKey);
      window.removeEventListener("keyup", this.onKey);
      this.onKey = null;
    }
    this.overlay?.remove();
    this.overlay = null;
  }

  // ---- internals ----

  private listen(type: string, fn: (e: PointerEvent) => void): void {
    const h = (e: Event): void => fn(e as PointerEvent);
    this.el.addEventListener(type, h);
    this.off.push(() => this.el.removeEventListener(type, h));
  }

  private measure(): void {
    const r = this.el.getBoundingClientRect();
    this.rect = {
      left: r.left + this.el.clientLeft,
      top: r.top + this.el.clientTop,
      w: this.el.clientWidth || r.width || 1,
      h: this.el.clientHeight || r.height || 1,
    };
  }

  private toBoard(clientX: number, clientY: number): [number, number] {
    const { scale, ox, oy } = fitBoard(this.rect.w, this.rect.h);
    const x = (clientX - this.rect.left - ox) / scale;
    const y = (clientY - this.rect.top - oy) / scale;
    return [
      Math.round(Math.min(BOARD_W, Math.max(0, x))),
      Math.round(Math.min(BOARD_H, Math.max(0, y))),
    ];
  }

  private onDown(e: PointerEvent): void {
    if (!this._enabled || this.pointerId !== null) return; // single active pointer
    if (e.pointerType === "mouse" && e.button !== 0) return;
    e.preventDefault();
    this.pointerId = e.pointerId;
    try {
      this.el.setPointerCapture(e.pointerId);
    } catch {
      /* ignore */
    }
    this.measure();
    const [x, y] = this.toBoard(e.clientX, e.clientY);
    if (this.tool !== "pen") {
      this.shape = { tool: this.tool, color: this.color, size: this.size, ax: x, ay: y, x, y, shift: e.shiftKey };
      this.preview();
      return;
    }
    this.beginAt(x, y);
    this.timer = setInterval(() => this.flush(), BATCH_MS);
  }

  // ---- shapes ----

  /** Current shape end point with Shift constraints applied. */
  private shapeEnd(): [number, number] {
    const s = this.shape;
    if (!s) return [0, 0];
    return s.shift ? constrain(s.tool, s.ax, s.ay, s.x, s.y) : [s.x, s.y];
  }

  private ensureOverlay(): HTMLCanvasElement | null {
    if (this.overlay?.isConnected) return this.overlay;
    const parent = this.el.parentElement;
    if (!parent) return null;
    const o = document.createElement("canvas");
    o.className = "board-overlay";
    o.setAttribute("aria-hidden", "true");
    this.el.after(o);
    this.overlay = o;
    return o;
  }

  /** Redraws the live preview on the overlay (no network traffic). */
  private preview(): void {
    const s = this.shape;
    if (!s) return;
    const o = this.ensureOverlay();
    if (!o) return;
    const ctx = o.getContext("2d");
    if (!ctx) return;
    const dpr = Math.min(2, Math.max(1, window.devicePixelRatio || 1));
    const cw = this.el.clientWidth || this.rect.w;
    const ch = this.el.clientHeight || this.rect.h;
    const bw = Math.max(1, Math.round(cw * dpr));
    const bh = Math.max(1, Math.round(ch * dpr));
    if (o.width !== bw) o.width = bw;
    if (o.height !== bh) o.height = bh;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, bw, bh);
    const [x, y] = this.shapeEnd();
    if (tooSmall(s.tool, s.ax, s.ay, x, y)) return;
    const { scale, ox, oy } = fitBoard(bw, bh);
    ctx.setTransform(scale, 0, 0, scale, ox, oy);
    ctx.beginPath();
    ctx.rect(0, 0, BOARD_W, BOARD_H);
    ctx.save();
    ctx.clip();
    ctx.lineCap = "round";
    ctx.lineJoin = "round";
    ctx.strokeStyle = PALETTE[s.color] ?? PALETTE[1] ?? "#000";
    ctx.lineWidth = SIZES[s.size] ?? 10;
    ctx.beginPath();
    tracePath(ctx, shapePoints(s.tool, s.ax, s.ay, x, y));
    ctx.stroke();
    ctx.restore();
  }

  private clearPreview(): void {
    const o = this.overlay;
    if (!o) return;
    const ctx = o.getContext("2d");
    ctx?.setTransform(1, 0, 0, 1, 0, 0);
    ctx?.clearRect(0, 0, o.width, o.height);
  }

  /** Sends the shape as one stroke and applies it locally. */
  private commitShape(): void {
    const s = this.shape;
    if (!s) return;
    const [x, y] = this.shapeEnd();
    if (tooSmall(s.tool, s.ax, s.ay, x, y)) return;
    const pts = shapePoints(s.tool, s.ax, s.ay, x, y);
    const bx = pts[0] ?? 0;
    const by = pts[1] ?? 0;
    const rest = pts.slice(2);
    this.board.begin(this.slot, s.color, s.size, bx, by);
    this.board.points(this.slot, rest);
    this.board.end(this.slot);
    this.sendFn(encodeBegin(s.color, s.size, bx, by));
    for (const f of encodePoints(rest)) this.sendFn(f);
    this.sendFn(encodeEnd());
  }

  private beginAt(x: number, y: number): void {
    this.board.begin(this.slot, this.color, this.size, x, y);
    this.sendFn(encodeBegin(this.color, this.size, x, y));
    this.pending = [];
    this.strokePoints = 1;
    this.lastX = x;
    this.lastY = y;
  }

  private onMove(e: PointerEvent): void {
    if (e.pointerId !== this.pointerId) return;
    e.preventDefault();
    if (this.shape) {
      const [x, y] = this.toBoard(e.clientX, e.clientY);
      this.shape.x = x;
      this.shape.y = y;
      this.shape.shift = e.shiftKey;
      this.preview();
      return;
    }
    const events = typeof e.getCoalescedEvents === "function" ? e.getCoalescedEvents() : [];
    const list = events.length > 0 ? events : [e];
    let local: number[] = [];
    for (const ev of list) {
      const [x, y] = this.toBoard(ev.clientX, ev.clientY);
      const dx = x - this.lastX;
      const dy = y - this.lastY;
      if (dx * dx + dy * dy < MIN_DIST * MIN_DIST) continue;
      local.push(x, y);
      this.pending.push(x, y);
      this.lastX = x;
      this.lastY = y;
      this.strokePoints++;
      if (this.strokePoints >= MAX_STROKE_POINTS) {
        this.board.points(this.slot, local);
        local = [];
        this.flush();
        this.board.end(this.slot);
        this.sendFn(encodeEnd());
        this.beginAt(x, y); // continue seamlessly from the same point
      }
    }
    if (local.length > 0) this.board.points(this.slot, local);
  }

  private onUp(e: PointerEvent, addPoint: boolean): void {
    if (e.pointerId !== this.pointerId) return;
    if (this.shape) {
      if (addPoint && e.type === "pointerup") {
        const [x, y] = this.toBoard(e.clientX, e.clientY);
        this.shape.x = x;
        this.shape.y = y;
        this.shape.shift = e.shiftKey;
        this.commitShape();
      }
      this.finishStroke(); // discards whatever is left of the shape
      return;
    }
    if (addPoint && e.type === "pointerup") {
      const [x, y] = this.toBoard(e.clientX, e.clientY);
      const dx = x - this.lastX;
      const dy = y - this.lastY;
      if (dx * dx + dy * dy >= MIN_DIST * MIN_DIST) {
        this.board.points(this.slot, [x, y]);
        this.pending.push(x, y);
      }
    }
    this.finishStroke();
  }

  private flush(): void {
    if (this.pending.length === 0) return;
    for (const f of encodePoints(this.pending)) this.sendFn(f);
    this.pending = [];
  }

  private finishStroke(): void {
    if (this.pointerId === null) return;
    const id = this.pointerId;
    this.pointerId = null;
    if (this.shape) {
      // A shape is only sent by commitShape(); ending here otherwise discards it.
      this.shape = null;
      // Clear in the next frame, after the board view (scheduled first) painted the committed
      // shape, so it never blinks out. A new shape started meanwhile keeps its preview.
      requestAnimationFrame(() => {
        if (!this.shape) this.clearPreview();
      });
      try {
        if (this.el.hasPointerCapture(id)) this.el.releasePointerCapture(id);
      } catch {
        /* ignore */
      }
      return;
    }
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
    this.flush();
    this.board.end(this.slot);
    this.sendFn(encodeEnd());
    try {
      if (this.el.hasPointerCapture(id)) this.el.releasePointerCapture(id);
    } catch {
      /* ignore */
    }
  }
}
