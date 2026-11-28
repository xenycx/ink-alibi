// DrawInput — pointer input for MY board.
// Draws locally at once (author = opts.slot), sends BEGIN immediately, POINTS batched every
// 40 ms, END on release. Strokes longer than 2000 points are split automatically.

import { encodeBegin, encodeClear, encodeEnd, encodePoints, encodeUndo } from "../net/codec";
import type { BoardModel } from "./model";
import { BOARD_H, BOARD_W } from "./palette";
import { fitBoard } from "./view";

const BATCH_MS = 40;
const MIN_DIST = 2;
const MAX_STROKE_POINTS = 2000;

export interface DrawInputOptions { slot: number; send: (b: Uint8Array) => void }

export class DrawInput {
  color = 1;
  size = 1;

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
    this.beginAt(x, y);
    this.timer = setInterval(() => this.flush(), BATCH_MS);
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
