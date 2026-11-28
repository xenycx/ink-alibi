// Tiny DOM toolkit for the admin console. All dynamic text goes through text nodes
// (never innerHTML), so player names, chat and prompts can't inject markup.

export interface View { el: HTMLElement; destroy(): void }

export type Child = Node | string | number | null | undefined | false | Child[];

type Handler = (e: Event) => void;
export interface Props {
  class?: string;
  on?: Partial<Record<string, Handler>>;
  [attr: string]: string | number | boolean | null | undefined | Partial<Record<string, Handler>>;
}

const PROPS = new Set(["value", "checked", "disabled", "hidden", "selected", "indeterminate"]);

export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props?: Props | null,
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (k === "on" && v && typeof v === "object") {
        for (const [ev, fn] of Object.entries(v)) if (fn) el.addEventListener(ev, fn);
      } else if (k === "class") {
        if (typeof v === "string" && v) el.className = v;
      } else if (PROPS.has(k)) {
        (el as unknown as Record<string, unknown>)[k] = v;
      } else if (v === true) {
        el.setAttribute(k, "");
      } else if (v !== false && v !== null && v !== undefined && typeof v !== "object") {
        el.setAttribute(k, String(v));
      }
    }
  }
  append(el, children);
  return el;
}

export function append(el: Node, children: Child[]): void {
  for (const c of children) {
    if (c === null || c === undefined || c === false) continue;
    if (Array.isArray(c)) append(el, c);
    else if (c instanceof Node) el.appendChild(c);
    else el.appendChild(document.createTextNode(String(c)));
  }
}

export function clear(el: Element): void {
  while (el.firstChild) el.removeChild(el.firstChild);
}

/** Replaces all children (null/false children are skipped). */
export function fill(el: Element, ...children: Child[]): void {
  clear(el);
  append(el, children);
}

export function setText(el: Element, text: string): void {
  if (el.textContent !== text) el.textContent = text;
}

// ---- icons (authored 16×16, 1.5 stroke, currentColor) ----
const ICONS = {
  copy: "M5.5 5.5V3.25c0-.41.34-.75.75-.75h6.5c.41 0 .75.34.75.75v6.5c0 .41-.34.75-.75.75H10.5M3.25 5.5h6.5c.41 0 .75.34.75.75v6.5c0 .41-.34.75-.75.75h-6.5a.75.75 0 0 1-.75-.75v-6.5c0-.41.34-.75.75-.75Z",
  lock: "M4.5 7V5a3.5 3.5 0 0 1 7 0v2M3.75 7h8.5c.41 0 .75.34.75.75v5.5c0 .41-.34.75-.75.75h-8.5a.75.75 0 0 1-.75-.75v-5.5c0-.41.34-.75.75-.75Z",
  play: "M5 3.5v9l7.5-4.5L5 3.5Z",
  pause: "M5.5 3.5v9M10.5 3.5v9",
  refresh: "M13 8a5 5 0 1 1-1.46-3.54M13 2.5v3h-3",
  out: "M6.5 13.5H3.25a.75.75 0 0 1-.75-.75V3.25c0-.41.34-.75.75-.75H6.5M10.5 11 13.5 8l-3-3M13.5 8H6",
  link: "M7 9a2.5 2.5 0 0 0 3.54 0l2.12-2.12a2.5 2.5 0 0 0-3.54-3.54L8.5 3.97M9 7a2.5 2.5 0 0 0-3.54 0L3.34 9.12a2.5 2.5 0 0 0 3.54 3.54l.62-.63",
  download: "M8 2.5v8M4.75 7.5 8 10.75l3.25-3.25M2.5 13.5h11",
  plus: "M8 3v10M3 8h10",
  minus: "M3 8h10",
  upload: "M8 10.5v-8M4.75 5.75 8 2.5l3.25 3.25M2.5 10.5v2.25c0 .41.34.75.75.75h9.5c.41 0 .75-.34.75-.75V10.5",
  music: "M6 12V3.5l7-1.5V10.5M6 12a1.75 1.75 0 1 1-3.5 0A1.75 1.75 0 0 1 6 12ZM13 10.5a1.75 1.75 0 1 1-3.5 0 1.75 1.75 0 0 1 3.5 0Z",
  close: "M4 4l8 8M12 4l-8 8",
  host: "M2.5 11.5 2 5l3.25 2.5L8 3l2.75 4.5L14 5l-.5 6.5h-11ZM3 13.5h10",
  clock: "M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11ZM8 5v3l2 1.25",
  back: "M10 3.5 5.5 8l4.5 4.5",
  overview: "M3.25 2.5h3c.41 0 .75.34.75.75v3c0 .41-.34.75-.75.75h-3a.75.75 0 0 1-.75-.75v-3c0-.41.34-.75.75-.75ZM9.75 2.5h3c.41 0 .75.34.75.75v3c0 .41-.34.75-.75.75h-3A.75.75 0 0 1 9 6.25v-3c0-.41.34-.75.75-.75ZM3.25 9h3c.41 0 .75.34.75.75v3c0 .41-.34.75-.75.75h-3a.75.75 0 0 1-.75-.75v-3c0-.41.34-.75.75-.75ZM9.75 9h3c.41 0 .75.34.75.75v3c0 .41-.34.75-.75.75h-3a.75.75 0 0 1-.75-.75v-3c0-.41.34-.75.75-.75Z",
  rooms: "M2.5 7 8 2.5 13.5 7v6.25c0 .41-.34.75-.75.75H3.25a.75.75 0 0 1-.75-.75V7ZM6.5 14v-3.5h3V14",
  bans: "M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11ZM4.1 4.1l7.8 7.8",
  history: "M2.75 8a5.25 5.25 0 1 0 1.54-3.71M2.5 2.5v2.75h2.75M8 5.25V8l2 1.5",
  look: "M8 2.5a5.5 5.5 0 0 0 0 11c.83 0 1.25-.5 1.25-1.13 0-.86-.75-1.12-.75-1.87 0-.69.56-1.25 1.25-1.25h1.5a2.25 2.25 0 0 0 2.25-2.25C13.5 4.6 11.04 2.5 8 2.5ZM5.25 7.75h.01M6.75 5h.01M9.75 4.75h.01",
  server: "M3.25 2.5h9.5c.41 0 .75.34.75.75v3c0 .41-.34.75-.75.75h-9.5a.75.75 0 0 1-.75-.75v-3c0-.41.34-.75.75-.75ZM3.25 9h9.5c.41 0 .75.34.75.75v3c0 .41-.34.75-.75.75h-9.5a.75.75 0 0 1-.75-.75v-3c0-.41.34-.75.75-.75ZM5 4.75h.01M5 11.25h.01",
  economy: "M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11ZM8 5v6M6.25 6.25h2.5a1 1 0 0 1 0 2h-1.5a1 1 0 0 0 0 2h2.5",
  packs: "M3.25 4.5h9.5M3.25 8h9.5M3.25 11.5h5.5M11.5 10v4M9.5 12h4",
  coin: "M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11ZM8 5v6M6.25 6.25h2.5a1 1 0 0 1 0 2h-1.5a1 1 0 0 0 0 2h2.5",
} as const;
export type IconName = keyof typeof ICONS;

