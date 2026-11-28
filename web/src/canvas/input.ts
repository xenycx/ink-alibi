// DrawInput — pointer input for MY board.
//
// Brushes (pen / marker / highlighter / eraser) draw locally at once (author = opts.slot), send
// BEGIN2 immediately, POINTS(2) batched every 40 ms and END on release. Strokes longer than 2000
// points are split automatically. A stabilizer (lazy brush) smooths the line before it is sent,
// and pen pressure — or, with "dynamic width", pointer speed — modulates the width (POINTS2).
//
// Drag shapes (line / arrow / rect / ellipse / triangle / star) and the lasso draw a live preview
// on a pointer-transparent overlay canvas (nothing is sent meanwhile); release commits ONE
// stroke. Polygon: click to add vertices, click the first vertex / double-click / Enter to close.
// Shift constrains, Escape cancels. Bucket sends a FILL; picker samples a colour (also Alt-click).
//
// Own-board navigation: wheel or pinch zooms (1–8×), two-finger / middle-button / Space-drag
// pans. Redo re-sends strokes this player undid (a new stroke clears the redo stack).

import {
  encodeBegin2, encodeClear, encodeEnd, encodeFill, encodePoints, encodePoints2, encodeUndo,
  FLAG_CLOSED, FLAG_DASHED, FLAG_MIRROR_X, FLAG_MIRROR_Y, FLAG_PRESSURE,
  KIND_ERASER, KIND_HIGHLIGHTER, KIND_MARKER, KIND_PEN, KIND_SHAPE, KIND_SHAPE_FILLED,
  type RGBA,
} from "../net/codec";
import type { BoardModel, Item, StrokeStyle } from "./model";
import { BOARD_H, BOARD_W } from "./palette";
import { drawStroke, sampleColor } from "./render";
import {
  constrain, isClosedShape, isShape, shapePoints, tooSmall, type DrawTool, type ShapeTool,
} from "./shapes";
import type { CanvasView } from "./view";

const BATCH_MS = 40;
const MIN_DIST = 2;
const MAX_STROKE_POINTS = 2000;
/** Lazy-brush radius in board units for stabilizer 0 / 1 / 2 / 3. */
const STAB_RADIUS = [0, 5, 12, 22];
/** Closing a polygon: click within this many CSS px of the first vertex. */
const SNAP_PX = 12;

export interface DrawInputOptions {
  slot: number;
  send: (b: Uint8Array) => void;
  /** The board's view: needed for zoom/pan and coordinate mapping. */
  view?: CanvasView;
  /** Called with the picked colour (null = paper) by the picker tool / Alt-click. */
  onPick?: (c: RGBA | null) => void;
  /** Called when zoom changes (e.g. to show a reset button). */
  onZoom?: (k: number) => void;
}

interface ShapeDrag { tool: ShapeTool; ax: number; ay: number; x: number; y: number; shift: boolean }

export class DrawInput {
  // ---- tool settings (set by the toolbar) ----
  tool: DrawTool = "pen";
  /** Colour incl. opacity in alpha. */
  rgba: RGBA = [27, 27, 31, 255];
  /** Width in board units (1..120). */
  width = 10;
  /** 0 = off … 3 = strong. */
  stabilizer = 1;
  /** Speed-based width for mouse/touch (pens always use pressure). */
  dynamic = false;
  /** Closed shapes / lasso / polygon are filled. */
  filled = false;
  dashed = false;
  /** Bit 1 = mirror left/right, bit 2 = mirror top/bottom. */
  mirror = 0;
  /** Bucket tolerance 0..255. */
  tolerance = 40;
  /** Navigation (zoom / pan) is allowed. */
  navigable = true;

  private readonly el: HTMLCanvasElement;
  private readonly board: BoardModel;
  private readonly slot: number;
  private readonly sendFn: (b: Uint8Array) => void;
  private readonly view: CanvasView | undefined;
  private readonly onPick: ((c: RGBA | null) => void) | undefined;
  private readonly onZoom: ((k: number) => void) | undefined;
  private _enabled = true;

  private pointerId: number | null = null;
  private rect = { left: 0, top: 0, w: 1, h: 1 };

  // freehand state
  private style: StrokeStyle | null = null;
  private pending: number[] = [];
  private pendingP: number[] = [];
  private strokePoints = 0;
  private lastX = 0;
  private lastY = 0;
  private brushX = 0;
  private brushY = 0;
  private lastT = 0;
  private pr = 200;
  private timer: ReturnType<typeof setInterval> | null = null;

