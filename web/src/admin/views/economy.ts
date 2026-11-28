// Economy: switch, event multiplier, daily cap, Discord app, profile lookup with grants /
// freeze, and a database backup. Room grants (events) live on the room page.
import type { AdminEconomy, AdminProfile } from "../../net/types";
import { api, errorMessage } from "../api";
import { confirmDialog, fmtAgo, fmtDateTime, h, icon, setText, toast, type View } from "../dom";
import { shopItemsPanel } from "./shopitems";

const fmt = new Intl.NumberFormat("en");

function mib(n: number): string {
  return n < 1 << 20 ? `${Math.max(1, Math.round(n / 1024))} KiB` : `${(n / (1 << 20)).toFixed(1)} MiB`;
}

export function economyView(): View {
  const status = h("span", { class: "muted small" }, "Loading…");
  const statEls = new Map<string, HTMLElement>();
  const statDefs: { key: string; label: string; get: (e: AdminEconomy) => string }[] = [
    { key: "profiles", label: "Profiles", get: (e) => fmt.format(e.stats.profiles) },
    { key: "active", label: "Active (7 days)", get: (e) => fmt.format(e.stats.active7d) },
    { key: "ink", label: "Ink held", get: (e) => fmt.format(e.stats.inkTotal) },
    { key: "nibs", label: "Golden Nibs held", get: (e) => fmt.format(e.stats.nibsTotal) },
    { key: "today", label: "Ink paid today", get: (e) => fmt.format(e.stats.inkToday) },
    { key: "spent", label: "Ink spent today", get: (e) => fmt.format(e.stats.spentToday) },
    { key: "linked", label: "Discord linked", get: (e) => fmt.format(e.stats.linked) },
    { key: "db", label: "Database", get: (e) => mib(e.stats.dbBytes) },
  ];
  const stats = h("dl", { class: "stats eco-stats", "aria-label": "Economy numbers" },
    statDefs.map((d) => {
      const v = h("dd", { class: "stats__v" }, "–");
      statEls.set(d.key, v);
      return h("div", { class: "stats__item" }, h("dt", { class: "stats__k" }, d.label), v);
    }));

  // ---- settings ----
  const enabled = h("input", { id: "eco-on", type: "checkbox", role: "switch", class: "tgl switch__input", "aria-describedby": "eco-on-hint" });
  const enabledState = h("span", { class: "switch__state" });
  const mult = h("input", { id: "eco-mult", type: "number", min: 0.5, max: 5, step: 0.5 });
  const cap = h("input", { id: "eco-cap", type: "number", min: 50, max: 100000, step: 50 });
  const save = h("button", { type: "submit", class: "btn btn--primary" }, "Save");
  const settings = h("form", { class: "eco-form eco-settings" },
    h("div", { class: "switch eco-switch" }, h("label", { for: "eco-on", class: "switch__label" }, "Player economy"), enabled, enabledState,
      h("small", { class: "field__hint", id: "eco-on-hint" }, "Off: matches pay nothing and the shop is closed. Profiles and items are kept.")),
    h("div", { class: "field" }, h("label", { for: "eco-mult" }, "Ink multiplier"), mult,
      h("small", { class: "field__hint" }, "2 = double Ink weekend. Scales match and stamp Ink (not bounties or level rewards).")),
    h("div", { class: "field" }, h("label", { for: "eco-cap" }, "Daily match Ink cap"), cap,
      h("small", { class: "field__hint" }, "Most Ink one profile can earn from matches and stamps per day (Tbilisi time).")),
    h("div", { class: "eco-form__end" }, save));
  enabled.addEventListener("change", () => setText(enabledState, enabled.checked ? "On" : "Off"));
  settings.addEventListener("submit", async (e) => {
    e.preventDefault();
    save.disabled = true;
    try {
      apply(await api<AdminEconomy>("POST", "/economy", { enabled: enabled.checked, multiplier: Number(mult.value), dailyCap: Math.round(Number(cap.value)) }));
      toast("Economy settings saved.", "ok");
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      save.disabled = false;
    }
  });

  // ---- Discord ----
  const dId = h("input", { id: "dc-id", type: "text", inputmode: "numeric", autocomplete: "off", maxlength: 32 });
  const dSecret = h("input", { id: "dc-secret", type: "password", autocomplete: "off", maxlength: 128, placeholder: "Leave empty to keep the saved secret" });
  const dSave = h("button", { type: "submit", class: "btn btn--primary" }, "Save Discord app");
  const dClear = h("button", { type: "button", class: "btn btn--danger-ghost" }, "Remove");
  const dState = h("p", { class: "muted small" });
  const callback = `${location.origin}/api/auth/discord/callback`;
  const discord = h("form", { class: "eco-form eco-row" },
    h("div", { class: "field" }, h("label", { for: "dc-id" }, "Client ID"), dId),
    h("div", { class: "field" }, h("label", { for: "dc-secret" }, "Client secret"), dSecret),
    h("div", { class: "eco-btns" }, dSave, dClear));
  discord.addEventListener("submit", async (e) => {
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

  // ---- profile lookup ----
  const pid = h("input", { id: "eco-pid", type: "text", autocomplete: "off", spellcheck: "false", maxlength: 16, placeholder: "16-character profile id" });
  const lookBtn = h("button", { type: "submit", class: "btn btn--primary" }, "Look up");
  const out = h("div", { class: "eco-profile" });
  const lookup = h("form", { class: "eco-form eco-lookup" },
    h("div", { class: "field" }, h("label", { for: "eco-pid" }, "Profile id"), h("div", { class: "eco-inline" }, pid, lookBtn),
      h("small", { class: "field__hint" }, "Players see it at the bottom of Shop & Locker → Profile. Match history lists it per player.")));
  const showProfile = (p: AdminProfile): void => {
    const ink = h("input", { id: "g-ink", type: "number", step: 10, value: 0 });
    const nibs = h("input", { id: "g-nibs", type: "number", step: 1, value: 0 });
    const note = h("input", { id: "g-note", type: "text", maxlength: 80, placeholder: "Reason (kept in the ledger)" });
    const grant = h("button", { type: "submit", class: "btn btn--primary" }, icon("coin"), "Grant");
    const form = h("form", { class: "eco-form eco-grant" },
      h("div", { class: "field" }, h("label", { for: "g-ink" }, "Ink"), ink),
      h("div", { class: "field" }, h("label", { for: "g-nibs" }, "Golden Nibs"), nibs),
      h("div", { class: "field" }, h("label", { for: "g-note" }, "Note"), note),
      h("div", { class: "eco-btns" }, grant));
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      try {
        showProfile(await api<AdminProfile>("POST", `/economy/profiles/${p.id}/grant`, { ink: Math.round(Number(ink.value)), nibs: Math.round(Number(nibs.value)), note: note.value }));
        toast("Done. Negative values take away (never below zero).", "ok");
      } catch (err) {
        toast(errorMessage(err), "error");
      }
    });
    const freeze = h("button", { type: "button", class: p.frozen ? "btn btn--ghost" : "btn btn--danger-ghost" }, p.frozen ? "Unfreeze" : "Freeze");
    freeze.addEventListener("click", async () => {
      try {
        showProfile(await api<AdminProfile>("POST", `/economy/profiles/${p.id}/freeze`, { frozen: !p.frozen }));
      } catch (err) {
        toast(errorMessage(err), "error");
      }
    });
    const ledger = h("table", { class: "table" },
      h("thead", null, h("tr", null, ["When", "What", "Ink", "Nibs", "Ref"].map((x) => h("th", { scope: "col" }, x)))),
      h("tbody", null, p.ledger.map((l) => h("tr", null,
        h("td", { class: "muted" }, fmtAgo(l.at)), h("td", null, l.kind), h("td", { class: "mono" }, fmt.format(l.ink)),
        h("td", { class: "mono" }, fmt.format(l.nibs)), h("td", { class: "wrap muted" }, l.ref)))));
    const parts: (HTMLElement | null)[] = [
      h("dl", { class: "stats" },
        [["Level", String(p.level)], ["Ink", fmt.format(p.ink)], ["Nibs", fmt.format(p.nibs)], ["Matches", `${p.matches} (${p.wins} wins)`],
          ["Items", String(p.owned.length)], ["Discord", p.discord ? "Linked" : "—"], ["Created", fmtDateTime(p.createdAt)]].map(([k, v]) =>
          h("div", { class: "stats__item" }, h("dt", { class: "stats__k" }, k ?? ""), h("dd", { class: "stats__v" }, v ?? "")))),
      p.frozen ? h("p", { class: "tag tag--accent" }, "Frozen: no earning or buying") : null,
      form,
      h("div", { class: "row" }, freeze),
      h("h3", null, "Last 50 ledger entries"),
      p.ledger.length ? ledger : h("p", { class: "empty" }, "Nothing yet."),
    ];
    out.replaceChildren(...parts.filter((x): x is HTMLElement => !!x));
  };
  lookup.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      showProfile(await api<AdminProfile>("GET", `/economy/profiles/${encodeURIComponent(pid.value.trim().toLowerCase())}`));
    } catch (err) {
      out.replaceChildren(h("p", { class: "empty" }, errorMessage(err)));
    }
  });

  function apply(e: AdminEconomy): void {
    for (const d of statDefs) setText(statEls.get(d.key) ?? h("span"), d.get(e));
    enabled.checked = e.stats.enabled;
    setText(enabledState, e.stats.enabled ? "On" : "Off");
    if (document.activeElement !== mult) mult.value = String(e.stats.multiplier);
    if (document.activeElement !== cap) cap.value = String(e.stats.dailyCap);
    dId.disabled = dSecret.disabled = dSave.disabled = e.discord.fromEnv;
    dClear.hidden = e.discord.fromEnv || !e.discord.clientId;
    if (!dId.value) dId.value = e.discord.clientId;
    setText(dState, e.discord.fromEnv
      ? "Set by environment (DISCORD_CLIENT_ID / DISCORD_CLIENT_SECRET)."
      : e.discord.ready ? "Discord sign-in is on." : "Not set up: players use recovery codes only.");
    setText(status, `Updated ${fmtAgo(Date.now())}`);
  }

  async function load(): Promise<void> {
    try {
      apply(await api<AdminEconomy>("GET", "/economy"));
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  const items = shopItemsPanel();
  void items.load();
  const backup = h("a", { class: "btn btn--ghost", href: "/admin/api/economy/backup", download: "" }, icon("download"), "Download backup");
  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Economy"),
      h("button", { type: "button", class: "btn btn--ghost", on: { click: () => void load() } }, icon("refresh"), "Refresh")),
    h("section", { class: "panel" }, h("div", { class: "panel__head" }, h("h2", null, "Overview"), status), stats),
    h("section", { class: "panel" }, h("h2", null, "Settings"), settings),
    h("section", { class: "panel" }, h("h2", null, "Discord sign-in"), dState,
      h("p", { class: "small" }, "In the Discord Developer Portal → your app → OAuth2, add this redirect: ", h("span", { class: "mono" }, callback)),
      discord),
    items.el,
    h("div", { class: "eco-pair" },
      h("section", { class: "panel" }, h("h2", null, "Find a profile"), lookup, out),
      h("section", { class: "panel" }, h("h2", null, "Backup"),
        h("p", { class: "small" }, "A consistent copy of economy.db (profiles, items, ledger). Restore by stopping the server and replacing the file in the data folder."),
        backup)));
  void load();
  return { el, destroy() {} };
}
