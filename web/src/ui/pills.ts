// Role pills: the one loud crew / impostor marker used on reveal, tiles, results and game over.
import type { Role } from "../net/types";
import { h } from "./dom";
import { icon } from "./icons";
import { t } from "../i18n";

export function rolePill(role: Role, size: "s" | "m" | "l" = "m"): HTMLElement {
  const imp = role === "impostor";
  return h(
    "span",
    { class: `role-pill role-pill--${imp ? "imp" : "crew"} role-pill--${size}` },
    icon(imp ? "mask" : "shield"),
    h("span", { text: t(imp ? "role.impostor" : "role.crew") }),
  );
}
