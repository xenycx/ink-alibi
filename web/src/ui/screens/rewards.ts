// Game-over economy panels: the reward tally (lines counted in one by one, XP bar, level-up) and
// the Best Sketch / Best Bluff stamp vote.
import type { PlayerView, RewardLine, RewardSummary, RoomView, StampKind } from "../../net/types";
import { h, prefersReducedMotion, setText, setVar } from "../dom";
import { icon } from "../icons";
import { t, formatNum, hasKey, type Key } from "../../i18n";
import type { Ctx } from "../ctx";
import { playerAvatar } from "../myavatar";
import { economy, levelFor } from "../../net/profile";
import { itemName } from "../cosmetics";
import { animationLevel } from "../../avatars";
import { sound } from "../../audio";

function lineLabel(l: RewardLine): string {
  if (l.key.startsWith("award.")) return t("reward.award", { name: t(l.key as Key) });
  if (l.key.startsWith("bounty.")) {
    const b = `${l.key}`;
    return `${t("reward.bounty")}: ${hasKey(b) ? t(b as Key, { goal: "" }).replace(/\s+$/, "") : b}`;
  }
  const k = `reward.${l.key}`;
  return hasKey(k) ? t(k as Key, { n: formatNum(l.n ?? 0) }) : l.key;
}

function amount(l: RewardLine): HTMLElement {
  const parts: HTMLElement[] = [];
  if (l.ink) parts.push(h("span", { class: `amt amt--ink${l.ink < 0 ? " is-neg" : ""}` }, icon("drop"), h("span", { text: `${l.ink > 0 ? "+" : "−"}${formatNum(Math.abs(l.ink))}` })));
  if (l.nibs) parts.push(h("span", { class: "amt amt--nib" }, icon("nib"), h("span", { text: `+${formatNum(l.nibs)}` })));
  return h("span", { class: "rw-amt" }, ...parts);
}

export class RewardsPanel {
  readonly el: HTMLElement;
  private list: HTMLOListElement;
  private totalEl: HTMLElement;
  private xp: HTMLElement;
  private xpText: HTMLElement;
  private lvl: HTMLElement;
  private note: HTMLElement;
  private shown = new Set<RewardSummary>();
  private timers: ReturnType<typeof setTimeout>[] = [];
  private totalInk = 0;
  private totalNib = 0;
  count = 0;

  constructor() {
    this.list = h("ol", { class: "rw-list" });
    this.totalEl = h("p", { class: "rw-total" });
    this.xp = h("span", { class: "xp-bar rw-xp", role: "progressbar", "aria-valuemin": 0 });
    this.xpText = h("span", { class: "muted small" });
    this.lvl = h("span", { class: "rw-lvl" });
    this.note = h("p", { class: "rw-note", role: "status", text: t("reward.waiting") });
    this.el = h(
      "section",
      { class: "over-panel rewards", "aria-labelledby": "rw-h" },
      h("h2", { class: "panel-h", id: "rw-h", text: t("reward.title") }),
      this.note,
      this.list,
      this.totalEl,
      h("div", { class: "rw-xprow" }, this.lvl, this.xp, this.xpText),
    );
    this.totalEl.hidden = true;
  }

  /** Lines a summary would show (for timing). */
  static size(r: RewardSummary): number {
    return r.ineligible ? 1 : r.lines.length;
  }

  add(r: RewardSummary): void {
    if (this.shown.has(r)) return;
    this.shown.add(r);
    this.note.hidden = true;
    const fast = prefersReducedMotion() || animationLevel() === "off";
    const rows: HTMLElement[] = [];
    if (r.ineligible) {
      rows.push(h("li", { class: "rw-line rw-line--none" }, h("span", { text: t(`reward.none.${r.ineligible}` as Key) })));
    }
    for (const l of r.lines) {
      const li = h("li", { class: `rw-line rw-line--${l.key.split(".")[0]}` }, h("span", { class: "rw-label", text: lineLabel(l) }), amount(l));
      if (l.item) li.appendChild(h("span", { class: "rw-item", text: itemName(l.item) }));
      rows.push(li);
    }
    rows.forEach((li, i) => {
      li.hidden = !fast;
      this.list.appendChild(li);
      if (!fast) {
        this.timers.push(setTimeout(() => {
          li.hidden = false;
          li.classList.add("is-in");
          if (i % 2 === 0) sound.play("tick");
        }, 350 + i * 420));
      }
    });
    this.totalInk += r.ink;
    this.totalNib += r.nibs;
    const finish = () => {
      if (this.totalInk || this.totalNib) {
        this.totalEl.hidden = false;
        this.totalEl.replaceChildren(h("span", { text: t("reward.total") }), amount({ key: "total", ink: this.totalInk, nibs: this.totalNib }));
      }
      this.paintXP(r);
      if (r.levelAfter > r.levelBefore) {
        sound.play("win");
        this.lvl.classList.add("is-up");
        setText(this.note, t("reward.levelUp", { n: formatNum(r.levelAfter) }));
        this.note.hidden = false;
      }
    };
    if (fast) finish();
    else this.timers.push(setTimeout(finish, 350 + rows.length * 420));
    this.count += rows.length;
  }

