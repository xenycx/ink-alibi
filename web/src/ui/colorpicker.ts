// HSV colour picker popover: saturation/value square, hue strip, hex field, recent colours and
// preset swatches (base colours + the equipped cosmetic palette).

import { h, setVar } from "./dom";
import { t } from "../i18n";

type RGB = [number, number, number];

export function rgbToHsv([r, g, b]: RGB): [number, number, number] {
  const rr = r / 255;
  const gg = g / 255;
  const bb = b / 255;
  const max = Math.max(rr, gg, bb);
  const min = Math.min(rr, gg, bb);
  const d = max - min;
  let hh = 0;
  if (d > 0) {
    if (max === rr) hh = ((gg - bb) / d) % 6;
    else if (max === gg) hh = (bb - rr) / d + 2;
    else hh = (rr - gg) / d + 4;
    hh *= 60;
    if (hh < 0) hh += 360;
  }
  return [hh, max === 0 ? 0 : d / max, max];
}

export function hsvToRgb(hh: number, s: number, v: number): RGB {
  const c = v * s;
  const x = c * (1 - Math.abs(((hh / 60) % 2) - 1));
  const m = v - c;
  const [r, g, b] =
    hh < 60 ? [c, x, 0] : hh < 120 ? [x, c, 0] : hh < 180 ? [0, c, x] : hh < 240 ? [0, x, c] : hh < 300 ? [x, 0, c] : [c, 0, x];
  return [Math.round((r + m) * 255), Math.round((g + m) * 255), Math.round((b + m) * 255)];
}

export function hexOf([r, g, b]: RGB): string {
  return "#" + [r, g, b].map((v) => v.toString(16).padStart(2, "0")).join("");
}

