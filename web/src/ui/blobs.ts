// Floating background blobs + small shared micro-motion helpers. See styles/blobs.css.
//
//   blobs.attach(viewEl)  move the single blob layer into the current view (App.mount does it)
//   blobs.scene(name)     home | lobby | reveal | drawing | voting | result | night | gameover | end
//   blobs.pulse()         one heartbeat (Shell calls it each second of the timer's last five)
//   wiggle(el)            one-shot wiggle of el's children (or el), staggered: room code on copy
//   staggerIn(root)       cards (.sheet) in root rise in one after another (screen enter)
//   .pop-in               CSS class (base.css) for rows / chips that should spring in on join
//
// Only transform/opacity animate. Paused while the tab is hidden; still under reduced motion and
// when the admin animation level is "off" (avatars' setAnimationLevel sets :root[data-anim]).
import "../styles/blobs.css";
import { h, s, setVar } from "./dom";
import { animationLevel } from "../avatars";

export type BlobScene = "home" | "lobby" | "reveal" | "drawing" | "voting" | "result" | "night" | "gameover" | "end";

const PATHS = [
  "M152 38c22 20 30 55 22 86s-36 56-70 58-66-16-78-48 2-72 30-92 74-24 96-4z",
  "M140 30c30 14 44 50 36 84s-30 64-64 66-62-20-72-54 6-62 30-82 40-28 70-14z",
  "M160 60c18 30 10 70-14 96s-64 32-92 14-40-58-28-92 40-52 74-50 48 2 60 32z",
  "M120 22c34 6 62 34 62 70s-22 74-58 84-74-8-90-42-6-74 22-96 30-22 64-16z",
  "M150 44c24 22 32 60 16 90s-52 48-86 40-58-36-60-70 20-62 52-72 54-10 78 12z",
];

const REDUCED = matchMedia("(prefers-reduced-motion: reduce)");

function still(): boolean {
  return REDUCED.matches || animationLevel() === "off";
}

class BlobLayer {
  readonly el: HTMLElement;
  private pulser: HTMLElement;

  constructor() {
    const blobs = PATHS.map((d, i) =>
      h(
        "div",
        { class: `blob blob--${i + 1}` },
        h("div", { class: "blob-drift" }, h("div", { class: "blob-morph" }, s("svg", { viewBox: "0 0 200 200", "aria-hidden": "true", focusable: "false" }, s("path", { d })))),
      ),
    );
    this.pulser = h("div", { class: "blobs-pulse" }, blobs);
    this.el = h("div", { class: "blobs", "aria-hidden": "true", "data-scene": "home" }, this.pulser);
    document.addEventListener("visibilitychange", () => this.el.classList.toggle("is-paused", document.hidden));
    this.el.classList.toggle("is-paused", document.hidden);
  }

  /** Put the layer behind `view` (first child). Keeps the drift phase continuous across views. */
  attach(view: HTMLElement): void {
    // one shared clock: a negative delay equal to "now" makes every re-insert resume where it was
    setVar(this.el, "--blob-t", `${(-(performance.now() / 1000) % 3600).toFixed(2)}s`);
    view.classList.add("has-blobs");
    if (view.firstChild !== this.el) view.prepend(this.el);
  }

  scene(name: BlobScene): void {
    if (this.el.dataset.scene !== name) this.el.dataset.scene = name;
  }

  pulse(): void {
    if (still() || document.hidden) return;
    this.pulser.classList.remove("is-pulse");
    void this.pulser.offsetWidth;
    this.pulser.classList.add("is-pulse");
  }
}

export const blobs = new BlobLayer();

/**
 * One-shot wiggle: each element child of `el` (e.g. the four room-code letter boxes) hops and
 * tilts, staggered 70 ms; an element without children wiggles itself. No-op when motion is off.
 */
export function wiggle(el: HTMLElement): void {
  if (still()) return;
  const parts = el.children.length ? [...el.children] : [el];
  parts.forEach((p, i) => {
    if (!(p instanceof HTMLElement)) return;
    p.classList.remove("wiggle");
    void p.offsetWidth;
    setVar(p, "--wg-i", i);
    p.classList.add("wiggle");
    const done = (e: AnimationEvent) => {
      if (e.target !== p) return;
      p.classList.remove("wiggle");
      p.removeEventListener("animationend", done);
    };
    p.addEventListener("animationend", done);
  });
}

/**
 * Cards in `root` (default selector `.sheet`) rise in one after another. Cards that already run
 * their own entrance animation (reveal card, game-over cards) are left alone.
 */
export function staggerIn(root: HTMLElement, selector = ".sheet", max = 8): void {
  if (still()) return;
  const items = [...root.querySelectorAll<HTMLElement>(selector)].filter((el) => getComputedStyle(el).animationName === "none").slice(0, max);
  items.forEach((el, i) => {
    setVar(el, "--st-i", i);
    el.classList.add("stagger-in");
    const done = (e: AnimationEvent) => {
      if (e.target !== el) return;
      el.classList.remove("stagger-in");
      el.removeEventListener("animationend", done);
    };
    el.addEventListener("animationend", done);
  });
}
