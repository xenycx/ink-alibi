// Discord sign-in: the OAuth app players use to link their profile and carry it to other
// devices (economy/discord.go). Lives on the Server page with the other app credentials.
import type { AdminEconomy } from "../../net/types";
import { api, ApiError, errorMessage } from "../api";
import { confirmDialog, h, setText, toast } from "../dom";

export function discordPanel(): { el: HTMLElement; load(): Promise<void> } {
  const dId = h("input", { id: "dc-id", type: "text", inputmode: "numeric", autocomplete: "off", maxlength: 32 });
  const dSecret = h("input", { id: "dc-secret", type: "password", autocomplete: "off", maxlength: 128, placeholder: "Leave empty to keep the saved secret" });
  const dSave = h("button", { type: "submit", class: "btn btn--primary" }, "Save Discord app");
  const dClear = h("button", { type: "button", class: "btn btn--danger-ghost" }, "Remove");
  const dState = h("p", { class: "muted small" }, "Loading…");
  const callback = `${location.origin}/api/auth/discord/callback`;
  const form = h("form", { class: "eco-form eco-row" },
    h("div", { class: "field" }, h("label", { for: "dc-id" }, "Client ID"), dId),
    h("div", { class: "field" }, h("label", { for: "dc-secret" }, "Client secret"), dSecret),
    h("div", { class: "eco-btns" }, dSave, dClear));
  const help = h("p", { class: "small" }, "In the Discord Developer Portal → your app → OAuth2, add this redirect: ", h("span", { class: "mono" }, callback));

  function apply(e: AdminEconomy): void {
    form.hidden = help.hidden = false;
    dId.disabled = dSecret.disabled = dSave.disabled = e.discord.fromEnv;
    dClear.hidden = e.discord.fromEnv || !e.discord.clientId;
    if (!dId.value) dId.value = e.discord.clientId;
    setText(dState, e.discord.fromEnv
      ? "Set by environment (DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET)."
      : e.discord.ready ? "Discord sign-in is on." : "Not set up: players use recovery codes only.");
  }

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    dSave.disabled = true;
    try {
      apply(await api<AdminEconomy>("POST", "/economy/discord", { clientId: dId.value.trim(), clientSecret: dSecret.value.trim() }));
      dSecret.value = "";
      toast("Discord app saved.", "ok");
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      dSave.disabled = false;
    }
  });
  dClear.addEventListener("click", async () => {
    if (!(await confirmDialog({ title: "Remove the Discord app?", body: "Players can no longer link or sign in with Discord. Existing links are kept.", confirm: "Remove", danger: true }))) return;
    try {
      apply(await api<AdminEconomy>("POST", "/economy/discord", { clear: true }));
      dId.value = "";
      toast("Discord app removed.", "ok");
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });

  async function load(): Promise<void> {
    try {
      apply(await api<AdminEconomy>("GET", "/economy"));
    } catch (err) {
      // Discord links player profiles, so it needs the economy database.
      form.hidden = help.hidden = true;
      setText(dState, err instanceof ApiError && err.status === 404 ? "Needs the player economy, which isn't running on this server." : errorMessage(err));
    }
  }

  const el = h("section", { class: "panel", "aria-labelledby": "srv-discord" },
    h("h2", { id: "srv-discord" }, "Discord sign-in"),
    h("p", { class: "note" }, "Players link Discord to keep their profile (Ink, items, level) on every device and to use their Discord picture."),
    dState, help, form);
  return { el, load };
}
