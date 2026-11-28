import { h } from "./dom";
import { icon } from "./icons";
import { t } from "../i18n";

let host: HTMLElement | undefined;

function ensureHost(): HTMLElement {
  if (!host) {
    host = h("div", { class: "toasts", role: "status", "aria-live": "polite", "aria-atomic": "false" });
    document.body.appendChild(host);
  }
  return host;
}

export function toast(text: string, kind: "info" | "error" | "ok" = "info", ms = 4200): void {
  const root = ensureHost();
  const close = h("button", { class: "toast-x", type: "button", "aria-label": t("draw.close") }, icon("close"));
  const el = h("div", { class: `toast toast--${kind}` }, h("p", { class: "toast-text", text }), close);
  if (kind === "error") el.setAttribute("role", "alert");
  const remove = () => {
    el.classList.add("is-leaving");
    setTimeout(() => el.remove(), 220);
  };
  close.addEventListener("click", remove);
  root.appendChild(el);
  while (root.children.length > 4) root.firstElementChild?.remove();
  setTimeout(remove, ms);
}
