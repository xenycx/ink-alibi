// Countdown: tabular seconds + a draining bar. Bar width is driven by a CSS custom property
// written through CSSOM (CSP-safe). Optional screen-reader milestones and a per-second hook
// (the header timer card uses it for the last-five-seconds tick sound).
import { h, setText, setVar } from "./dom";
import { icon } from "./icons";
import { onTick } from "./ticker";
import { formatNum, t } from "../i18n";

export interface CountdownOpts {
  now: () => number;
  say?: (text: string) => void;
  /** CSS modifier class */
  variant?: "bar" | "big" | "inline" | "card";
  label?: string;
  /** Called once whenever the whole-second value changes (not on the first paint). */
  onSecond?: (sec: number) => void;
}

export class Countdown {
  readonly el: HTMLElement;
  private num: HTMLElement;
  private bar: HTMLElement;
  private deadline = 0;
  private total = 0;
  private lastSec = -1;
  private off: () => void;

  constructor(private opts: CountdownOpts) {
    this.num = h("span", { class: "cd-num" });
    this.bar = h("span", { class: "cd-fill" });
    const card = opts.variant === "card";
    this.el = h(
      "div",
      { class: `cd cd--${opts.variant ?? "bar"}`, role: "timer", "aria-label": opts.label },
      card ? h("span", { class: "cd-ic", "aria-hidden": "true" }, icon("clock")) : null,
      h("span", { class: "cd-track", "aria-hidden": "true" }, this.bar),
      this.num,
    );
    this.off = onTick(() => this.tick());
  }

  set(deadline: number, totalMs: number): void {
    if (deadline !== this.deadline) this.lastSec = -1;
    this.deadline = deadline;
    this.total = Math.max(totalMs, 1);
    this.el.hidden = deadline <= 0;
    this.tick();
  }

  private tick(): void {
    if (this.deadline <= 0) return;
    const left = Math.max(0, this.deadline - this.opts.now());
    const sec = Math.ceil(left / 1000);
    setText(this.num, formatNum(sec));
    setVar(this.bar, "--p", Math.min(1, left / this.total).toFixed(4));
    this.el.classList.toggle("is-low", sec <= 5 && sec > 0);
    if (sec !== this.lastSec) {
      if (this.lastSec !== -1) {
        if (this.opts.say && (sec === 30 || sec === 10 || sec === 5)) this.opts.say(t("timer.left", { n: sec }));
        this.opts.onSecond?.(sec);
      }
      this.lastSec = sec;
    }
  }

  destroy(): void {
    this.off();
  }
}
