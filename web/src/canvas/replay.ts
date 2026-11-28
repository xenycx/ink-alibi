// ReplayPlayer — plays a LOG frame (kind=replay) with a time scrubber.
// State at time t = every entry with entry.t <= t applied in order. Forward seeks apply only the
// new entries; backward seeks reset the model and rebuild. Boards for every canvas in the log
// exist from construction, so views can be attached immediately.

import type { LogFrame, RelayFrame } from "../net/codec";
import { CanvasModel } from "./model";

export class ReplayPlayer {
  readonly model = new CanvasModel();
  readonly duration: number;
  private readonly entries: { t: number; frame: RelayFrame }[];
  private idx = 0;
  private _time = 0;
  private _playing = false;
  private speed = 4;
  private raf = 0;
  private lastTs = 0;
  private readonly ticks = new Set<(ms: number) => void>();

  constructor(log: LogFrame) {
    // Stable sort by t (server order is authoritative for equal t).
    this.entries = log.entries
      .map((e, i) => ({ e, i }))
      .sort((a, b) => a.e.t - b.e.t || a.i - b.i)
      .map(({ e }) => e);
    let maxT = 0;
    for (const e of this.entries) {
      if (e.t > maxT) maxT = e.t;
      this.model.board(e.frame.canvas);
    }
    this.duration = Math.max(log.durationMs, maxT);
    this.applyUpTo(0);
  }

  get time(): number { return this._time; }
  get playing(): boolean { return this._playing; }

  seek(ms: number): void {
    const t = Math.min(this.duration, Math.max(0, Number.isFinite(ms) ? ms : 0));
    if (t < this._time) {
      this.model.reset();
      this.idx = 0;
    }
    this.applyUpTo(t);
    this._time = t;
    this.emitTick();
  }

  play(speed = 4): void {
    this.speed = speed > 0 ? speed : 4;
    if (this._time >= this.duration) this.seek(0);
    if (this._playing) return;
    this._playing = true;
    this.lastTs = 0;
    this.raf = requestAnimationFrame(this.step);
  }

  pause(): void {
    if (!this._playing) return;
    this._playing = false;
    cancelAnimationFrame(this.raf);
    this.raf = 0;
    this.emitTick();
  }

  onTick(fn: (ms: number) => void): () => void {
    this.ticks.add(fn);
    return () => {
      this.ticks.delete(fn);
    };
  }

  destroy(): void {
    this._playing = false;
    cancelAnimationFrame(this.raf);
    this.raf = 0;
    this.ticks.clear();
  }

  private readonly step = (ts: number): void => {
    if (!this._playing) return;
    const dt = this.lastTs === 0 ? 0 : Math.min(250, ts - this.lastTs);
    this.lastTs = ts;
    const next = this._time + dt * this.speed;
    if (next >= this.duration) {
      this.seek(this.duration);
      this._playing = false;
      this.raf = 0;
      this.emitTick();
      return;
    }
    this.seek(next);
    this.raf = requestAnimationFrame(this.step);
  };

  private applyUpTo(t: number): void {
    const list = this.entries;
    while (this.idx < list.length) {
      const e = list[this.idx];
      if (!e || e.t > t) break;
      this.model.apply(e.frame);
      this.idx++;
    }
  }

  private emitTick(): void {
    for (const fn of this.ticks) fn(this._time);
  }
}