export function icon(name: IconName): SVGSVGElement {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 16 16");
  svg.setAttribute("width", "16");
  svg.setAttribute("height", "16");
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("class", "icon");
  const p = document.createElementNS(NS, "path");
  p.setAttribute("d", ICONS[name]);
  svg.appendChild(p);
  return svg;
}

// ---- toasts ----
let toastHost: HTMLElement | null = null;
function host(): HTMLElement {
  if (!toastHost) {
    toastHost = h("div", { class: "toasts", "aria-live": "polite", "aria-atomic": "false" });
    document.body.appendChild(toastHost);
  }
  return toastHost;
}

export function toast(text: string, kind: "ok" | "error" | "info" = "info"): void {
  const t = h("div", { class: `toast toast--${kind}`, role: kind === "error" ? "alert" : "status" }, text);
  host().appendChild(t);
  const ttl = kind === "error" ? 6000 : 3200;
  setTimeout(() => {
    t.classList.add("toast--leaving");
    setTimeout(() => t.remove(), 400);
  }, ttl);
}

// ---- dialogs ----
export interface ConfirmOpts { title: string; body?: string; confirm: string; danger?: boolean }

export function confirmDialog(o: ConfirmOpts): Promise<boolean> {
  return formDialog({ title: o.title, body: o.body, confirm: o.confirm, danger: o.danger, fields: [] }).then(
    (r) => r !== null,
  );
}

export interface DialogField {
  name: string;
  label: string;
  type?: "text" | "number" | "textarea";
  value?: string;
  min?: number;
  max?: number;
  maxLength?: number;
  required?: boolean;
  hint?: string;
  placeholder?: string;
}

