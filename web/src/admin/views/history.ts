import type { MatchRecord } from "../../net/types";
import { api, errorMessage } from "../api";
import { copyText, fmtDateTime, fmtDuration, h, icon, setText, toast, type View } from "../dom";
import { MODE_LABEL } from "./common";
import { avatarEl } from "../../avatars";

// Match records keep names only (no avatar seed), so history faces are seeded by name: stable
// across the console, though not necessarily the face the player picked in game.
function face(name: string, size: "xs" | "s" = "xs"): HTMLElement {
  return avatarEl(`name:${name}`, size);
}

const WINNER: Record<MatchRecord["winner"], string> = { crew: "Crew", impostors: "Impostors", none: "No winner" };
const REASON: Record<string, string> = {
  impostors_caught: "Impostors caught",
  impostors_majority: "Impostor majority",
  round_limit: "Round limit",
  admin_ended: "Ended by admin",
};

function winnersOf(m: MatchRecord): string[] {
  return m.players.filter((p) => p.won).map((p) => p.name);
}

async function copyWinners(m: MatchRecord): Promise<void> {
  const names = winnersOf(m);
  if (names.length === 0) {
    toast("This match has no winners to copy.", "info");
    return;
  }
  const ok = await copyText(names.join("\n"));
  toast(ok ? `Copied ${names.length} winner${names.length === 1 ? "" : "s"} from ${m.code}.` : "Copy failed — open Winners and select the names.", ok ? "ok" : "error");
}

export function historyView(): View {
  const status = h("span", { class: "muted small" }, "Loading…");
  const limit = h("select", { id: "hist-limit" }, [50, 100, 250, 500].map((n) => h("option", { value: n, selected: n === 100 }, `Last ${n}`)));
  limit.addEventListener("change", () => void load());
  const body = h("tbody");
  const empty = h("p", { class: "empty" }, "No finished matches yet. Completed games show up here with their winners.");
  const table = h("table", { class: "table history" },
    h("thead", null, h("tr", null,
      ["Ended", "Room", "Mode", "Result", "Rounds", "Length", "Winners", ""].map((t, i) =>
        h("th", { scope: "col", class: i === 4 ? "num-col" : i === 7 ? "actions-col" : undefined }, t)))),
    body);
  table.hidden = true;
  empty.hidden = true;

  function detailRow(m: MatchRecord, id: string): HTMLTableRowElement {
    const players = [...m.players].sort((a, b) => Number(b.won) - Number(a.won) || a.name.localeCompare(b.name));
    return h("tr", { class: "history__detail", id, hidden: true },
      h("td", { colspan: 8 },
        h("ul", { class: "roster", "aria-label": `Players in ${m.code}` },
          players.map((p) => h("li", { class: p.won ? "roster__p roster__p--won" : "roster__p" },
            face(p.name),
            h("span", { class: "roster__name" }, p.name),
            h("span", { class: `tag tag--${p.role}` }, p.role === "impostor" ? "Impostor" : "Crew"),
            p.infected ? h("span", { class: "tag" }, "Infected") : null,
            p.twin ? h("span", { class: "tag" }, "Twin") : null,
            p.alive ? null : h("span", { class: "tag tag--muted" }, "Out"),
            p.won ? h("span", { class: "tag tag--win" }, "Winner") : null)))));
  }

  async function load(): Promise<void> {
    setText(status, "Loading…");
    try {
      const list = await api<MatchRecord[]>("GET", `/history?limit=${Number(limit.value) || 100}`);
      list.sort((a, b) => b.endedAt - a.endedAt);
      const rows: HTMLTableRowElement[] = [];
      list.forEach((m, i) => {
        const winners = winnersOf(m);
        const detailId = `match-${i}`;
        const toggle = h("button", { type: "button", class: "btn btn--sm", "aria-expanded": "false", "aria-controls": detailId }, "Winners");
        const copy = h("button", { type: "button", class: "btn btn--sm", disabled: winners.length === 0 }, icon("copy"), "Copy winners");
        copy.addEventListener("click", () => void copyWinners(m));
        const detail = detailRow(m, detailId);
        toggle.addEventListener("click", () => {
          detail.hidden = !detail.hidden;
          toggle.setAttribute("aria-expanded", String(!detail.hidden));
          setText(toggle, detail.hidden ? "Winners" : "Hide");
        });
        rows.push(
          h("tr", null,
            h("td", null, fmtDateTime(m.endedAt)),
            h("td", null, h("span", { class: "code" }, m.code)),
            h("td", null, MODE_LABEL[m.mode] ?? m.mode),
            h("td", null, h("span", { class: `tag tag--win-${m.winner}` }, WINNER[m.winner] ?? m.winner),
              h("span", { class: "muted small result-reason" }, REASON[m.reason] ?? m.reason)),
            h("td", { class: "num-col" }, String(m.rounds)),
            h("td", { class: "muted" }, fmtDuration((m.endedAt - m.startedAt) / 1000)),
            h("td", { class: "wrap" }, winners.length
              ? h("span", { class: "winners" },
                h("span", { class: "faces", "aria-hidden": "true" }, winners.slice(0, 5).map((n) => face(n))),
                h("strong", { class: "winners__n" }, String(winners.length)),
                h("span", { class: "winners__names" }, winners.join(", ")))
              : h("span", { class: "muted" }, "—")),
            h("td", { class: "actions-col" }, h("div", { class: "row-actions" }, toggle, copy))),
          detail);
      });
      body.replaceChildren(...rows);
      table.hidden = list.length === 0;
      empty.hidden = list.length > 0;
      setText(status, `${list.length} match${list.length === 1 ? "" : "es"}, newest first`);
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "History"),
      h("div", { class: "row" },
        h("a", { href: "/admin/api/history.csv", class: "btn btn--ghost", download: "inkalibi-history.csv" }, icon("download"), "Download CSV"),
        h("button", { type: "button", class: "btn btn--ghost", on: { click: () => void load() } }, icon("refresh"), "Refresh"))),
    h("section", { class: "panel" },
      h("div", { class: "toolbar" }, h("div", { class: "field field--inline" }, h("label", { for: "hist-limit" }, "Show"), limit), status),
      table, empty));
  void load();
  return { el, destroy() {} };
}
