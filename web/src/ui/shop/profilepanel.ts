// Profile tab: level & XP, stats, bounties, recovery code, Discord link, delete.
import { economy, ApiError } from "../../net/profile";
import type { MeProfile } from "../../net/types";
import { confirmTwice, h, setVar } from "../dom";
import { icon } from "../icons";
import { t, formatNum, errorText } from "../../i18n";
import { toast } from "../toast";
import { bountyList } from "./shop";

function failed(e: unknown): void {
  toast(e instanceof ApiError ? errorText(e.code) : t("shop.offline"), "error");
}

export function profilePanel(me: MeProfile): HTMLElement {
  const bar = h("span", { class: "xp-bar", role: "progressbar", "aria-valuemin": 0, "aria-valuemax": me.xpNeed || 1, "aria-valuenow": me.xpInto });
  setVar(bar, "--p", String(me.xpNeed ? me.xpInto / me.xpNeed : 1));
  const level = h(
    "section",
    { class: "prof-level" },
    h("span", { class: "prof-lvl", "aria-hidden": "true", text: formatNum(me.level) }),
    h(
      "div",
      { class: "prof-lvl-t" },
      h("h3", { class: "shop-sec", text: t("eco.level", { n: formatNum(me.level) }) }),
      bar,
      h("p", { class: "muted small", text: me.xpNeed ? t("profile.xp", { into: formatNum(me.xpInto), need: formatNum(me.xpNeed) }) : t("profile.maxLevel") }),
      h("p", { class: "small", text: t("profile.stats", { matches: formatNum(me.matches), wins: formatNum(me.wins) }) }),
      me.streak > 1 ? h("p", { class: "small", text: t("profile.streak", { n: formatNum(me.streak) }) }) : null,
      h("p", { class: "small", text: t("profile.cap", { earned: formatNum(me.earned), cap: formatNum(me.dailyCap) }) }),
      me.firstWin ? h("p", { class: "small prof-first", text: t("profile.firstWin") }) : null,
    ),
  );

  // recovery code
  const codeOut = h("div", { class: "rec-out", hidden: true });
  const make = h("button", { class: "btn btn--soft", type: "button" }, icon("key"), h("span", { text: t("profile.recovery.make") }));
  make.addEventListener("click", async () => {
    make.disabled = true;
    try {
      const code = await economy.recoveryCode();
      const copy = h("button", { class: "btn btn--small btn--ghost", type: "button" }, icon("copy"), h("span", { text: t("profile.recovery.copy") }));
      copy.addEventListener("click", () => {
        void navigator.clipboard?.writeText(code).then(() => toast(t("profile.recovery.copied"), "ok", 2000));
      });
      codeOut.replaceChildren(
        h("p", { class: "small", text: t("profile.recovery.code") }),
        h("p", { class: "rec-code", text: code }),
        copy,
        h("p", { class: "muted small", text: t("profile.recovery.once") }),
      );
      codeOut.hidden = false;
    } catch (e) {
      failed(e);
    } finally {
      make.disabled = false;
    }
  });
  const recovery = h("section", { class: "prof-box" },
    h("h3", { class: "shop-sec", text: t("profile.recovery.title") }),
    h("p", { class: "small", text: t("profile.recovery.body") }), make, codeOut);

  // redeem
  const input = h("input", { class: "field rec-in", id: "rec-in", autocomplete: "off", spellcheck: "false", maxlength: 40, placeholder: "INK-XXXXX-XXXXX-XXXXX-XXXXX" });
  const go = h("button", { class: "btn btn--soft", type: "button", text: t("profile.redeem.go") });
  go.addEventListener("click", async () => {
    if (!input.value.trim()) return input.focus();
    go.disabled = true;
    try {
      await economy.redeem(input.value);
      toast(t("profile.redeem.ok"), "ok", 5000);
    } catch (e) {
      failed(e);
    } finally {
      go.disabled = false;
    }
  });
  const redeem = h("section", { class: "prof-box" },
    h("h3", { class: "shop-sec" }, h("label", { for: "rec-in", text: t("profile.redeem.title") })),
    h("div", { class: "rec-row" }, input, go),
    h("p", { class: "muted small", text: t("profile.redeem.warn") }));

  // Discord
  let discord: HTMLElement | null = null;
  if (me.discordReady || me.discord) {
    const btn = me.discord
      ? h("button", { class: "btn btn--ghost btn--small", type: "button", text: t("profile.discord.unlink") })
      : h("button", { class: "btn btn--accent discord-btn", type: "button" }, icon("link"), h("span", { text: t("profile.discord.link") }));
    btn.addEventListener("click", async () => {
      btn.disabled = true;
      try {
        if (me.discord) await economy.discordUnlink();
        else await economy.discordStart();
      } catch (e) {
        failed(e);
        btn.disabled = false;
      }
    });
    let picRow: HTMLElement | null = null;
    if (me.discord && me.pic) {
      const input = h("input", { class: "switch-input", type: "checkbox", role: "switch", props: { checked: me.usePic !== false } });
      input.addEventListener("change", () => void economy.setUsePic(input.checked).catch(failed));
      picRow = h("label", { class: "switch prof-pic" }, input, h("span", { class: "switch-track", "aria-hidden": "true" }), h("span", { class: "switch-label", text: t("profile.discord.usePic") }));
    }
    discord = h("section", { class: "prof-box" },
      h("h3", { class: "shop-sec", text: t("profile.discord.title") }),
      me.discord ? h("p", { class: "small prof-linked" }, icon("check"), h("span", { text: t("profile.discord.isLinked") })) : null,
      h("p", { class: "small", text: t("profile.discord.body") }), picRow, btn);
  }

  // delete
  const del = h("button", { class: "btn btn--ghost btn--small prof-del", type: "button", text: t("profile.delete") });
  confirmTwice(del, () => t("profile.deleteConfirm"), () => {
    void economy.deleteProfile().then(() => {
      toast(t("profile.deleted"), "ok");
      void economy.refresh();
    }, failed);
  });

  return h("div", { class: "profile" }, level, bountyList(me), recovery, discord, redeem,
    h("div", { class: "prof-foot" }, h("span", { class: "muted small mono", text: t("profile.id", { id: me.id }) }), del));
}
