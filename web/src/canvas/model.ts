// Stroke models.

import type { RelayFrame } from "../net/codec";

export interface Stroke { author: number; color: number; size: number; pts: number[]; open: boolean }

export type ChangeKind = "append" | "redraw";

/** All strokes of one canvas, in z-order. */
export class BoardModel {
  readonly strokes: Stroke[] = [];
  version = 0;
  private readonly openBy = new Map<number, Stroke>();
  private readonly listeners = new Set<(kind: ChangeKind) => void>();

  begin(author: number, color: number, size: number, x: number, y: number): void {
    const prev = this.openBy.get(author);
    if (prev) prev.open = false;
    const s: Stroke = { author, color, size, pts: [x, y], open: true };
    this.strokes.push(s);
    this.openBy.set(author, s);
    this.changed("append");
  }

  points(author: number, flat: number[]): void {
    const s = this.openBy.get(author);
    if (!s || flat.length < 2) return;
    const n = flat.length - (flat.length % 2);
    for (let i = 0; i < n; i++) s.pts.push(flat[i] ?? 0);
    this.changed("append");
  }

  end(author: number): void {
    const s = this.openBy.get(author);
    if (!s) return;
    s.open = false;
    this.openBy.delete(author);
    // "append": a view finishes the stroke's last segment (curve tail) on end.
    this.changed("append");
  }

  /** Removes the last stroke on this board by `author` (open or closed). */
  undo(author: number): void {
    for (let i = this.strokes.length - 1; i >= 0; i--) {
      const s = this.strokes[i];
      if (s && s.author === author) {
        this.strokes.splice(i, 1);
        if (this.openBy.get(author) === s) this.openBy.delete(author);
        this.changed("redraw");
        return;
      }
    }
  }

  clear(): void {
    if (this.strokes.length === 0 && this.openBy.size === 0) return;
    this.strokes.length = 0;
    this.openBy.clear();
    this.changed("redraw");
  }

  onChange(fn: (kind: ChangeKind) => void): () => void {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  }

  private changed(kind: ChangeKind): void {
    this.version++;
    for (const fn of this.listeners) fn(kind);
  }
}

/** All boards of a room keyed by canvas id (owner slot, or 255 for the shared canvas). */
export class CanvasModel {
  private readonly map = new Map<number, BoardModel>();

  board(canvas: number): BoardModel {
    let b = this.map.get(canvas);
    if (!b) {
      b = new BoardModel();
      this.map.set(canvas, b);
    }
    return b;
  }

  apply(f: RelayFrame): void {
    const b = this.board(f.canvas);
    switch (f.op) {
      case 1:
        b.begin(f.author, f.color ?? 1, f.size ?? 1, f.x ?? 0, f.y ?? 0);
        break;
      case 2:
        if (f.points) b.points(f.author, f.points);
        break;
      case 3:
        b.end(f.author);
        break;
      case 4:
        b.undo(f.author);
        break;
      case 5:
        b.clear();
        break;
    }
  }

  /** Clears every board. Board instances are kept so attached views stay valid. */
  reset(): void {
    for (const b of this.map.values()) b.clear();
  }

  boards(): Map<number, BoardModel> {
    return this.map;
  }
}
