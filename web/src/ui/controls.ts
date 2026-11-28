// Shared form-control helpers for the styled controls in base.css (see the CONTROLS block there).
//
//   bindRange(input, opts?)  .range: keeps --fill (0..1) in step with the value, including values
//                            set from code (input.value = …), and shows a floating value bubble
//                            while dragging / keyboard-focused. Idempotent. Returns an unbind fn.
//   autoBindRanges(root?)    binds every .range already in `root` and every one added later
//                            (MutationObserver). App calls it once on document.body, so screens
//                            need not call bindRange themselves.
//   stepper(opts)            builds a .stepper (− value +) with spinbutton keyboard support.
//
// CSP: only CSSOM custom-property writes (setVar), never style attributes.
import { h, setText, setVar } from "./dom";

export interface RangeOpts {
  /** Text for the bubble; default: the paired <output for=id> text, else the raw value. */
  format?: (v: number) => string;
}

const bound = new WeakMap<HTMLInputElement, () => void>();
const VALUE = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value");

function frac(input: HTMLInputElement): number {
  const min = Number(input.min || 0);
  const max = Number(input.max || 100);
  const v = Number(input.value);
  if (!(max > min) || !Number.isFinite(v)) return 0;
  return Math.min(1, Math.max(0, (v - min) / (max - min)));
}

export function bindRange(input: HTMLInputElement, opts: RangeOpts = {}): () => void {
  const prev = bound.get(input);
  if (prev) return prev;
  let bubble: HTMLElement | null = null;
  let dragging = false;
  let focused = false;

  const label = (): string => {
    const v = Number(input.value);
    if (opts.format) return opts.format(v);
    const out = input.id ? input.ownerDocument.querySelector<HTMLOutputElement>(`output[for="${CSS.escape(input.id)}"]`) : null;
    const txt = out?.textContent?.trim();
    return txt || String(v);
  };

  const place = () => {
    if (!bubble) return;
    const f = frac(input);
    // thumb centre travels between half a thumb from each end (thumb is 32 px wide)
    const thumb = 32;
    const x = input.offsetLeft + thumb / 2 + f * Math.max(0, input.offsetWidth - thumb);
    setVar(bubble, "--bx", `${x.toFixed(1)}px`);
    setVar(bubble, "--by", `${input.offsetTop.toFixed(1)}px`);
    setText(bubble, label());
  };

  const paint = () => {
    setVar(input, "--fill", frac(input).toFixed(4));
    if (bubble?.classList.contains("is-on")) requestAnimationFrame(place);
  };

  const show = () => {
    const on = (dragging || focused) && !input.disabled;
    if (on && !bubble) {
      bubble = h("span", { class: "range-bubble", "aria-hidden": "true" });
      const host = input.parentElement;
      if (!host) return;
      host.classList.add("range-host");
      host.appendChild(bubble);
    }
    if (!bubble) return;
    if (on) {
      place();
      bubble.classList.add("is-on");
    } else bubble.classList.remove("is-on");
  };

  const onDown = () => {
    dragging = true;
    show();
    addEventListener("pointerup", onUp, { once: true });
    addEventListener("pointercancel", onUp, { once: true });
  };
  const onUp = () => {
    dragging = false;
    show();
  };
  const onFocus = () => {
    focused = input.matches(":focus-visible");
    show();
  };
  const onBlur = () => {
    focused = false;
    show();
  };
  const onKey = () => {
    if (!focused) {
      focused = true;
      show();
    }
  };

  // keep --fill right when code writes input.value (lobby sync, replay scrubber)
  if (VALUE?.set && VALUE.get) {
    const get = VALUE.get;
    const set = VALUE.set;
    Object.defineProperty(input, "value", {
      configurable: true,
      get() {
        return get.call(this);
      },
      set(v: string) {
        set.call(this, v);
        paint();
      },
    });
  }
  input.addEventListener("input", paint);
  input.addEventListener("change", paint);
  input.addEventListener("pointerdown", onDown);
  input.addEventListener("focus", onFocus);
  input.addEventListener("blur", onBlur);
  input.addEventListener("keydown", onKey);
  paint();

  const unbind = () => {
    input.removeEventListener("input", paint);
    input.removeEventListener("change", paint);
    input.removeEventListener("pointerdown", onDown);
    input.removeEventListener("focus", onFocus);
    input.removeEventListener("blur", onBlur);
    input.removeEventListener("keydown", onKey);
    delete (input as { value?: unknown }).value; // back to the prototype accessor
    bubble?.remove();
    bound.delete(input);
  };
  bound.set(input, unbind);
  return unbind;
}

function bindIn(node: Node): void {
  if (!(node instanceof HTMLElement)) return;
  if (node instanceof HTMLInputElement && node.classList.contains("range")) bindRange(node);
  for (const el of node.querySelectorAll<HTMLInputElement>("input.range")) bindRange(el);
}

let observer: MutationObserver | null = null;

export function autoBindRanges(root: HTMLElement = document.body): void {
  bindIn(root);
  if (observer) return;
  observer = new MutationObserver((recs) => {
    for (const r of recs) for (const n of r.addedNodes) bindIn(n);
  });
  observer.observe(root, { childList: true, subtree: true });
}

