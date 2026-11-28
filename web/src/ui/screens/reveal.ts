// Role reveal: one big card. My avatar, a loud CREW / IMPOSTOR pill, then the prompt (crew) or
// the masked hint, category and team (impostors); the dead and spectators get a watcher card.
// The countdown to drawing lives in the header timer card.
import type { RoomView } from "../../net/types";
import { h, setChildren, setText } from "../dom";
import { icon } from "../icons";
import { t, formatList } from "../../i18n";
import { myStatus, type Ctx, type Screen } from "../ctx";
import { playerAvatar, syncPlayerAvatar } from "../myavatar";
import { rolePill } from "../pills";
import { isClue } from "../drawkit";

export class RevealScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private card: HTMLElement;
  private pillSlot: HTMLElement;
  private av: HTMLElement;
  private key = "";

  constructor(private ctx: Ctx) {
    this.focusEl = h("h1", { class: "reveal-title", tabindex: -1 });
    this.card = h("div", { class: "reveal-body" });
    this.pillSlot = h("div", { class: "reveal-pill" });
    this.av = playerAvatar(undefined, "xl");
    this.el = h(
      "section",
      { class: "reveal" },
      h(
        "article",
        { class: "statement" },
        h("div", { class: "statement-head" }, this.av, h("div", { class: "statement-who" }, this.pillSlot)),
        this.focusEl,
        this.card,
      ),
    );
  }

  update(room: RoomView): void {
    const status = myStatus(room);
    const me = room.players.find((p) => p.id === room.me.id);
    syncPlayerAvatar(this.av, me, { dead: status === "dead" });
    const team = room.players.filter((p) => p.role === "impostor" && p.id !== room.me.id).map((p) => p.name);
    const key = JSON.stringify([status, room.me.prompt, room.me.hint, room.me.category, team, room.round]);
    if (key === this.key) return;
    this.key = key;
    this.el.dataset.role = status;
    const cat = room.me.category ? h("p", { class: "reveal-cat" }, icon("spark"), h("span", { text: t("reveal.category", { name: room.me.category }) })) : null;

    setChildren(this.pillSlot, status === "crew" || status === "impostor" ? rolePill(status, "l") : null);
    if (status === "crew") {
      setText(this.focusEl, t("reveal.crew.title"));
      setChildren(
        this.card,
        h("div", { class: "reveal-word" }, h("p", { class: "field-label", text: t("reveal.crew.draw") }), h("p", { class: "reveal-prompt", text: room.me.prompt ?? "" })),
        cat,
      );
    } else if (status === "impostor") {
      setText(this.focusEl, t("reveal.imp.title"));
      const hint = room.me.hint ?? "";
      setChildren(
        this.card,
        h(
          "div",
          { class: "reveal-word" },
          h("p", { class: "field-label", text: t("reveal.imp.hint") }),
          // an AI clue is prose, not a letter mask: it gets the plain text style
          hint ? h("p", { class: isClue(room) ? "reveal-hint reveal-hint--clue" : "reveal-hint", text: hint }) : h("p", { class: "reveal-nohint", text: t("reveal.imp.noHint") }),
        ),
        cat,
        h(
          "div",
          { class: "reveal-team" },
          h("p", { class: "field-label", text: t("reveal.imp.team") }),
          h("p", { class: "reveal-team-names", text: team.length ? formatList(team) : t("reveal.imp.alone") }),
        ),
        h("p", { class: "reveal-tip", text: t("reveal.imp.bluff") }),
      );
    } else {
      const spec = status === "spectator";
      setText(this.focusEl, t(spec ? "reveal.spec.title" : "reveal.dead.title"));
      setChildren(
        this.card,
        h("p", { class: "reveal-watch" }, icon(spec ? "eye" : "ghost", "icon icon--xl"), h("span", { text: t(spec ? "reveal.spec.body" : "reveal.dead.body") })),
        cat,
      );
    }
    this.ctx.say(this.focusEl.textContent ?? "");
  }

  destroy(): void {}
}
