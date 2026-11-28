// Tiny DOM helpers. All text goes through text nodes / textContent — never innerHTML.

export type Child = Node | string | number | null | undefined | false | readonly Child[];

type Handler = (ev: never) => void;
export type Props = {
  class?: string | undefined;
  text?: string | undefined;
  /** properties set directly on the element (value, checked, disabled, hidden, tabIndex …) */
  props?: Record<string, unknown>;
  on?: Partial<Record<keyof HTMLElementEventMap, Handler>>;
  [attr: string]: unknown;
};

const RESERVED = new Set(["class", "text", "props", "on"]);

function apply(el: Element, p: Props | null | undefined): void {
  if (!p) return;
  if (p.class) el.setAttribute("class", p.class);
  for (const [k, v] of Object.entries(p)) {
    if (RESERVED.has(k) || v === undefined || v === null || v === false) continue;
    if (k === "style") throw new Error("style attributes are blocked by CSP; use classes or setVar()");
    el.setAttribute(k, v === true ? "" : String(v));
  }
  if (p.props) Object.assign(el, p.props);
  if (p.on) {
    for (const [ev, fn] of Object.entries(p.on)) {
      if (fn) el.addEventListener(ev, fn as EventListener);
    }
  }
  if (p.text !== undefined) el.textContent = p.text;
}

export function append(parent: Node, ...children: Child[]): void {
  for (const c of children) {
    if (c === null || c === undefined || c === false) continue;
    if (Array.isArray(c)) append(parent, ...(c as Child[]));
    else if (c instanceof Node) parent.appendChild(c);
    else parent.appendChild(document.createTextNode(String(c)));
  }
}

export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props?: Props | null,
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  apply(el, props);
  append(el, ...children);
  return el;
}

const SVGNS = "http://www.w3.org/2000/svg";
export function s<K extends keyof SVGElementTagNameMap>(
  tag: K,
  attrs?: Record<string, string | number> | null,
  ...children: Node[]
): SVGElementTagNameMap[K] {
  const el = document.createElementNS(SVGNS, tag);
  if (attrs) for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, String(v));
  for (const c of children) el.appendChild(c);
  return el;
}

export function clear(el: Element): void {
  while (el.firstChild) el.removeChild(el.firstChild);
}

/** Replace children only when they differ (by identity). */
export function setChildren(el: Element, ...children: Child[]): void {
  clear(el);
  append(el, ...children);
}

export function setText(el: Element, text: string): void {
  if (el.textContent !== text) el.textContent = text;
}

/** CSSOM custom-property write (allowed by CSP style-src 'self'). */
export function setVar(el: HTMLElement | SVGElement, name: string, value: string | number): void {
  el.style.setProperty(name, String(value));
}

export function toggle(el: Element, cls: string, on: boolean): void {
  el.classList.toggle(cls, on);
}

export function debounce<A extends unknown[]>(fn: (...a: A) => void, ms: number): ((...a: A) => void) & { flush(): void; cancel(): void; pending(): boolean } {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let last: A | undefined;
  const d = (...a: A) => {
    last = a;
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = undefined;
      if (last) fn(...last);
    }, ms);
  };
  d.flush = () => {
    if (timer) {
      clearTimeout(timer);
      timer = undefined;
      if (last) fn(...last);
    }
  };
  d.pending = () => timer !== undefined;
  d.cancel = () => {
    if (timer) clearTimeout(timer);
    timer = undefined;
  };
  return d;
}

/**
 * "Tap twice to confirm" for destructive buttons (clear canvas, kick, leave).
 * First activation arms the button (label swaps, class "is-armed") for 3 s; second runs the action.
 */
export function confirmTwice(btn: HTMLButtonElement, armedLabel: () => string, action: () => void): () => void {
  let armed = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let saved: Node[] = [];
  const disarm = () => {
    if (!armed) return;
    armed = false;
    btn.classList.remove("is-armed");
    clear(btn);
    append(btn, saved);
    if (timer) clearTimeout(timer);
  };
  const onClick = () => {
    if (armed) {
      disarm();
      action();
      return;
    }
    armed = true;
    saved = [...btn.childNodes];
    btn.classList.add("is-armed");
    clear(btn);
    append(btn, h("span", { class: "armed-label", text: armedLabel() }));
    timer = setTimeout(disarm, 3000);
  };
  btn.addEventListener("click", onClick);
  btn.addEventListener("blur", () => setTimeout(disarm, 150));
  return disarm;
}

export function prefersReducedMotion(): boolean {
  return matchMedia("(prefers-reduced-motion: reduce)").matches;
}