// ---------- stepper ----------

export interface StepperOpts {
  min: number;
  max: number;
  step?: number;
  value: number;
  /** accessible name of the whole control (the visible label's text) */
  label: string;
  /** aria-labels for the − / + buttons (pass translated text) */
  decLabel?: string;
  incLabel?: string;
  format?: (v: number) => string;
  onChange?: (v: number) => void;
}

export interface Stepper {
  el: HTMLElement;
  value(): number;
  /** Set without firing onChange (server sync). */
  set(v: number): void;
  setBounds(min: number, max: number): void;
  setDisabled(off: boolean): void;
}

/**
 * Pill − value + control. The value is a focusable spinbutton (arrows, PageUp/Down, Home/End);
 * the buttons press-bounce and repeat while held.
 */
export function stepper(o: StepperOpts): Stepper {
  let min = o.min;
  let max = o.max;
  const step = o.step ?? 1;
  let v = o.value;
  const fmt = o.format ?? ((n: number) => String(n));
  const dec = h("button", { class: "stepper-btn stepper-btn--dec", type: "button", "aria-label": o.decLabel ?? "−", tabindex: -1 });
  const inc = h("button", { class: "stepper-btn stepper-btn--inc", type: "button", "aria-label": o.incLabel ?? "+", tabindex: -1 });
  const val = h("span", { class: "stepper-value", role: "spinbutton", tabindex: 0, "aria-label": o.label });
  const el = h("div", { class: "stepper", role: "group", "aria-label": o.label }, dec, val, inc);

  const paint = () => {
    setText(val, fmt(v));
    val.setAttribute("aria-valuenow", String(v));
    val.setAttribute("aria-valuemin", String(min));
    val.setAttribute("aria-valuemax", String(max));
    val.setAttribute("aria-valuetext", fmt(v));
    dec.disabled = el.classList.contains("is-disabled") || v <= min;
    inc.disabled = el.classList.contains("is-disabled") || v >= max;
  };
  const bump = (btn: HTMLElement) => {
    btn.classList.remove("is-bump");
    void btn.offsetWidth;
    btn.classList.add("is-bump");
    val.classList.remove("is-tick");
    void val.offsetWidth;
    val.classList.add("is-tick");
  };
  const commit = (next: number, from?: HTMLElement) => {
    next = Math.min(max, Math.max(min, Math.round(next / step) * step));
    if (next === v) return;
    v = next;
    paint();
    if (from) bump(from);
    o.onChange?.(v);
  };

  // press-and-hold repeat
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = () => {
    if (timer) clearTimeout(timer);
    timer = undefined;
  };
  const hold = (btn: HTMLButtonElement, dir: number) => {
    btn.addEventListener("pointerdown", (e) => {
      if (btn.disabled || e.button !== 0) return;
      e.preventDefault();
      commit(v + dir * step, btn);
      let delay = 420;
      const again = () => {
        if (btn.disabled) return stop();
        commit(v + dir * step, btn);
        delay = Math.max(70, delay * 0.72);
        timer = setTimeout(again, delay);
      };
      timer = setTimeout(again, delay);
    });
    btn.addEventListener("pointerup", stop);
    btn.addEventListener("pointerleave", stop);
    btn.addEventListener("pointercancel", stop);
    // keyboard / assistive-tech activation (pointer path already handled the click)
    btn.addEventListener("click", (e) => {
      if ((e as MouseEvent).detail === 0) commit(v + dir * step, btn);
    });
  };
  hold(dec, -1);
  hold(inc, 1);

  val.addEventListener("keydown", (e) => {
    if (el.classList.contains("is-disabled")) return;
    const big = Math.max(step, Math.round((max - min) / 10 / step) * step);
    const map: Record<string, number> = { ArrowUp: v + step, ArrowRight: v + step, ArrowDown: v - step, ArrowLeft: v - step, PageUp: v + big, PageDown: v - big, Home: min, End: max };
    const next = map[e.key];
    if (next === undefined) return;
    e.preventDefault();
    commit(next, next > v ? inc : dec);
  });

  paint();
  return {
    el,
    value: () => v,
    set(n: number) {
      v = Math.min(max, Math.max(min, n));
      paint();
    },
    setBounds(a: number, b: number) {
      min = a;
      max = Math.max(a, b);
      v = Math.min(max, Math.max(min, v));
      paint();
    },
    setDisabled(off: boolean) {
      el.classList.toggle("is-disabled", off);
      val.setAttribute("aria-disabled", String(off));
      paint();
    },
  };
}

/** Optional convenience for markup built elsewhere: <label class="check"><input class="check-input"> text</label>. */
export function checkRow(label: string, opts: { checked?: boolean; onChange?: (on: boolean) => void } = {}): { el: HTMLLabelElement; input: HTMLInputElement } {
  const input = h("input", { class: "check-input", type: "checkbox", props: { checked: !!opts.checked } });
  if (opts.onChange) input.addEventListener("change", () => opts.onChange?.(input.checked));
  const el = h("label", { class: "check" }, input, h("span", { class: "check-label", text: label }));
  return { el, input };
}
