import type { RoomSummary, Settings } from "../../net/types";
import { api, errorMessage } from "../api";
import { copyText, fmtAgo, h, icon, poll, setText, toast, type View } from "../dom";
import { MODE_LABEL, phaseBadge, settingsForm, tag } from "./common";
import { toggleRow } from "../controls";

type SortKey = "lastActive" | "code" | "players" | "createdAt";

export function joinLink(code: string): string {
  return `${location.origin}/?room=${encodeURIComponent(code)}`;
}

function copyButton(label: string, text: () => string, what: string): HTMLButtonElement {
  return h("button", {
    type: "button", class: "btn btn--ghost btn--sm",
    on: { click: async () => toast((await copyText(text())) ? `${what} copied.` : "Copy failed — select it manually.", "ok") },
  }, icon("copy"), label);
}

export function roomsView(): View {
  let rooms: RoomSummary[] = [];
  let sort: { key: SortKey; dir: 1 | -1 } = { key: "lastActive", dir: -1 };
  let loaded = false;

  // ---- create event room ----
  const form = settingsForm(false);
  const customizeRow = toggleRow("Customize settings", { id: "cr-custom", hint: "Otherwise the server defaults apply." });
  const lockedRow = toggleRow("Locked", { id: "cr-locked", hint: "No new joins until you unlock it." });
  const customize = customizeRow.el;
  const locked = lockedRow.el;
  const settingsWrap = h("div", { class: "create__settings" }, form.el);
  settingsWrap.hidden = true;
  customize.addEventListener("change", () => (settingsWrap.hidden = !customize.checked));
  const result = h("div", { class: "created", "aria-live": "polite" });
  const createBtn = h("button", { type: "submit", class: "btn btn--primary" }, "Create room");
  const createForm = h("form", { class: "create" },
    h("div", { class: "create__opts" }, lockedRow.wrap, customizeRow.wrap),
    settingsWrap,
    h("div", { class: "row" }, createBtn),
    result);
  createForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    createBtn.disabled = true;
    try {
      const body: { locked: boolean; settings?: Settings } = { locked: locked.checked };
      if (customize.checked) body.settings = form.read();
      const { code } = await api<{ code: string }>("POST", "/rooms", body);
      result.replaceChildren(
        h("div", { class: "created__card" },
          h("div", { class: "created__code" },
            h("span", { class: "muted small" }, "Room code"),
            h("span", { class: "code code--xl" }, code)),
          h("div", { class: "created__link" },
            h("span", { class: "muted small" }, "Join link"),
            h("span", { class: "mono" }, joinLink(code))),
          h("div", { class: "row row--wrap" },
            copyButton("Copy code", () => code, "Code"),
            copyButton("Copy link", () => joinLink(code), "Join link"),
            h("a", { href: `#/rooms/${code}`, class: "btn btn--primary btn--sm" }, "Open room"))));
      toast(`Event room ${code} created.`, "ok");
      void refresh();
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      createBtn.disabled = false;
    }
  });
  const createPanel = h("section", { class: "panel", id: "create-panel" }, h("h2", null, "Create event room"),
    h("p", { class: "muted" }, "Admin-hosted: no player is host, only this console starts and steers the game."),
    createForm);
  createPanel.hidden = true;
  const toggleCreate = h("button", {
    type: "button", class: "btn btn--primary", "aria-expanded": "false", "aria-controls": "create-panel",
    on: {
      click: () => {
        createPanel.hidden = !createPanel.hidden;
        toggleCreate.setAttribute("aria-expanded", String(!createPanel.hidden));
        if (!createPanel.hidden) locked.focus();
      },
    },
  }, icon("plus"), "Create event room");

  // ---- test lobby with AI bots ----
  const botsN = h("input", { type: "number", id: "tl-bots", min: 1, max: 12, step: 1, value: 4 });
  const botsLang = h("select", { id: "tl-lang" }, h("option", { value: "en" }, "English"), h("option", { value: "ka" }, "Georgian"));
  const testBtn = h("button", {
    type: "button", class: "btn btn--ghost",
    on: {
      click: async () => {
        testBtn.disabled = true;
        try {
          const n = Math.min(12, Math.max(1, Math.round(Number(botsN.value) || 4)));
          const { code, bots } = await api<{ code: string; bots: number }>("POST", "/testlobby", { bots: n, lang: botsLang.value });
          toast(`Test lobby ${code} created with ${bots} AI bots. Join it, then press Start game.`, "ok");
          window.open(joinLink(code), "_blank", "noopener");
          location.hash = `#/rooms/${code}`;
        } catch (err) {
          toast(errorMessage(err), "error");
        } finally {
          testBtn.disabled = false;
        }
      },
    },
  }, icon("plus"), "Test lobby with AI bots");
  const testRow = h("div", { class: "row row--wrap" },
    h("label", { for: "tl-bots", class: "muted small" }, "Bots"), botsN,
    h("label", { for: "tl-lang", class: "muted small" }, "Language"), botsLang, testBtn);

  // ---- list ----
  const filter = h("input", { type: "search", id: "room-filter", placeholder: "Code or host name", autocomplete: "off" });
  filter.addEventListener("input", () => draw());
  const count = h("span", { class: "muted small" });
  const body = h("tbody");
  const empty = h("p", { class: "empty" });
  const headers: { key: SortKey | null; label: string; cls?: string }[] = [
    { key: "code", label: "Code" }, { key: null, label: "Phase" }, { key: null, label: "Mode" },
    { key: null, label: "Round", cls: "num-col" }, { key: "players", label: "Players", cls: "num-col" },
    { key: null, label: "Host" }, { key: "lastActive", label: "Active" }, { key: "createdAt", label: "Created" },
  ];
  const thead = h("thead");
  function drawHead(): void {
    thead.replaceChildren(h("tr", null, headers.map((c) => {
      if (!c.key) return h("th", { scope: "col", class: c.cls }, c.label);
      const k = c.key;
      const active = sort.key === k;
      return h("th", { scope: "col", class: c.cls, "aria-sort": active ? (sort.dir === 1 ? "ascending" : "descending") : "none" },
        h("button", {
          type: "button", class: "sort",
          on: { click: () => {
            sort = active ? { key: k, dir: sort.dir === 1 ? -1 : 1 } : { key: k, dir: k === "code" ? 1 : -1 };
            drawHead();
            draw();
          } },
        }, c.label, h("span", { class: "sort__dir", "aria-hidden": "true", "data-dir": active ? (sort.dir === 1 ? "asc" : "desc") : "none" })));
    })));
  }
  drawHead();
  const table = h("table", { class: "table table--rows" }, thead, body);

  function draw(fromPoll = false): void {
    const q = filter.value.trim().toLowerCase();
    const list = rooms.filter((r) => !q || r.code.toLowerCase().includes(q) || r.hostName.toLowerCase().includes(q));
    list.sort((a, b) => {
      const k = sort.key;
      const av = a[k];
      const bv = b[k];
      return (typeof av === "string" && typeof bv === "string" ? av.localeCompare(bv) : Number(av) - Number(bv)) * sort.dir;
    });
    setText(count, loaded ? `${list.length} of ${rooms.length} room${rooms.length === 1 ? "" : "s"}` : "Loading…");
    // Don't yank focus from a keyboard user mid-table; the next tick catches up.
    if (fromPoll && body.contains(document.activeElement)) return;
    body.replaceChildren(...list.map((r) => {
      const tr = h("tr", { "data-code": r.code },
        h("td", null, h("a", { href: `#/rooms/${r.code}`, class: "code" }, r.code),
          r.locked ? h("span", { class: "marker", title: "Locked" }, icon("lock"), h("span", { class: "visually-hidden" }, "Locked")) : null),
        h("td", null, phaseBadge(r.phase)),
        h("td", null, MODE_LABEL[r.mode] ?? r.mode),
        h("td", { class: "num-col" }, r.round > 0 ? String(r.round) : "—"),
        h("td", { class: "num-col" }, h("span", null, String(r.connected)), h("span", { class: "muted" }, ` / ${r.players}`)),
        h("td", null, r.adminHosted ? tag("Event", "admin") : r.hostName || h("span", { class: "muted" }, "—")),
        h("td", { class: "muted" }, fmtAgo(r.lastActive)),
        h("td", { class: "muted" }, fmtAgo(r.createdAt)));
      tr.addEventListener("click", (e) => {
        if ((e.target as Element).closest("a,button")) return;
        location.hash = `#/rooms/${r.code}`;
      });
      return tr;
    }));
    table.hidden = list.length === 0;
    empty.hidden = !loaded || list.length > 0;
    setText(empty, rooms.length === 0 ? "No rooms are open. Create an event room to get players in." : "No room matches that filter.");
  }

  async function refresh(): Promise<void> {
    try {
      rooms = await api<RoomSummary[]>("GET", "/rooms");
      loaded = true;
      draw(true);
    } catch (err) {
      setText(count, errorMessage(err));
    }
  }

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Rooms"), h("div", { class: "row row--wrap" }, testRow, toggleCreate)),
    createPanel,
    h("section", { class: "panel" },
      h("div", { class: "toolbar" },
        h("div", { class: "field field--inline" }, h("label", { for: "room-filter" }, "Filter"), filter),
        count),
      table, empty));
  empty.hidden = true;
  const stop = poll(refresh, 2000);
  return { el, destroy: stop };
}
