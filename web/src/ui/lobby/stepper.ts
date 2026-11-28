// The paired "Players: min – max" control, built from two shared steppers (ui/controls.ts).
import { h } from "../dom";
import { formatNum, t } from "../../i18n";
import { SETTING_RANGES } from "../../net/types";
import { stepper, type Stepper } from "../controls";

export const DEFAULT_MIN_PLAYERS = 3;
export const DEFAULT_MAX_PLAYERS = 30;

/** Server values, with the documented defaults when an older server omits them. */
export function playerLimits(s: { minPlayers?: number; maxPlayers?: number }): { min: number; max: number } {
  const [lo, hi] = SETTING_RANGES.minPlayers;
  const min = Math.min(hi, Math.max(lo, s.minPlayers ?? DEFAULT_MIN_PLAYERS));
  const max = Math.min(SETTING_RANGES.maxPlayers[1], Math.max(min, s.maxPlayers ?? DEFAULT_MAX_PLAYERS));
  return { min, max };
}

/** "Players: [− 3 +] – [− 12 +]". Keeps min ≤ max by nudging the other side. */
export class PlayerLimits {
  readonly el: HTMLFieldSetElement;
  private lo: Stepper;
  private hi: Stepper;

  constructor(onChange: (min: number, max: number) => void) {
    const [minLo, minHi] = SETTING_RANGES.minPlayers;
    const [maxLo, maxHi] = SETTING_RANGES.maxPlayers;
    const fmt = (n: number) => formatNum(n);
    const lo = t("set.minPlayersFull");
    const hi = t("set.maxPlayersFull");
    this.lo = stepper({
      label: lo,
      decLabel: t("set.dec", { name: lo }),
      incLabel: t("set.inc", { name: lo }),
      format: fmt,
      value: minLo,
      min: minLo,
      max: minHi,
      onChange: (v) => {
        if (this.hi.value() < v) this.hi.set(v);
        onChange(v, this.hi.value());
      },
    });
    this.hi = stepper({
      label: hi,
      decLabel: t("set.dec", { name: hi }),
      incLabel: t("set.inc", { name: hi }),
      format: fmt,
      value: maxHi,
      min: maxLo,
      max: maxHi,
      onChange: (v) => {
        if (this.lo.value() > v) this.lo.set(v);
        onChange(this.lo.value(), v);
      },
    });
    this.el = h(
      "fieldset",
      { class: "plimits" },
      h("legend", { class: "field-label", text: t("set.players") }),
      h("div", { class: "plimits-row" }, this.lo.el, h("span", { class: "plimit-dash", "aria-hidden": "true", text: "–" }), this.hi.el),
    );
  }

  set(min: number, max: number): void {
    this.lo.set(min);
    this.hi.set(max);
  }
}