export function parseHex(s: string): RGB | null {
  let v = s.trim().replace(/^#/, "");
  if (/^[0-9a-f]{3}$/i.test(v)) v = v.split("").map((c) => c + c).join("");
  if (!/^[0-9a-f]{6}$/i.test(v)) return null;
  const n = parseInt(v, 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

/** Drag helper: calls fn with the pointer position as 0..1 fractions of el. */
function drag(el: HTMLElement, fn: (fx: number, fy: number) => void): void {
  const at = (e: PointerEvent): void => {
    const r = el.getBoundingClientRect();
    fn(Math.min(1, Math.max(0, (e.clientX - r.left) / (r.width || 1))), Math.min(1, Math.max(0, (e.clientY - r.top) / (r.height || 1))));
  };
  el.addEventListener("pointerdown", (e) => {
    e.preventDefault();
    try {
      el.setPointerCapture(e.pointerId);
    } catch {
      /* ignore */
    }
    at(e);
  });
  el.addEventListener("pointermove", (e) => {
    if (el.hasPointerCapture(e.pointerId)) at(e);
  });
}

export class ColorPicker {
  readonly el: HTMLElement;
  private hsv: [number, number, number] = [0, 0, 0];
  private readonly sv: HTMLElement;
  private readonly svDot: HTMLElement;
  private readonly hue: HTMLElement;
  private readonly hueDot: HTMLElement;
  private readonly hex: HTMLInputElement;
  private readonly recentRow: HTMLElement;
  private readonly presetRow: HTMLElement;

  constructor(private readonly onChange: (rgb: RGB, final: boolean) => void) {
    this.svDot = h("span", { class: "cp-sv-dot", "aria-hidden": "true" });
    this.sv = h("div", { class: "cp-sv", role: "slider", "aria-label": t("draw.colorPick"), tabindex: "0" }, this.svDot);
    this.hueDot = h("span", { class: "cp-hue-dot", "aria-hidden": "true" });
    this.hue = h("div", { class: "cp-hue", role: "slider", "aria-label": t("draw.hue"), tabindex: "0" }, this.hueDot);
    this.hex = h("input", { class: "cp-hex", type: "text", maxlength: "7", spellcheck: "false", autocomplete: "off", "aria-label": "Hex" });
    this.recentRow = h("div", { class: "cp-row cp-recent", role: "group", "aria-label": t("draw.recent") });
    this.presetRow = h("div", { class: "cp-row cp-presets", role: "group", "aria-label": t("draw.colors") });
    this.el = h(
      "div",
      { class: "cp", role: "dialog", "aria-label": t("draw.colorPick") },
      this.sv,
      this.hue,
      h("div", { class: "cp-hexrow" }, h("span", { class: "cp-preview", "aria-hidden": "true" }), this.hex),
      this.recentRow,
      this.presetRow,
    );

    drag(this.sv, (fx, fy) => {
      this.hsv = [this.hsv[0], fx, 1 - fy];
      this.emit(false);
    });
    drag(this.hue, (fx) => {
      this.hsv = [fx * 359.9, this.hsv[1], this.hsv[2]];
      this.emit(false);
    });
    for (const el of [this.sv, this.hue]) {
      el.addEventListener("pointerup", () => this.emit(true));
    }
    this.sv.addEventListener("keydown", (e) => this.keySv(e));
    this.hue.addEventListener("keydown", (e) => {
      const d = e.key === "ArrowRight" || e.key === "ArrowUp" ? 5 : e.key === "ArrowLeft" || e.key === "ArrowDown" ? -5 : 0;
      if (!d) return;
      e.preventDefault();
      this.hsv = [(this.hsv[0] + d + 360) % 360, this.hsv[1], this.hsv[2]];
      this.emit(true);
    });
    this.hex.addEventListener("input", () => {
      const rgb = parseHex(this.hex.value);
      if (!rgb) return;
      this.hsv = rgbToHsv(rgb);
      this.paint(false);
      this.onChange(rgb, true);
    });
  }

  private keySv(e: KeyboardEvent): void {
    const [hh, s, v] = this.hsv;
    const step = 0.05;
    let ns = s;
    let nv = v;
    if (e.key === "ArrowRight") ns = Math.min(1, s + step);
    else if (e.key === "ArrowLeft") ns = Math.max(0, s - step);
    else if (e.key === "ArrowUp") nv = Math.min(1, v + step);
    else if (e.key === "ArrowDown") nv = Math.max(0, v - step);
    else return;
    e.preventDefault();
    this.hsv = [hh, ns, nv];
    this.emit(true);
  }

  private emit(final: boolean): void {
    this.paint(true);
    this.onChange(hsvToRgb(...this.hsv), final);
  }

  /** Shows rgb (keeps the hue when the colour is grey). */
  set(rgb: RGB): void {
    const [hh, s, v] = rgbToHsv(rgb);
    this.hsv = [s === 0 || v === 0 ? this.hsv[0] : hh, s, v];
    this.paint(true);
  }

  private paint(writeHex: boolean): void {
    const [hh, s, v] = this.hsv;
    const rgb = hsvToRgb(hh, s, v);
    setVar(this.el, "--cp-hue", `hsl(${hh.toFixed(1)} 100% 50%)`);
    setVar(this.el, "--cp-color", hexOf(rgb));
    this.svDot.style.left = `${(s * 100).toFixed(2)}%`;
    this.svDot.style.top = `${((1 - v) * 100).toFixed(2)}%`;
    this.hueDot.style.left = `${((hh / 360) * 100).toFixed(2)}%`;
    this.sv.setAttribute("aria-valuetext", hexOf(rgb));
    this.hue.setAttribute("aria-valuenow", String(Math.round(hh)));
    if (writeHex && document.activeElement !== this.hex) this.hex.value = hexOf(rgb);
  }

  /** Recent colours and presets (hex strings). */
  setSwatches(recent: readonly string[], presets: readonly string[]): void {
    const mk = (hex: string): HTMLButtonElement => {
      const b = h("button", { class: "swatch cp-swatch", type: "button", "aria-label": hex, title: hex });
      setVar(b, "--sw", hex);
      b.addEventListener("click", () => {
        const rgb = parseHex(hex);
        if (!rgb) return;
        this.set(rgb);
        this.onChange(rgb, true);
      });
      return b;
    };
    this.recentRow.replaceChildren(...recent.map(mk));
    this.recentRow.hidden = recent.length === 0;
    this.presetRow.replaceChildren(...presets.map(mk));
  }
}
