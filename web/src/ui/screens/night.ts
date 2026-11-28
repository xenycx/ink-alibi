// Night: living impostors pick a victim (with teammates' live picks); everyone else gets a calm
// screen with the countdown.
import type { RoomView } from "../../net/types";
import { h, setText } from "../dom";
import { icon } from "../icons";
import { t, formatList } from "../../i18n";
import { isAliveMe, type Ctx, type Screen } from "../ctx";
import { playerAvatar, syncPlayerAvatar } from "../myavatar";

export class NightScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private body: HTMLElement;
  private sub: HTMLElement;
  private list: HTMLUListElement | undefined;
  private btns = new Map<string, { btn: HTMLButtonElement; by: HTMLElement; name: HTMLElement; av: HTMLElement }>();
  private hunter: boolean | undefined;
  private pending: string | undefined;

  constructor(private ctx: Ctx) {
    this.focusEl = h("h1", { class: "night-h", tabindex: -1 });
    this.sub = h("p", { class: "night-sub" });
    this.body = h("div", { class: "night-body" });
    this.el = h(
      "section",
      { class: "night" },
      h("div", { class: "night-moon", "aria-hidden": "true" }, icon("moon", "icon icon--moon")),
      this.focusEl,
      this.sub,
      this.body,
    );
  }

  update(room: RoomView): void {
    const hunter = isAliveMe(room) && room.me.role === "impostor";
    if (hunter !== this.hunter) {
      this.hunter = hunter;
      this.btns.clear();
      this.list = undefined;
      this.el.classList.toggle("is-hunter", hunter);
      if (hunter) {
        setText(this.focusEl, t(room.settings.mode === "infection" ? "night.pickInfect" : "night.pick"));
        setText(this.sub, t("night.help"));
        this.list = h("ul", { class: "night-list" });
        this.body.replaceChildren(this.list);
      } else {
        setText(this.focusEl, t("night.title"));
        const deadImp = room.me.role === "impostor";
        setText(this.sub, t(deadImp ? "night.deadImp" : "night.calm"));
        this.body.replaceChildren();
      }
    }
    if (!hunter || !this.list) return;
    const targets = room.players.filter((p) => p.alive && !p.spectator && p.role !== "impostor" && p.id !== room.me.id);
    const picks = room.night?.picks ?? [];
    const mine = this.pending ?? room.me.nightPick;
    if (room.me.nightPick !== undefined && room.me.nightPick === this.pending) this.pending = undefined;
    const seen = new Set<string>();
    for (const p of targets) {
      seen.add(p.id);
      let b = this.btns.get(p.id);
      if (!b) {
        const name = h("span", { class: "night-name" });
        const by = h("span", { class: "night-by" });
        const av = playerAvatar(p, "m", p.id);
        const btn = h(
          "button",
          { class: "night-pick", type: "button", "aria-pressed": "false" },
          av,
          h("span", { class: "night-text" }, name, by),
          h("span", { class: "night-mark", "aria-hidden": "true" }, icon("check", "icon night-check")),
        );
        btn.addEventListener("click", () => {
          this.pending = p.id;
          this.ctx.send({ t: "night", target: p.id });
          this.update(this.ctx.room());
        });
        b = { btn, by, name, av };
        this.btns.set(p.id, b);
        this.list.appendChild(h("li", null, btn));
      }
      setText(b.name, p.name);
      syncPlayerAvatar(b.av, p);
      const pickers = picks.filter((x) => x.target === p.id).map((x) => (x.by === room.me.id ? t("hdr.you") : (this.ctx.player(x.by)?.name ?? "?")));
      setText(b.by, pickers.length ? t("night.pickedBy", { names: formatList(pickers) }) : "");
      b.btn.setAttribute("aria-pressed", String(mine === p.id));
      b.btn.setAttribute("aria-label", t("night.pickFor", { name: p.name }) + (pickers.length ? `. ${t("night.pickedBy", { names: formatList(pickers) })}` : ""));
      b.btn.classList.toggle("has-picks", pickers.length > 0);
    }
    for (const [id, b] of this.btns) {
      if (!seen.has(id)) {
        b.btn.parentElement?.remove();
        this.btns.delete(id);
      }
    }
  }

  destroy(): void {}
}
