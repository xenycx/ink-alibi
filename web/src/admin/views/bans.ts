import type { Ban } from "../../net/types";
import { api, errorMessage } from "../api";
import { confirmDialog, fmtAgo, fmtDateTime, h, icon, setText, toast, type View } from "../dom";

const PERMANENT_AFTER_MS = 5 * 365 * 86400_000;

function expiry(b: Ban): string {
  if (b.expiresAt - b.createdAt > PERMANENT_AFTER_MS) return "Permanent";
  const left = b.expiresAt - Date.now();
  if (left <= 0) return "Expired";
  const m = Math.round(left / 60000);
  const rel = m < 60 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`;
  return `${fmtDateTime(b.expiresAt)} (in ${rel})`;
}

export function bansView(): View {
  const status = h("span", { class: "muted small" }, "Loading…");
  const body = h("tbody");
  const empty = h("p", { class: "empty" }, "No active bans. Ban a player from a room's player list, or add one here.");
  const table = h("table", { class: "table" },
    h("thead", null, h("tr", null, ["IP", "Name", "Reason", "Banned", "Expires", ""].map((t) => h("th", { scope: "col" }, t)))),
    body);
  table.hidden = true;
  empty.hidden = true;

  async function load(): Promise<void> {
    try {
      const bans = await api<Ban[]>("GET", "/bans");
      bans.sort((a, b) => b.createdAt - a.createdAt);
      body.replaceChildren(...bans.map((b) => {
        const rm = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Remove");
        rm.addEventListener("click", async () => {
          const who = [b.ip, b.name].filter(Boolean).join(" / ") || "this ban";
          if (!(await confirmDialog({ title: `Lift the ban on ${who}?`, body: "They will be able to join rooms again immediately.", confirm: "Remove ban", danger: true }))) return;
          try {
            await api("DELETE", `/bans/${encodeURIComponent(b.id)}`);
            toast("Ban removed.", "ok");
            void load();
          } catch (err) {
            toast(errorMessage(err), "error");
          }
        });
        return h("tr", null,
          h("td", { class: "mono" }, b.ip || "—"),
          h("td", null, b.name || "—"),
          h("td", { class: "wrap" }, b.reason || h("span", { class: "muted" }, "—")),
          h("td", { class: "muted" }, fmtAgo(b.createdAt)),
          h("td", null, expiry(b)),
          h("td", { class: "actions-col" }, rm));
      }));
      table.hidden = bans.length === 0;
      empty.hidden = bans.length > 0;
      setText(status, `${bans.length} active ban${bans.length === 1 ? "" : "s"}`);
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  // ---- add ban ----
  const ip = h("input", { id: "ban-ip", type: "text", inputmode: "text", autocomplete: "off", spellcheck: "false", placeholder: "203.0.113.7" });
  const name = h("input", { id: "ban-name", type: "text", autocomplete: "off", maxlength: 20, placeholder: "Player name" });
  const minutes = h("input", { id: "ban-min", type: "number", min: 0, max: 5256000, step: 1, value: 1440, required: true });
  const reason = h("input", { id: "ban-reason", type: "text", maxlength: 200, autocomplete: "off" });
  const addBtn = h("button", { type: "submit", class: "btn btn--primary" }, icon("plus"), "Add ban");
  const form = h("form", { class: "grid-fields grid-fields--ban" },
    h("div", { class: "field" }, h("label", { for: "ban-ip" }, "IP address"), ip),
    h("div", { class: "field" }, h("label", { for: "ban-name" }, "Name"), name),
    h("div", { class: "field" }, h("label", { for: "ban-min" }, "Minutes"), minutes, h("small", { class: "field__hint" }, "0 = permanent")),
    h("div", { class: "field" }, h("label", { for: "ban-reason" }, "Reason (optional)"), reason),
    h("div", { class: "field field--end" }, addBtn));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const body: { ip?: string; name?: string; minutes: number; reason?: string } = {
      minutes: Math.max(0, Math.round(Number(minutes.value) || 0)),
    };
    if (ip.value.trim()) body.ip = ip.value.trim();
    if (name.value.trim()) body.name = name.value.trim();
    if (reason.value.trim()) body.reason = reason.value.trim();
    if (!body.ip && !body.name) {
      toast("Enter an IP address, a name, or both.", "error");
      ip.focus();
      return;
    }
    addBtn.disabled = true;
    try {
      await api<Ban>("POST", "/bans", body);
      toast("Ban added. Matching players are refused on their next connection.", "ok");
      ip.value = name.value = reason.value = "";
      void load();
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      addBtn.disabled = false;
    }
  });

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Bans"),
      h("button", { type: "button", class: "btn btn--ghost", on: { click: () => void load() } }, icon("refresh"), "Refresh")),
    h("section", { class: "panel" }, h("h2", null, "Add a ban"), form),
    h("section", { class: "panel" }, h("div", { class: "panel__head" }, h("h2", null, "Active bans"), status), table, empty));
  void load();
  return { el, destroy() {} };
}