  // shapes
  private shape: ShapeDrag | null = null;
  private lasso: number[] | null = null;
  private poly: { pts: number[]; hx: number; hy: number } | null = null;
  private overlay: HTMLCanvasElement | null = null;

  // navigation
  private readonly touches = new Map<number, { x: number; y: number }>();
  private pinch: { d: number; mx: number; my: number; k: number; zx: number; zy: number } | null = null;
  private pan: { id: number; x: number; y: number; zx: number; zy: number } | null = null;
  private space = false;

  /** Items this player undid, most recent last. */
  private redoStack: Item[] = [];

  private readonly off: (() => void)[] = [];

  constructor(el: HTMLCanvasElement, board: BoardModel, opts: DrawInputOptions) {
    this.el = el;
    this.board = board;
    this.slot = opts.slot;
    this.sendFn = opts.send;
    this.view = opts.view;
    this.onPick = opts.onPick;
    this.onZoom = opts.onZoom;
    el.style.touchAction = "none";
    this.listen(el, "pointerdown", (e) => this.onDown(e as PointerEvent));
    this.listen(el, "pointermove", (e) => this.onMove(e as PointerEvent));
    this.listen(el, "pointerup", (e) => this.onUp(e as PointerEvent, true));
    this.listen(el, "pointercancel", (e) => this.onUp(e as PointerEvent, false));
    this.listen(el, "lostpointercapture", (e) => this.onUp(e as PointerEvent, false));
    this.listen(el, "pointerleave", () => {
      if (this.poly) this.preview();
    });
    this.listen(el, "dblclick", (e) => {
      if (this.poly) {
        e.preventDefault();
        this.commitPolygon();
      }
    });
    this.listen(el, "wheel", (e) => this.onWheel(e as WheelEvent), { passive: false });
    const onKey = (e: KeyboardEvent): void => this.onKey(e);
    window.addEventListener("keydown", onKey);
    window.addEventListener("keyup", onKey);
    this.off.push(() => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("keyup", onKey);
    });
  }

  get enabled(): boolean {
    return this._enabled;
  }
  set enabled(v: boolean) {
    this._enabled = v;
    if (!v) {
      this.finishStroke();
      this.cancelPolygon();
    }
  }

  /** Item count this player can redo. */
  get canRedo(): boolean {
    return this.redoStack.length > 0;
  }

  undo(): void {
    this.finishStroke();
    this.cancelPolygon();
    const items = this.board.strokes;
    for (let i = items.length - 1; i >= 0; i--) {
      const it = items[i];
      if (it && it.author === this.slot) {
        this.redoStack.push(it);
        if (this.redoStack.length > 50) this.redoStack.shift();
        break;
      }
    }
    this.board.undo(this.slot);
    this.sendFn(encodeUndo());
  }

  redo(): void {
    if (!this._enabled) return;
    this.finishStroke();
    const it = this.redoStack.pop();
    if (!it) return;
    if (it.type === "fill") {
      this.sendFill(it.rgba, it.tol, it.x, it.y);
      return;
    }
    this.emitStroke(it.style, it.pts, it.pressure);
  }

  clear(): void {
    this.finishStroke();
    this.cancelPolygon();
    this.redoStack = [];
    this.board.clear();
    this.sendFn(encodeClear());
  }

  resetZoom(): void {
    this.view?.setZoom(1, 0, 0);
    this.onZoom?.(1);
  }

  destroy(): void {
    this.finishStroke();
    this.cancelPolygon();
    for (const f of this.off) f();
    this.off.length = 0;
    this.overlay?.remove();
    this.overlay = null;
  }

  // ---- internals ----

  private listen(t: EventTarget, type: string, fn: (e: Event) => void, opts?: AddEventListenerOptions): void {
    t.addEventListener(type, fn, opts);
    this.off.push(() => t.removeEventListener(type, fn, opts));
  }

  private onKey(e: KeyboardEvent): void {
    const down = e.type === "keydown";
    if (e.key === " " && this.navigable) {
      const tgt = e.target as HTMLElement | null;
      if (tgt && (tgt.tagName === "INPUT" || tgt.tagName === "TEXTAREA" || tgt.isContentEditable)) return;
      if (down && !this.space && this.isZoomed()) e.preventDefault();
      this.space = down;
      this.el.classList.toggle("is-panning", down && this.isZoomed());
      return;
    }
    if (this.poly && down) {
      if (e.key === "Escape") this.cancelPolygon();
      else if (e.key === "Enter") this.commitPolygon();
      return;
    }
    if (!this.shape && !this.lasso) return;
    if (e.key === "Escape" && down) {
      this.finishStroke();
      return;
    }
    if (e.key === "Shift" && this.shape) {
      this.shape.shift = down;
      this.preview();
    }
  }

  private isZoomed(): boolean {
    return (this.view?.getZoom().k ?? 1) > 1.001;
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

  /** Client coords → element CSS px. */
  private local(clientX: number, clientY: number): [number, number] {
    return [clientX - this.rect.left, clientY - this.rect.top];
  }

  /** Client coords → board units (float, unclamped). */
  private toBoardF(clientX: number, clientY: number): [number, number] {
    const [px, py] = this.local(clientX, clientY);
    if (this.view) return this.view.toBoard(px, py);
    const scale = Math.max(1e-6, Math.min(this.rect.w / BOARD_W, this.rect.h / BOARD_H));
    const ox = (this.rect.w - BOARD_W * scale) / 2;
    const oy = (this.rect.h - BOARD_H * scale) / 2;
    return [(px - ox) / scale, (py - oy) / scale];
  }

  private toBoard(clientX: number, clientY: number): [number, number] {
    const [x, y] = this.toBoardF(clientX, clientY);
    return [Math.round(Math.min(BOARD_W, Math.max(0, x))), Math.round(Math.min(BOARD_H, Math.max(0, y)))];
  }

  // ---- pointer handling ----

  private onDown(e: PointerEvent): void {
    this.measure();
    if (e.pointerType === "touch") this.touches.set(e.pointerId, { x: e.clientX, y: e.clientY });

    // Second finger: cancel the fresh stroke and start a pinch.
    if (e.pointerType === "touch" && this.touches.size === 2 && this.navigable && this.view) {
      if (this.pointerId !== null) this.abortForGesture();
      this.startPinch();
      return;
    }
    if (this.pinch) return;

    // Pan: middle mouse, or Space + drag while zoomed.
    if (this.navigable && this.view && (e.button === 1 || (this.space && this.isZoomed()))) {
      e.preventDefault();
      const z = this.view.getZoom();
      this.pan = { id: e.pointerId, x: e.clientX, y: e.clientY, zx: z.x, zy: z.y };
      this.capture(e.pointerId);
      return;
    }

    if (!this._enabled || this.pointerId !== null) return; // single active pointer
    if (e.pointerType === "mouse" && e.button !== 0) return;
    e.preventDefault();
    const [x, y] = this.toBoard(e.clientX, e.clientY);

    if (this.tool === "picker" || e.altKey) {
      this.onPick?.(sampleColor(this.board, x, y));
      return;
    }
    if (this.tool === "bucket") {
      this.sendFill(this.rgba, this.tolerance, x, y);
      this.redoStack = [];
      return;
    }
    if (this.tool === "polygon") {
      this.polygonClick(e, x, y);
      return;
    }

    this.pointerId = e.pointerId;
    this.capture(e.pointerId);
    if (isShape(this.tool)) {
      this.shape = { tool: this.tool, ax: x, ay: y, x, y, shift: e.shiftKey };
      this.preview();
      return;
    }
    if (this.tool === "lasso") {
      this.lasso = [x, y];
      this.preview();
      return;
    }
    this.redoStack = [];
    this.style = this.brushStyle(e);
    this.brushX = x;
    this.brushY = y;
    this.lastT = e.timeStamp;
    this.pr = this.initialPressure(e);
    this.beginAt(x, y);
    this.timer = setInterval(() => this.flush(), BATCH_MS);
  }

  private onMove(e: PointerEvent): void {
    if (e.pointerType === "touch" && this.touches.has(e.pointerId)) {
      this.touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
      if (this.pinch) {
        this.movePinch();
        return;
      }
    }
    if (this.pan && e.pointerId === this.pan.id && this.view) {
      const z = this.view.getZoom();
      const s = this.view.toBoard(1, 0)[0] - this.view.toBoard(0, 0)[0]; // board units per CSS px
      this.view.setZoom(z.k, this.pan.zx - (e.clientX - this.pan.x) * s, this.pan.zy - (e.clientY - this.pan.y) * s);
      return;
    }
    if (this.poly && this.pointerId === null) {
      this.measure();
      const [x, y] = this.toBoard(e.clientX, e.clientY);
      this.poly.hx = x;
      this.poly.hy = y;
      this.preview();
      return;
    }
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
    if (this.lasso) {
      for (const ev of list) {
        const [x, y] = this.toBoard(ev.clientX, ev.clientY);
        const n = this.lasso.length;
        const dx = x - (this.lasso[n - 2] ?? 0);
        const dy = y - (this.lasso[n - 1] ?? 0);
        if (dx * dx + dy * dy >= 16 && n < MAX_STROKE_POINTS * 2) this.lasso.push(x, y);
      }
      this.preview();
      return;
    }
    if (!this.style) return;
    let local: number[] = [];
    let localP: number[] = [];
    for (const ev of list) {
      const p = this.samplePoint(ev);
      if (!p) continue;
      const [x, y, pr] = p;
      local.push(x, y);
      localP.push(pr);
      this.pending.push(x, y);
      this.pendingP.push(pr);
      this.strokePoints++;
      if (this.strokePoints >= MAX_STROKE_POINTS) {
        this.board.points(this.slot, local, localP);
        local = [];
        localP = [];
        this.flush();
        this.board.end(this.slot);
        this.sendFn(encodeEnd());
        this.beginAt(x, y); // continue seamlessly from the same point
      }
    }
    if (local.length > 0) this.board.points(this.slot, local, localP);
  }

  private onUp(e: PointerEvent, addPoint: boolean): void {
    this.touches.delete(e.pointerId);
    if (this.pinch) {
      if (this.touches.size < 2) this.pinch = null;
      return;
    }
    if (this.pan && e.pointerId === this.pan.id) {
      this.pan = null;
      this.release(e.pointerId);
      return;
    }
    if (e.pointerId !== this.pointerId) return;
    const commit = addPoint && e.type === "pointerup";
    if (this.shape) {
      if (commit) {
        const [x, y] = this.toBoard(e.clientX, e.clientY);
        this.shape.x = x;
        this.shape.y = y;
        this.shape.shift = e.shiftKey;
        this.commitShape();
      }
      this.finishStroke();
      return;
    }
    if (this.lasso) {
      if (commit) this.commitLasso();
      this.finishStroke();
      return;
    }
    if (commit && this.style) {
      // Catch the stabilized brush up with the pointer so the line ends where the pen lifted.
      const [x, y] = this.toBoard(e.clientX, e.clientY);
      const dx = x - this.lastX;
      const dy = y - this.lastY;
      if (dx * dx + dy * dy >= MIN_DIST * MIN_DIST) {
        this.board.points(this.slot, [x, y], [this.pr]);
        this.pending.push(x, y);
        this.pendingP.push(this.pr);
      }
    }
    this.finishStroke();
  }

  private onWheel(e: WheelEvent): void {
    if (!this.navigable || !this.view) return;
    e.preventDefault();
    this.measure();
    const z = this.view.getZoom();
    const k = Math.min(8, Math.max(1, z.k * Math.exp(-e.deltaY * (e.deltaMode === 1 ? 0.05 : 0.0018))));
    this.zoomAround(e.clientX, e.clientY, k);
  }

  /** Zooms to k keeping the board point under (clientX, clientY) fixed. */
  private zoomAround(clientX: number, clientY: number, k: number): void {
    const v = this.view;
    if (!v) return;
    const [bx, by] = this.toBoardF(clientX, clientY);
    const z = v.getZoom();
    // Board point stays put: new pan = b − (b − pan)·(k0/k).
    const nx = bx - (bx - z.x) * (z.k / k);
    const ny = by - (by - z.y) * (z.k / k);
    v.setZoom(k, nx, ny);
    this.onZoom?.(v.getZoom().k);
  }

  private startPinch(): void {
    const v = this.view;
    if (!v) return;
    const [a, b] = [...this.touches.values()];
    if (!a || !b) return;
    const z = v.getZoom();
    this.pinch = {
      d: Math.max(1, Math.hypot(a.x - b.x, a.y - b.y)),
      mx: (a.x + b.x) / 2,
      my: (a.y + b.y) / 2,
      k: z.k,
      zx: z.x,
      zy: z.y,
    };
  }

  private movePinch(): void {
    const p = this.pinch;
    const v = this.view;
    if (!p || !v) return;
    const [a, b] = [...this.touches.values()];
    if (!a || !b) return;
    const d = Math.max(1, Math.hypot(a.x - b.x, a.y - b.y));
    const mx = (a.x + b.x) / 2;
    const my = (a.y + b.y) / 2;
    const k = Math.min(8, Math.max(1, (p.k * d) / p.d));
    // Board point under the starting midpoint (at the starting zoom) follows the fingers.
    v.setZoom(p.k, p.zx, p.zy);
    const [bx, by] = this.toBoardF(p.mx, p.my);
    v.setZoom(k, 0, 0);
    const [ux, uy] = this.toBoardF(mx, my); // board point under the new midpoint at pan 0
    v.setZoom(k, bx - ux, by - uy);
    this.onZoom?.(v.getZoom().k);
  }

  /** A second finger arrived mid-stroke: take the stroke back (it was the first finger of a pinch). */
  private abortForGesture(): void {
    if (this.style) {
      const id = this.pointerId;
      this.finishStroke();
      if (id !== null) this.release(id);
      this.board.undo(this.slot);
      this.sendFn(encodeUndo());
      return;
    }
    this.finishStroke();
  }

  private capture(id: number): void {
    try {
      this.el.setPointerCapture(id);
    } catch {
      /* ignore */
    }
  }

  private release(id: number): void {
    try {
      if (this.el.hasPointerCapture(id)) this.el.releasePointerCapture(id);
    } catch {
      /* ignore */
    }
  }

  // ---- brushes ----

  private brushStyle(e: PointerEvent): StrokeStyle {
    const t = this.tool;
    const kind = t === "marker" ? KIND_MARKER : t === "highlighter" ? KIND_HIGHLIGHTER : t === "eraser" ? KIND_ERASER : KIND_PEN;
    let flags = this.mirrorFlags();
    if (this.dashed && kind !== KIND_ERASER && kind !== KIND_HIGHLIGHTER) flags |= FLAG_DASHED;
    const pressure = kind !== KIND_ERASER && kind !== KIND_HIGHLIGHTER && !this.dashed &&
      (e.pointerType === "pen" || this.dynamic);
    if (pressure) flags |= FLAG_PRESSURE;
    const rgba: RGBA = kind === KIND_ERASER ? [0, 0, 0, 255] : [...this.rgba];
    if (kind === KIND_HIGHLIGHTER) rgba[3] = Math.min(rgba[3], 110);
    return { kind, flags, width: this.width, rgba };
  }

  private mirrorFlags(): number {
    return (this.mirror & 1 ? FLAG_MIRROR_X : 0) | (this.mirror & 2 ? FLAG_MIRROR_Y : 0);
  }

  private initialPressure(e: PointerEvent): number {
    if (e.pointerType === "pen" && e.pressure > 0) return Math.round(e.pressure * 255);
    return 200;
  }

  /** Stabilizes one raw sample; returns the point to add (with pressure) or null. */
  private samplePoint(ev: PointerEvent): [number, number, number] | null {
    const [rx, ry] = this.toBoardF(ev.clientX, ev.clientY);
    const r = STAB_RADIUS[this.stabilizer] ?? 0;
    const dx = rx - this.brushX;
    const dy = ry - this.brushY;
    const dist = Math.hypot(dx, dy);
    if (r > 0) {
      if (dist <= r) return null;
      const k = (dist - r) / dist;
      this.brushX += dx * k;
      this.brushY += dy * k;
    } else {
      this.brushX = rx;
      this.brushY = ry;
    }
    const x = Math.round(Math.min(BOARD_W, Math.max(0, this.brushX)));
    const y = Math.round(Math.min(BOARD_H, Math.max(0, this.brushY)));
    const mx = x - this.lastX;
    const my = y - this.lastY;
    if (mx * mx + my * my < MIN_DIST * MIN_DIST) return null;

    // Pressure: real pen pressure, else speed (faster = thinner), smoothed.
    let target = 200;
    if (ev.pointerType === "pen" && ev.pressure > 0) {
      target = ev.pressure * 255;
    } else if (this.dynamic) {
      const dt = Math.max(1, ev.timeStamp - this.lastT);
      const v = Math.hypot(mx, my) / dt; // board units per ms
      target = 255 * Math.min(1, Math.max(0.22, 1.1 - v * 0.45));
    }
    this.pr += (target - this.pr) * 0.35;
    this.lastT = ev.timeStamp;
    this.lastX = x;
    this.lastY = y;
    return [x, y, Math.round(this.pr)];
  }

  private beginAt(x: number, y: number): void {
    const style = this.style;
    if (!style) return;
    this.board.begin(this.slot, style, x, y);
    this.sendFn(encodeBegin2(style.kind, style.flags, style.width, style.rgba, x, y));
    this.pending = [];
    this.pendingP = [];
    this.strokePoints = 1;
    this.lastX = x;
    this.lastY = y;
  }

  private flush(): void {
    if (this.pending.length === 0) return;
    const pressure = this.style && (this.style.flags & FLAG_PRESSURE) !== 0;
    const frames = pressure ? encodePoints2(this.pending, this.pendingP) : encodePoints(this.pending);
    for (const f of frames) this.sendFn(f);
    this.pending = [];
    this.pendingP = [];
  }

  /** Applies and sends a complete stroke at once (shapes, lasso, polygon, redo). */
  private emitStroke(style: StrokeStyle, pts: number[], pressure?: number[]): void {
    if (pts.length < 2) return;
    const bx = pts[0] ?? 0;
    const by = pts[1] ?? 0;
    const rest = pts.slice(2);
    const hasP = (style.flags & FLAG_PRESSURE) !== 0;
    const restP = hasP ? (pressure ?? []).slice(1) : undefined;
    this.board.begin(this.slot, style, bx, by);
    if (rest.length > 0) this.board.points(this.slot, rest, restP);
    this.board.end(this.slot);
    this.sendFn(encodeBegin2(style.kind, style.flags, style.width, style.rgba, bx, by));
    if (rest.length > 0) {
      const frames = hasP ? encodePoints2(rest, restP ?? []) : encodePoints(rest);
      for (const f of frames) this.sendFn(f);
    }
    this.sendFn(encodeEnd());
  }

  private sendFill(rgba: RGBA, tol: number, x: number, y: number): void {
    this.board.fill(this.slot, [...rgba], tol, x, y);
    this.sendFn(encodeFill(rgba, tol, x, y));
  }

  // ---- shapes ----

  private shapeStyle(closed: boolean): StrokeStyle {
    const filled = closed && this.filled;
    let flags = this.mirrorFlags();
    if (closed) flags |= FLAG_CLOSED;
    if (this.dashed && !filled) flags |= FLAG_DASHED;
    return { kind: filled ? KIND_SHAPE_FILLED : KIND_SHAPE, flags, width: this.width, rgba: [...this.rgba] };
  }

  /** Current shape end point with Shift constraints applied. */
  private shapeEnd(): [number, number] {
    const s = this.shape;
    if (!s) return [0, 0];
    return s.shift ? constrain(s.tool, s.ax, s.ay, s.x, s.y) : [s.x, s.y];
  }

  private ensureOverlay(): HTMLCanvasElement | null {
    if (this.overlay?.isConnected) return this.overlay;
    if (!this.el.parentElement) return null;
    const o = document.createElement("canvas");
    o.className = "board-overlay";
    o.setAttribute("aria-hidden", "true");
    this.el.after(o);
    this.overlay = o;
    return o;
  }

  /** Redraws the live preview on the overlay (no network traffic). */
  private preview(): void {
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

    let pts: number[] | null = null;
    let closed = false;
    if (this.shape) {
      const s = this.shape;
      const [x, y] = this.shapeEnd();
      if (tooSmall(s.tool, s.ax, s.ay, x, y)) return;
      pts = shapePoints(s.tool, s.ax, s.ay, x, y);
      closed = isClosedShape(s.tool);
    } else if (this.lasso) {
      pts = this.lasso;
      closed = true;
    } else if (this.poly) {
      pts = [...this.poly.pts, this.poly.hx, this.poly.hy];
      closed = this.poly.pts.length >= 4;
    }
    if (!pts) return;

    // Same transform as the board view (fit × zoom), in device pixels.
    const [x0, y0] = this.view ? this.view.toScreen(0, 0) : [0, 0];
    const [x1] = this.view ? this.view.toScreen(1, 0) : [1, 0];
    const s = (x1 - x0) * dpr;
    ctx.setTransform(s, 0, 0, s, x0 * dpr, y0 * dpr);
    ctx.save();
    ctx.beginPath();
    ctx.rect(0, 0, BOARD_W, BOARD_H);
    ctx.clip();
    const style = this.shapeStyle(closed);
    drawStroke(ctx, { type: "stroke", author: this.slot, style, pts, open: false });
    if (this.poly) {
      // Vertex handles.
      ctx.fillStyle = "rgba(0,0,0,.55)";
      const r = 3 / ((x1 - x0) || 1);
      for (let i = 0; i < this.poly.pts.length; i += 2) {
        ctx.beginPath();
        ctx.arc(this.poly.pts[i] ?? 0, this.poly.pts[i + 1] ?? 0, r * (i === 0 ? 1.8 : 1), 0, Math.PI * 2);
        ctx.fill();
      }
    }
    ctx.restore();
  }

  private clearPreview(): void {
    const o = this.overlay;
    if (!o) return;
    const ctx = o.getContext("2d");
    ctx?.setTransform(1, 0, 0, 1, 0, 0);
    ctx?.clearRect(0, 0, o.width, o.height);
  }

  /** Clear the preview in the next frame, after the board painted the committed item. */
  private clearPreviewSoon(): void {
    requestAnimationFrame(() => {
      if (!this.shape && !this.lasso && !this.poly) this.clearPreview();
    });
  }

  private commitShape(): void {
    const s = this.shape;
    if (!s) return;
    const [x, y] = this.shapeEnd();
    if (tooSmall(s.tool, s.ax, s.ay, x, y)) return;
    this.redoStack = [];
    this.emitStroke(this.shapeStyle(isClosedShape(s.tool)), shapePoints(s.tool, s.ax, s.ay, x, y));
  }

  private commitLasso(): void {
    const pts = this.lasso;
    if (!pts || pts.length < 6) return;
    this.redoStack = [];
    this.emitStroke(this.shapeStyle(true), pts);
  }

  private polygonClick(e: PointerEvent, x: number, y: number): void {
    if (!this.poly) {
      this.poly = { pts: [x, y], hx: x, hy: y };
      this.preview();
      return;
    }
    const p = this.poly;
    const n = p.pts.length >> 1;
    // Click on (or near) the first vertex closes the polygon.
    if (n >= 3 && this.view) {
      const [fx, fy] = this.view.toScreen(p.pts[0] ?? 0, p.pts[1] ?? 0);
      const [lx, ly] = this.local(e.clientX, e.clientY);
      if (Math.hypot(fx - lx, fy - ly) <= SNAP_PX) {
        this.commitPolygon();
        return;
      }
    }
    const lx = p.pts[p.pts.length - 2] ?? 0;
    const ly = p.pts[p.pts.length - 1] ?? 0;
    if (Math.hypot(x - lx, y - ly) >= 3 && n < 200) p.pts.push(x, y);
    p.hx = x;
    p.hy = y;
    this.preview();
  }

  private commitPolygon(): void {
    const p = this.poly;
    this.poly = null;
    if (!p || p.pts.length < 6) {
      this.clearPreview();
      return;
    }
    // Doubled vertices keep corners sharp under the midpoint smoothing; close back to the start.
    const pts: number[] = [];
    for (let i = 0; i < p.pts.length; i += 2) pts.push(p.pts[i] ?? 0, p.pts[i + 1] ?? 0, p.pts[i] ?? 0, p.pts[i + 1] ?? 0);
    pts.push(p.pts[0] ?? 0, p.pts[1] ?? 0);
    this.redoStack = [];
    this.emitStroke(this.shapeStyle(true), pts);
    this.clearPreviewSoon();
  }

  private cancelPolygon(): void {
    if (!this.poly) return;
    this.poly = null;
    this.clearPreview();
  }

  private finishStroke(): void {
    if (this.pointerId === null) return;
    const id = this.pointerId;
    this.pointerId = null;
    if (this.shape || this.lasso) {
      // Shapes are only sent by commit*(); ending here otherwise discards them.
      this.shape = null;
      this.lasso = null;
      this.clearPreviewSoon();
      this.release(id);
      return;
    }
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
    this.flush();
    if (this.style) {
      this.board.end(this.slot);
      this.sendFn(encodeEnd());
    }
    this.style = null;
    this.release(id);
  }
}