export function formDialog(o: {
  title: string; body?: string | undefined; confirm: string; danger?: boolean | undefined; fields: DialogField[];
}): Promise<Record<string, string> | null> {
  return new Promise((resolve) => {
    const inputs = new Map<string, HTMLInputElement | HTMLTextAreaElement>();
    const form = h("form", { method: "dialog", class: "dlg__form" });
    const titleId = `dlg-t-${Math.random().toString(36).slice(2, 8)}`;
    append(form, [
      h("h2", { class: "dlg__title", id: titleId }, o.title),
      o.body ? h("p", { class: "dlg__body" }, o.body) : null,
    ]);
    for (const f of o.fields) {
      const id = `dlg-${f.name}-${Math.random().toString(36).slice(2, 8)}`;
      const input =
        f.type === "textarea"
          ? h("textarea", { id, name: f.name, rows: 3, maxlength: f.maxLength, required: f.required, placeholder: f.placeholder })
          : h("input", {
              id, name: f.name, type: f.type ?? "text", min: f.min, max: f.max, maxlength: f.maxLength,
              required: f.required, placeholder: f.placeholder, autocomplete: "off",
            });
      input.value = f.value ?? "";
      inputs.set(f.name, input);
      form.appendChild(
        h("div", { class: "field" }, h("label", { for: id }, f.label), input, f.hint ? h("small", { class: "field__hint" }, f.hint) : null),
      );
    }
    const cancel = h("button", { type: "button", class: "btn btn--ghost" }, "Cancel");
    const ok = h("button", { type: "submit", class: o.danger ? "btn btn--danger" : "btn btn--primary", value: "ok" }, o.confirm);
    form.appendChild(h("div", { class: "dlg__actions" }, cancel, ok));
    const dlg = h("dialog", { class: "dlg", "aria-labelledby": titleId }, form);
    let result: Record<string, string> | null = null;
    cancel.addEventListener("click", () => dlg.close());
    form.addEventListener("submit", (e) => {
      if (!form.reportValidity()) {
        e.preventDefault();
        return;
      }
      result = {};
      for (const [k, el] of inputs) result[k] = el.value;
    });
    dlg.addEventListener("close", () => {
      dlg.remove();
      resolve(result);
    });
    document.body.appendChild(dlg);
    dlg.showModal();
    const first = inputs.values().next().value;
    if (first) first.focus();
    else (o.danger ? cancel : ok).focus();
  });
}

// ---- clipboard ----
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const ta = h("textarea", { class: "visually-hidden", readonly: true });
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try {
      ok = document.execCommand("copy");
    } catch {
      ok = false;
    }
    ta.remove();
    return ok;
  }
}

// ---- formatting ----
export function fmtDuration(sec: number): string {
  const s = Math.max(0, Math.floor(sec));
  const d = Math.floor(s / 86400);
  const hh = Math.floor((s % 86400) / 3600);
  const mm = Math.floor((s % 3600) / 60);
  const ss = s % 60;
  if (d > 0) return `${d}d ${hh}h`;
  if (hh > 0) return `${hh}h ${String(mm).padStart(2, "0")}m`;
  if (mm > 0) return `${mm}m ${String(ss).padStart(2, "0")}s`;
  return `${ss}s`;
}

export function fmtAgo(ms: number, now = Date.now()): string {
  const d = Math.round((now - ms) / 1000);
  if (d < 5) return "just now";
  if (d < 60) return `${d}s ago`;
  if (d < 3600) return `${Math.floor(d / 60)}m ago`;
  if (d < 86400) return `${Math.floor(d / 3600)}h ago`;
  return `${Math.floor(d / 86400)}d ago`;
}

export function fmtClock(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

const dtf = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
const tf = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
export function fmtDateTime(ms: number): string { return ms > 0 ? dtf.format(ms) : "—"; }
export function fmtTime(ms: number): string { return ms > 0 ? tf.format(ms) : "—"; }

// ---- polling ----
/** Runs `fn` now and every `ms` while the document is visible; never overlaps runs. */
export function poll(fn: () => Promise<void>, ms: number): () => void {
  let stopped = false;
  let running = false;
  let timer: ReturnType<typeof setTimeout> | null = null;
  const tick = async (): Promise<void> => {
    if (stopped || running) return;
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    if (document.visibilityState !== "visible") return;
    running = true;
    try {
      await fn();
    } catch {
      /* errors are surfaced by fn */
    } finally {
      running = false;
    }
    if (!stopped && document.visibilityState === "visible") timer = setTimeout(() => void tick(), ms);
  };
  const onVis = (): void => {
    if (document.visibilityState === "visible") void tick();
  };
  document.addEventListener("visibilitychange", onVis);
  void tick();
  return () => {
    stopped = true;
    if (timer !== null) clearTimeout(timer);
    document.removeEventListener("visibilitychange", onVis);
  };
}

/** The game's wordmark, small: the violet ink drop (with its one coral dot), "Ink Alibi" in
 *  Fredoka, then the surface name as a soft pill. */
export function brand(sub: string): HTMLElement {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", "brand__drop");
  svg.setAttribute("aria-hidden", "true");
  const p = document.createElementNS(NS, "path");
  p.setAttribute("d", "M12 3c3 4.5 7 8 7 12a7 7 0 0 1-14 0c0-4 4-7.5 7-12Z");
  svg.appendChild(p);
  return h("div", { class: "brand" },
    h("span", { class: "brand__mark" }, svg),
    h("span", { class: "brand__word" }, h("span", { class: "brand__ink" }, "Ink"), " ", h("span", null, "Alibi")),
    h("span", { class: "brand__sub" }, sub));
}
