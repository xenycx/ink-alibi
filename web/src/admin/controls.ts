// The admin console's own controls, matching the game's shared look (base.css): springy
// toggles with a ✓ / ✕ knob, rounded checkboxes, thick gradient sliders with a bean thumb and
// a value bubble, and pill steppers. Fill levels are set through CSSOM (style.setProperty),
// never style attributes, so the strict CSP holds.
import { h, icon, type Props } from "./dom";

let uid = 0;
const nextId = (p: string): string => `${p}-${++uid}`;

/** A bare switch input (checkbox role=switch). Style it by its `tgl` class. */
export function switchInput(props: Props = {}): HTMLInputElement {
  const extra = typeof props.class === "string" ? ` ${props.class}` : "";
  return h("input", { ...props, type: "checkbox", role: "switch", class: `tgl${extra}` });
}

/** Label + switch row: `[switch] Label`, optional hint under the label. */
export function toggleRow(label: string, opts: { hint?: string; checked?: boolean; onChange?: () => void; id?: string } = {}): { wrap: HTMLElement; el: HTMLInputElement } {
  const id = opts.id ?? nextId("tgl");
  const el = switchInput({ id, checked: opts.checked ?? false });
  if (opts.onChange) el.addEventListener("change", opts.onChange);
  const hint = opts.hint ? h("small", { class: "field__hint", id: `${id}-hint` }, opts.hint) : null;
  if (hint) el.setAttribute("aria-describedby", hint.id);
  return { wrap: h("div", { class: "tgl-row" }, el, h("label", { for: id }, label), hint), el };
}

/** A rounded checkbox with an animated check. */
export function checkbox(props: Props = {}): HTMLInputElement {
  const extra = typeof props.class === "string" ? ` ${props.class}` : "";
  return h("input", { ...props, type: "checkbox", class: `cbox${extra}` });
}

export interface Range {
  wrap: HTMLElement;
  el: HTMLInputElement;
  /** Re-read the value (call after setting `el.value` from code). */
  sync(): void;
}

/** A thick gradient slider with a squishy thumb and a value bubble while dragging. */
export function range(props: Props, format: (v: number) => string = String): Range {
  const el = h("input", { ...props, type: "range", class: "rng__input" });
  const bubble = h("output", { class: "rng__bubble", "aria-hidden": "true" });
  const wrap = h("span", { class: "rng" }, el, bubble);
  const sync = (): void => {
    const min = Number(el.min || 0);
    const max = Number(el.max || 100);
    const v = Number(el.value);
    const f = max > min ? Math.min(1, Math.max(0, (v - min) / (max - min))) : 0;
    wrap.style.setProperty("--f", f.toFixed(4));
    bubble.textContent = format(v);
  };
  el.addEventListener("input", sync);
  sync();
  return { wrap, el, sync };
}

export interface Stepper {
  wrap: HTMLElement;
  el: HTMLInputElement;
  /** Re-read the value and bounds (call after setting `el.value` from code). */
  sync(): void;
}

/** Pill − value + stepper around a numeric input. The input stays typeable. */
export function stepper(o: { id?: string; min: number; max: number; step?: number; unit?: string; label: string; onInput?: () => void }): Stepper {
  const id = o.id ?? nextId("stp");
  const step = o.step ?? 1;
  const el = h("input", {
    id, type: "number", class: "stepper-value", min: o.min, max: o.max, step, inputmode: "numeric", required: true,
  });
  const dec = h("button", { type: "button", class: "stepper-btn", "aria-label": `Decrease ${o.label}`, tabindex: -1 }, icon("minus"));
  const inc = h("button", { type: "button", class: "stepper-btn", "aria-label": `Increase ${o.label}`, tabindex: -1 }, icon("plus"));
  const sync = (): void => {
    const v = Number(el.value);
    const min = Number(el.min);
    const max = Number(el.max);
    dec.disabled = el.disabled || !Number.isFinite(v) || v <= min;
    inc.disabled = el.disabled || !Number.isFinite(v) || v >= max;
  };
  const bump = (dir: 1 | -1): void => {
    const min = Number(el.min);
    const max = Number(el.max);
    const cur = Number(el.value);
    const base = Number.isFinite(cur) ? cur : min;
    const next = Math.min(max, Math.max(min, Math.round(base) + dir * step));
    if (next === cur) return;
    el.value = String(next);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
    sync();
  };
  const pop = (btn: HTMLButtonElement): void => {
    btn.classList.remove("is-bump");
    void btn.offsetWidth; // restart the animation
    btn.classList.add("is-bump");
  };
  for (const btn of [dec, inc]) btn.addEventListener("animationend", () => btn.classList.remove("is-bump"));
  dec.addEventListener("click", () => {
    pop(dec);
    bump(-1);
  });
  inc.addEventListener("click", () => {
    pop(inc);
    bump(1);
  });
  el.addEventListener("input", () => {
    sync();
    o.onInput?.();
  });
  // tidy a typed value on blur
  el.addEventListener("change", () => {
    const v = Math.round(Number(el.value));
    if (!Number.isFinite(v)) return;
    const c = Math.min(Number(el.max), Math.max(Number(el.min), v));
    if (String(c) !== el.value) {
      el.value = String(c);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    }
  });
  const wrap = h("div", { class: "stepper" }, dec, el, o.unit ? h("span", { class: "stepper-unit", "aria-hidden": "true" }, o.unit) : null, inc);
  sync();
  return { wrap, el, sync };
}
