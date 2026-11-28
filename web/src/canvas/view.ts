// CanvasView — renders one BoardModel into a <canvas>.
//
// * The backing store matches the element's CSS box × devicePixelRatio (capped at 2).
// * The 1000×750 board is fitted into that box keeping 4:3 (centred, letterboxed in paper colour
//   if the element is not exactly 4:3). If the element has no CSS aspect-ratio, 4 / 3 is set.
// * "append" changes draw only the segments added since the last frame; "redraw", resize and
//   attach trigger a full repaint. All views share ONE requestAnimationFrame and ONE
//   ResizeObserver, so dozens of mini canvases stay cheap (idle views cost nothing).
// * Curves: quadratic Béziers through segment midpoints; round caps & joins.
// * The canvas is transparent: the paper (a cosmetic) is the element's CSS background
//   (.board-canvas[data-paper]), and the eraser cuts strokes away (destination-out) to show it.
// * Optional pen tip: an element moved to the head of the stroke being drawn right now.

import type { BoardModel, Stroke } from "./model";
import { BOARD_H, BOARD_W, ERASER, PALETTE, SIZES } from "./palette";

const MAX_DPR = 2;

/** Maps an element box (any unit) to the fitted board: scale and offsets in the same unit. */
export function fitBoard(w: number, h: number): { scale: number; ox: number; oy: number } {
  const scale = Math.max(1e-6, Math.min(w / BOARD_W, h / BOARD_H));
  return { scale, ox: (w - BOARD_W * scale) / 2, oy: (h - BOARD_H * scale) / 2 };
}

// ---- shared scheduler ----
const dirty = new Set<CanvasView>();
let rafId = 0;
function schedule(v: CanvasView): void {
  dirty.add(v);
  if (rafId === 0) rafId = requestAnimationFrame(flushAll);
}
function flushAll(): void {
  rafId = 0;
  const views = [...dirty];
  dirty.clear();
  for (const v of views) v.flush();
}

// ---- shared resize observer ----
const byEl = new WeakMap<Element, CanvasView>();
let ro: ResizeObserver | null = null;
function observer(): ResizeObserver {
  if (!ro) {
    ro = new ResizeObserver((entries) => {
      for (const e of entries) {
        const v = byEl.get(e.target);
        if (!v) continue;
        const box = e.contentBoxSize?.[0];
        const w = box ? box.inlineSize : e.contentRect.width;
        const h = box ? box.blockSize : e.contentRect.height;
        v.resized(w, h);
      }
    });
  }
  return ro;
}

interface DrawState {
  /** Index of the last point whose outgoing curve has been drawn up to its midpoint (0 = only the start dot). */
  done: number;
  finished: boolean;
}

export class CanvasView {
  private readonly el: HTMLCanvasElement;
  private readonly ctx: CanvasRenderingContext2D;
  private board: BoardModel | null = null;
  private unsub: (() => void) | null = null;
  private needFull = true;
  private cssW = 0;
  private cssH = 0;
  private state = new WeakMap<Stroke, DrawState>();
  /** Strokes before this index are fully finished and drawn. */
  private scanFrom = 0;
  private destroyed = false;
  private tip: HTMLElement | null = null;
  private tipTimer: ReturnType<typeof setTimeout> | undefined;

  constructor(el: HTMLCanvasElement, board?: BoardModel) {
    this.el = el;
    const ctx = el.getContext("2d");
    if (!ctx) throw new Error("2D canvas unavailable");
    this.ctx = ctx;
    if (getComputedStyle(el).aspectRatio === "auto") el.style.aspectRatio = "4 / 3";
    // Intrinsic size 4:3 until the first measurement.
    el.width = BOARD_W;
    el.height = BOARD_H;
    byEl.set(el, this);
    observer().observe(el);
    if (board) this.attach(board);
    else schedule(this);
  }

  attach(board: BoardModel): void {
    if (this.destroyed) return;
    this.unsub?.();
    this.board = board;
    this.unsub = board.onChange((kind) => {
      if (kind === "redraw") this.needFull = true;
      schedule(this);
    });
    this.needFull = true;
    schedule(this);
  }

  /** Paper cosmetic (economy item id; undefined = plain paper). */
  setPaper(id: string | undefined): void {
    if (id) this.el.dataset.paper = id;
    else delete this.el.dataset.paper;
  }

  /**
   * Pen-tip element shown at the head of the stroke in progress (other players' boards). It is
   * positioned inside the canvas's offset parent; null removes it.
   */
  setTip(tip: HTMLElement | null): void {
    if (this.tip && this.tip !== tip) this.tip.hidden = true;
    this.tip = tip;
    if (tip) {
      tip.hidden = true;
      schedule(this);
    }
  }

