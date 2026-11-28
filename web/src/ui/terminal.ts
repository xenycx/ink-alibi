// End-of-session screens: kicked, room closed, server restart, connection lost.
import { h } from "./dom";
import { icon, type IconName } from "./icons";
import { t, type Key } from "../i18n";
import { menuButton } from "./menu";
import { langToggle } from "./langtoggle";

export type TerminalKind = "kicked" | "closed" | "restart" | "lost" | "replaced";

export function terminalScreen(kind: TerminalKind, detail: string | null, home: () => void): { el: HTMLElement; focusEl: HTMLElement } {
  const ic: IconName = kind === "kicked" ? "door" : kind === "lost" ? "close" : kind === "replaced" ? "copy" : "lock";
  const title = h("h1", { class: "term-h", tabindex: -1, text: t(`end.${kind}.title` as Key) });
  const btn = h("button", { class: "btn btn--accent btn--big", type: "button" }, h("span", { text: t("end.home") }));
  btn.addEventListener("click", home);
  const el = h(
    "main",
    { class: "term", id: "main" },
    h("div", { class: "home-top" }, langToggle({ class: "top-lang" }), menuButton().el),
    h(
      "section",
      { class: "term-sheet sheet sheet--hero" },
      icon(ic, "icon icon--xl"),
      title,
      h("p", { class: "term-body", text: detail ?? t(`end.${kind}.body` as Key) }),
      btn,
    ),
  );
  return { el, focusEl: title };
}