  private paintXP(r: RewardSummary): void {
    const [lvl, into, need] = levelFor(r.xpAfter);
    setText(this.lvl, t("eco.lvShort", { n: formatNum(lvl) }));
    setVar(this.xp, "--p", String(need ? into / need : 1));
    this.xp.setAttribute("aria-valuemax", String(need || 1));
    this.xp.setAttribute("aria-valuenow", String(into));
    setText(this.xpText, need ? t("profile.xp", { into: formatNum(into), need: formatNum(need) }) : t("profile.maxLevel"));
  }

  /** Nothing will come (guest, observer): say so instead of "counting". */
  noProfile(): void {
    if (this.shown.size) return;
    setText(this.note, t("reward.guest"));
  }

  destroy(): void {
    this.timers.forEach(clearTimeout);
  }
}

const KINDS: readonly StampKind[] = ["sketch", "bluff"];

export class StampsPanel {
  readonly el: HTMLElement;
  private grid: HTMLElement;
  private clock: HTMLElement;
  private tick: ReturnType<typeof setInterval> | undefined;
  private deadline = 0;
  private key = "";

  constructor(private ctx: Ctx) {
    this.grid = h("ul", { class: "stamp-grid" });
    this.clock = h("p", { class: "stamp-clock", role: "status" });
    const ink = economy.shop?.rates["stamp"] ?? 15;
    this.el = h(
      "section",
      { class: "over-panel stamps", "aria-labelledby": "st-h" },
      h("h2", { class: "panel-h", id: "st-h", text: t("stamp.title") }),
      h("p", { class: "muted", text: t("stamp.body", { ink: formatNum(ink) }) }),
      this.clock,
      this.grid,
    );
    this.tick = setInterval(() => this.paintClock(), 1000);
  }

  private paintClock(): void {
    const left = this.deadline ? Math.ceil((this.deadline - this.ctx.now()) / 1000) : 0;
    setText(this.clock, left > 0 ? t("stamp.closes", { s: formatNum(left) }) : t("stamp.closed"));
    this.el.classList.toggle("is-closed", left <= 0);
  }

  update(room: RoomView, everyone: PlayerView[]): void {
    const st = room.stamps;
    if (!st || !room.end) return;
    this.deadline = st.deadline;
    this.paintClock();
    const key = JSON.stringify([st, everyone.map((p) => p.id)]);
    if (key === this.key) return;
    this.key = key;
    const roles = new Map(room.end.roles.map((r) => [r.id, r.role]));
    const count = (k: StampKind, id: string) => (st[k] ?? []).find((x) => x.target === id)?.count ?? 0;
    const open = st.deadline > 0;
    const me = room.me.id;
    const inMatch = roles.has(me);
    this.grid.replaceChildren(
      ...everyone
        .filter((p) => roles.has(p.id))
        .map((p) => {
          const btns = KINDS.filter((k) => k === "sketch" || roles.get(p.id) === "impostor").map((k) => {
            const n = count(k, p.id);
            const mine = st.mine?.[k] === p.id;
            const b = h(
              "button",
              {
                class: `stamp-btn stamp-btn--${k}`,
                type: "button",
                "aria-pressed": String(mine),
                disabled: !open || !inMatch || p.id === me,
                "aria-label": t("stamp.give", { kind: t(`stamp.${k}` as Key), name: p.name }),
              },
              icon(k === "sketch" ? "brush" : "mask"),
              h("span", { class: "stamp-k", text: t(`stamp.${k}` as Key) }),
              n ? h("span", { class: "stamp-n", text: formatNum(n) }) : null,
            );
            b.addEventListener("click", () => {
              sound.play("vote");
              this.ctx.send({ t: "stamp", kind: k, target: p.id });
            });
            return b;
          });
          const won = KINDS.some((k) => {
            const top = st[k]?.[0];
            return !open && top && top.target === p.id && top.count > 0;
          });
          return h(
            "li",
            { class: `stamp-card${won ? " is-top" : ""}${p.id === me ? " is-me" : ""}` },
            playerAvatar(p, "m", p.id),
            h("span", { class: "stamp-name", text: p.name }),
            h("div", { class: "stamp-btns" }, ...btns),
          );
        }),
    );
  }

  destroy(): void {
    clearInterval(this.tick);
  }
}
