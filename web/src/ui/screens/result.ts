// Verdict: who was voted out / taken at night (or nobody) with their avatar and role pill if
// revealed, infection turn, impostors left, and the vote tally as bars.
import type { RoomView } from "../../net/types";
import { h, setText, setVar } from "../dom";
import { icon } from "../icons";
import { t, tn, formatNum } from "../../i18n";
import type { Ctx, Screen } from "../ctx";
import { playerAvatar } from "../myavatar";
import { rolePill } from "../pills";
import { fxOf, playFx } from "../cosmetics";
import { animationLevel } from "../../avatars";
import { prefersReducedMotion } from "../dom";

export class ResultScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private body: HTMLElement;
  private hero: HTMLElement;
  private key = "";

  constructor(private ctx: Ctx) {
    this.focusEl = h("h1", { class: "verdict-h", tabindex: -1 });
    this.body = h("div", { class: "verdict-body" });
    this.hero = h("div", { class: "verdict-hero" });
    this.el = h("section", { class: "verdict" }, h("article", { class: "verdict-sheet sheet sheet--hero" }, this.hero, this.focusEl, this.body));
  }

  update(room: RoomView): void {
    const r = room.result;
    const key = JSON.stringify([r, document.documentElement.lang]);
    if (key === this.key) return;
    this.key = key;
    if (!r) {
      setText(this.focusEl, t("phase.result"));
      this.body.replaceChildren();
      this.hero.replaceChildren();
      return;
    }
    const target = r.target ? this.ctx.player(r.target) : undefined;
    const name = target?.name ?? "?";
    let title: string;
    let sub: string | null = null;
    let tone: string;
    if (r.kind === "vote") {
      if (r.target) {
        // infection: the voted player stays in the game on the other side, so "X is out" would be wrong
        title = r.infected ? t("result.infected", { name }) : t("result.ejected", { name });
        tone = r.infected ? "infected" : (r.role ?? "hidden");
      } else {
        title = t("result.nobody");
        sub = r.tie ? t("result.tie") : t("result.skipped");
        tone = "nobody";
      }
    } else if (r.target) {
      title = r.infected ? t("result.infected", { name }) : t("result.killed", { name });
      tone = r.infected ? "infected" : "night";
    } else {
      title = t("result.quiet");
      tone = "nobody";
    }
    this.el.dataset.tone = tone;
    this.el.dataset.kind = r.kind;
    setText(this.focusEl, title);

    // hero: the target's face (greyed when they are out), or an empty seat for "nobody"
    if (target) {
      const av = playerAvatar(target, "xl", r.target);
      av.classList.toggle("is-dead", !r.infected);
      // the player's elimination effect (cosmetic) plays on their face
      const stage = h("span", { class: "fx-stage" }, av);
      this.hero.replaceChildren(stage, ...(r.target && !r.infected && r.role ? [rolePill(r.role, "l")] : []));
      if (!r.infected && !prefersReducedMotion() && animationLevel() !== "off") playFx(stage, fxOf(target));
    } else {
      this.hero.replaceChildren(h("span", { class: "verdict-empty", "aria-hidden": "true" }, icon(r.kind === "night" ? "moon" : "skip")));
    }
    const parts: (HTMLElement | null)[] = [];
    if (sub) parts.push(h("p", { class: "verdict-sub", text: sub }));
    if (r.target && !r.infected) {
      if (r.role) {
        parts.push(h("p", { class: "verdict-role", text: t(r.role === "impostor" ? "result.wasImp" : "result.wasCrew", { name }) }));
      } else if (r.kind === "vote") {
        parts.push(h("p", { class: "verdict-role", text: t("result.hidden") }));
      }
    }
    parts.push(
      h(
        "p",
        { class: "verdict-left" },
        icon("users"),
        h("span", { text: r.impostorsLeft > 0 ? tn("result.left", r.impostorsLeft) : t("result.leftNone") }),
      ),
    );
    if (r.kind === "vote" && r.tally && r.tally.length) {
      const max = Math.max(1, ...r.tally.map((x) => x.count));
      const rows = [...r.tally]
        .sort((a, b) => b.count - a.count)
        .map((x) => {
          const label = x.target === "skip" ? t("result.skip") : (this.ctx.player(x.target)?.name ?? "?");
          const fill = h("span", { class: "tally-fill" });
          setVar(fill, "--w", (x.count / max).toFixed(3));
          const who = x.target === "skip" ? null : this.ctx.player(x.target);
          return h(
            "li",
            { class: `tally-row${x.target === r.target ? " is-out" : ""}${x.target === "skip" ? " is-skip" : ""}` },
            h("span", { class: "tally-name" }, who ? playerAvatar(who, "xs", x.target) : h("span", { class: "tally-skip-ic", "aria-hidden": "true" }, icon("skip")), h("span", { text: label })),
            h("span", { class: "tally-bar", "aria-hidden": "true" }, fill),
            h("span", { class: "tally-n", text: formatNum(x.count), "aria-label": tn("count.votes", x.count) }),
          );
        });
      parts.push(h("section", { class: "tally", "aria-label": t("result.tally") }, h("h2", { class: "field-label", text: t("result.tally") }), h("ol", { class: "tally-list" }, rows)));
    }
    this.body.replaceChildren(...parts.filter((x): x is HTMLElement => !!x));
    this.ctx.say(title);
  }

  destroy(): void {}
}