  private moveTip(): void {
    const tip = this.tip;
    const board = this.board;
    if (!tip || !board) return;
    let open: Stroke | undefined;
    for (let i = board.strokes.length - 1; i >= 0 && i >= board.strokes.length - 4; i--) {
      const s = board.strokes[i];
      if (s?.open && s.pts.length >= 2) {
        open = s;
        break;
      }
    }
    clearTimeout(this.tipTimer);
    if (!open) {
      this.tipTimer = setTimeout(() => {
        if (this.tip) this.tip.hidden = true;
      }, 350);
      return;
    }
    const n = open.pts.length;
    const { scale, ox, oy } = fitBoard(this.cssW, this.cssH);
    const x = this.el.offsetLeft + ox + (open.pts[n - 2] ?? 0) * scale;
    const y = this.el.offsetTop + oy + (open.pts[n - 1] ?? 0) * scale;
    tip.style.transform = `translate(${x.toFixed(1)}px, ${y.toFixed(1)}px)`;
    tip.hidden = false;
  }

  destroy(): void {
    if (this.destroyed) return;
    this.destroyed = true;
    clearTimeout(this.tipTimer);
    this.unsub?.();
    this.unsub = null;
    this.board = null;
    dirty.delete(this);
    ro?.unobserve(this.el);
    byEl.delete(this.el);
  }

  /** @internal called by the shared ResizeObserver. */
  resized(w: number, h: number): void {
    if (this.destroyed) return;
    if (w === this.cssW && h === this.cssH) return;
    this.cssW = w;
    this.cssH = h;
    this.needFull = true;
    schedule(this);
  }

  /** @internal called by the shared rAF scheduler. */
  flush(): void {
    if (this.destroyed) return;
    if (this.needFull) this.repaint();
    else this.drawIncrement();
    if (this.tip) this.moveTip();
  }

  private setup(): number {
    const dpr = Math.min(MAX_DPR, Math.max(1, window.devicePixelRatio || 1));
    const bw = Math.max(1, Math.round(this.cssW * dpr));
    const bh = Math.max(1, Math.round(this.cssH * dpr));
    if (this.el.width !== bw) this.el.width = bw;
    if (this.el.height !== bh) this.el.height = bh;
    const ctx = this.ctx;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.clearRect(0, 0, bw, bh);
    const { scale, ox, oy } = fitBoard(bw, bh);
    ctx.setTransform(scale, 0, 0, scale, ox, oy);
    ctx.beginPath();
    ctx.rect(0, 0, BOARD_W, BOARD_H);
    ctx.clip();
    ctx.lineCap = "round";
    ctx.lineJoin = "round";
    return scale;
  }

  private repaint(): void {
    if (this.cssW <= 0 || this.cssH <= 0) return; // hidden: wait for a real size
    this.needFull = false;
    // Assigning width resets the whole context state (transform, clip) before setup().
    this.el.width = this.el.width;
    this.setup();
    this.state = new WeakMap();
    this.scanFrom = 0;
    this.drawIncrement();
  }

  private drawIncrement(): void {
    const board = this.board;
    if (!board || this.cssW <= 0 || this.cssH <= 0) return;
    const strokes = board.strokes;
    let allFinishedPrefix = true;
    for (let i = this.scanFrom; i < strokes.length; i++) {
      const s = strokes[i];
      if (!s) continue;
      const finished = this.drawStroke(s);
      if (allFinishedPrefix) {
        if (finished) this.scanFrom = i + 1;
        else allFinishedPrefix = false;
      }
    }
  }

  /** Draws what is new on `s`. Returns true when the stroke is complete on screen. */
  private drawStroke(s: Stroke): boolean {
    let st = this.state.get(s);
    const pts = s.pts;
    const n = pts.length >> 1;
    if (n === 0) return !s.open;
    const ctx = this.ctx;
    const erase = s.color === ERASER;
    const color = erase ? "#000" : (PALETTE[s.color] ?? PALETTE[1] ?? "#000");
    const width = SIZES[s.size] ?? 10;
    ctx.globalCompositeOperation = erase ? "destination-out" : "source-over";
    if (!st) {
      st = { done: 0, finished: false };
      this.state.set(s, st);
      // Start dot (identical to a round cap; covered by the line when the stroke continues).
      ctx.fillStyle = color;
      ctx.beginPath();
      ctx.arc(pts[0] ?? 0, pts[1] ?? 0, width / 2, 0, Math.PI * 2);
      ctx.fill();
    }
    if (st.finished) return true;

    const X = (i: number): number => pts[i * 2] ?? 0;
    const Y = (i: number): number => pts[i * 2 + 1] ?? 0;
    const midX = (i: number): number => (X(i) + X(i + 1)) / 2;
    const midY = (i: number): number => (Y(i) + Y(i + 1)) / 2;

    // Curve is drawn up to midpoint(done, done+1), or to point 0 when done = 0.
    const last = n - 1;
    const target = last - 1; // latest point whose outgoing midpoint exists
    const closing = !s.open;
    if (target > st.done || (closing && last > 0)) {
      ctx.strokeStyle = color;
      ctx.lineWidth = width;
      ctx.beginPath();
      if (st.done === 0) ctx.moveTo(X(0), Y(0));
      else ctx.moveTo(midX(st.done), midY(st.done));
      for (let i = Math.max(1, st.done + 1); i <= target; i++) {
        ctx.quadraticCurveTo(X(i), Y(i), midX(i), midY(i));
      }
      if (target > st.done) st.done = target;
      if (closing && last > 0) ctx.lineTo(X(last), Y(last));
      ctx.stroke();
    }
    if (closing) st.finished = true;
    return st.finished;
  }
}
