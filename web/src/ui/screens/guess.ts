// Last guess: the impostor who was just voted out may type the crew's word. Right = the
// impostors win; wrong or no answer = play goes on. Only the guesser gets the text box.
// A guess that is not an exact match may be checked by the AI judge (room.guess.judging).
import type { RoomView } from "../../net/types";
import { h, setText } from "../dom";
import { icon } from "../icons";
import { t } from "../../i18n";
import type { Ctx, Screen } from "../ctx";
import { playerAvatar } from "../myavatar";
import { sound } from "../../audio";

export class GuessScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private sub: HTMLElement;
  private hero: HTMLElement;
  private form: HTMLFormElement;
  private input: HTMLInputElement;
  private send: HTMLButtonElement;
  private sent = false;
  private by = "";
  private judging = false;

  constructor(private ctx: Ctx) {
    this.focusEl = h("h1", { class: "verdict-h", tabindex: -1 });
    this.sub = h("p", { class: "verdict-sub" });
    this.hero = h("div", { class: "verdict-hero" });
    this.input = h("input", { class: "field guess-in", type: "text", maxlength: 80, autocomplete: "off", spellcheck: "false", enterkeyhint: "send", "aria-label": t("guess.label"), placeholder: t("guess.placeholder") });
    this.send = h("button", { class: "btn btn--accent", type: "submit" }, icon("send"), h("span", { text: t("guess.send") }));
    this.form = h("form", { class: "guess-form" }, this.input, this.send);
    this.form.addEventListener("submit", (e) => {
      e.preventDefault();
      const text = this.input.value.trim();
      if (!text || this.sent) return;
      this.sent = true;
      sound.play("vote");
      this.ctx.send({ t: "guess", text });
      this.input.disabled = this.send.disabled = true;
      setText(this.sub, t("guess.sent"));
    });
    this.el = h("section", { class: "verdict guess" }, h("article", { class: "verdict-sheet sheet sheet--hero" }, this.hero, this.focusEl, this.sub, this.form));
  }

  update(room: RoomView): void {
    const g = room.guess;
    if (!g) return;
    const p = this.ctx.player(g.by);
    const mine = g.by === room.me.id;
    if (g.by !== this.by) {
      this.by = g.by;
      const av = playerAvatar(p, "xl", g.by);
      av.classList.add("is-dead");
      this.hero.replaceChildren(av);
      setText(this.focusEl, mine ? t("guess.titleMe") : t("guess.title", { name: p?.name ?? "?" }));
      setText(this.sub, mine ? t("guess.helpMe") : t("guess.help"));
      this.form.hidden = !mine;
      if (mine) queueMicrotask(() => this.input.focus());
      this.ctx.say(this.focusEl.textContent ?? "");
    }
    // a guess that isn't an exact match waits a few seconds for the AI judge
    const judging = !!g.judging;
    if (judging !== this.judging) {
      this.judging = judging;
      this.el.classList.toggle("is-judging", judging);
      if (judging) {
        setText(this.sub, t("guess.judging"));
        this.ctx.say(t("guess.judging"));
      }
    }
  }

  destroy(): void {}
}
