import type { AdminStats, RoomSummary } from "../../net/types";
import { api, errorMessage } from "../api";
import { fmtAgo, fmtDuration, h, poll, setText, toast, type View } from "../dom";
import { MODE_LABEL, phaseBadge } from "./common";

export function overviewView(): View {
  // ---- live numbers ----
  const statDefs: { key: string; label: string; get: (s: AdminStats) => string }[] = [
    { key: "rooms", label: "Rooms", get: (s) => String(s.rooms) },
    { key: "players", label: "Players", get: (s) => String(s.players) },
    { key: "games", label: "Games played", get: (s) => String(s.gamesPlayed) },
    { key: "up", label: "Uptime", get: (s) => fmtDuration(s.uptimeSec) },
  ];
  // process health (heap, sockets, goroutines, AI calls) lives under Server.
  const statEls = new Map<string, HTMLElement>();
  const stats = h("dl", { class: "stats", "aria-label": "Live numbers" },
    statDefs.map((d) => {
      const v = h("dd", { class: "stats__v" }, "–");
      statEls.set(d.key, v);
      return h("div", { class: "stats__item", "data-key": d.key }, h("dt", { class: "stats__k" }, d.label), v);
    }));
  const updated = h("span", { class: "muted small" }, "Loading…");

  // ---- switches ----
  const sw = (label: string, hint: string, onChange: (on: boolean) => Promise<void>) => {
    const id = `sw-${label.replace(/\W/g, "")}`;
    const input = h("input", { id, type: "checkbox", role: "switch", class: "tgl switch__input" });
    const state = h("span", { class: "switch__state" });
    const hintEl = h("small", { class: "field__hint", id: `${id}-hint` }, hint);
    input.setAttribute("aria-describedby", hintEl.id);
    input.addEventListener("change", async () => {
      const want = input.checked;
      input.disabled = true;
      try {
        await onChange(want);
      } catch (err) {
        input.checked = !want;
        toast(errorMessage(err), "error");
      } finally {
        input.disabled = false;
        setText(state, input.checked ? "On" : "Off");
      }
    });
    const wrap = h("div", { class: "switch" },
      h("label", { for: id, class: "switch__label" }, label), input, state, hintEl);
    return { wrap, input, state, hintEl };
  };
  const creation = sw("Room creation", "When off, players can still join existing rooms, but nobody can create one.", async (on) => {
    const s = await api<AdminStats>("POST", "/config", { creationOpen: on });
    applyStats(s);
    toast(on ? "Room creation is open." : "Room creation is closed.", "ok");
  });
  const aiSw = sw("AI prompts", "Lets hosts generate themed prompts.", async (on) => {
    const s = await api<AdminStats>("POST", "/config", { aiEnabled: on });
    applyStats(s);
    toast(on ? "AI prompts enabled." : "AI prompts disabled.", "ok");
  });

  // ---- announcement ----
  const annInput = h("textarea", { id: "ann", rows: 2, maxlength: 200, placeholder: "Giveaway starts at 20:00 — join room ABCD!" });
  const annCount = h("small", { class: "field__hint" }, "0 / 200");
  const preview = h("div", { class: "banner-preview", "aria-hidden": "true" });
  const previewText = h("span", null);
  preview.appendChild(previewText);
  const liveAnn = h("p", { class: "ann__live" });
  const annSet = h("button", { type: "submit", class: "btn btn--primary" }, "Broadcast");
  const annClear = h("button", { type: "button", class: "btn btn--ghost" }, "Clear banner");
  const syncPreview = (): void => {
    const t = annInput.value.trim();
    setText(annCount, `${annInput.value.length} / 200`);
    setText(previewText, t || "Banner preview");
    preview.classList.toggle("banner-preview--empty", !t);
  };
  annInput.addEventListener("input", syncPreview);
  const sendAnn = async (text: string): Promise<void> => {
    annSet.disabled = annClear.disabled = true;
    try {
      await api("POST", "/announce", { text });
      toast(text ? "Banner broadcast to every player." : "Banner cleared.", "ok");
      if (!text) annInput.value = "";
      syncPreview();
      await refresh();
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      annSet.disabled = annClear.disabled = false;
    }
  };
  const annForm = h("form", { class: "ann" },
    h("div", { class: "field" }, h("label", { for: "ann" }, "Message"), annInput, annCount),
    h("div", { class: "field" }, h("span", { class: "field__label" }, "Players will see"), preview),
    h("div", { class: "row" }, annSet, annClear));
  annForm.addEventListener("submit", (e) => {
    e.preventDefault();
    const t = annInput.value.trim();
    if (!t) {
      toast("Write a message first, or use Clear banner.", "info");
      annInput.focus();
      return;
    }
    void sendAnn(t);
  });
  annClear.addEventListener("click", () => void sendAnn(""));
  syncPreview();

  // ---- active rooms ----
  const roomsBody = h("tbody");
  const roomsEmpty = h("p", { class: "empty" }, "No rooms right now. Create an event room from Rooms.");
  const roomsTable = h("table", { class: "table" },
    h("thead", null, h("tr", null, h("th", { scope: "col" }, "Code"), h("th", { scope: "col" }, "Phase"),
      h("th", { scope: "col" }, "Mode"), h("th", { scope: "col", class: "num-col" }, "Players"),
      h("th", { scope: "col" }, "Host"), h("th", { scope: "col" }, "Active"))),
    roomsBody);

  let lastStats: AdminStats | null = null;
  function applyStats(s: AdminStats): void {
    lastStats = s;
    for (const d of statDefs) {
      const el = statEls.get(d.key);
      if (el) setText(el, d.get(s));
    }
    if (!creation.input.disabled) creation.input.checked = s.creationOpen;
    setText(creation.state, s.creationOpen ? "On" : "Off");
    if (!aiSw.input.disabled) aiSw.input.checked = s.aiEnabled;
    setText(aiSw.state, s.aiEnabled ? "On" : "Off");
    if (!s.aiAvailable) {
      aiSw.input.disabled = true;
      setText(aiSw.hintEl, "Unavailable: the server has no DEEPSEEK_API_KEY.");
    }
    setText(liveAnn, s.announcement ? `Live now: “${s.announcement}”` : "No banner is showing.");
    liveAnn.classList.toggle("ann__live--on", !!s.announcement);
  }

  async function refresh(): Promise<void> {
    try {
      const [s, rooms] = await Promise.all([api<AdminStats>("GET", "/stats"), api<RoomSummary[]>("GET", "/rooms")]);
      applyStats(s);
      setText(updated, `Updated ${new Date().toLocaleTimeString()}`);
      updated.classList.remove("is-error");
      const top = [...rooms].sort((a, b) => b.lastActive - a.lastActive).slice(0, 8);
      if (!roomsBody.contains(document.activeElement)) roomsBody.replaceChildren(
        ...top.map((r) =>
          h("tr", null,
            h("td", null, h("a", { href: `#/rooms/${r.code}`, class: "code" }, r.code)),
            h("td", null, phaseBadge(r.phase)),
            h("td", null, MODE_LABEL[r.mode] ?? r.mode),
            h("td", { class: "num-col" }, `${r.connected}/${r.players}`),
            h("td", null, r.adminHosted ? h("span", { class: "tag tag--admin" }, "Event") : r.hostName || "—"),
            h("td", { class: "muted" }, fmtAgo(r.lastActive)))),
      );
      roomsTable.hidden = top.length === 0;
      roomsEmpty.hidden = top.length > 0;
    } catch (err) {
      setText(updated, lastStats ? `Stale — ${errorMessage(err)}` : errorMessage(err));
      updated.classList.add("is-error");
    }
  }

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Overview"), updated),
    // numbers + switches stacked on the left, the banner on the right: two columns of equal height
    h("div", { class: "cols" },
      h("div", { class: "stack" },
        h("section", { class: "panel", "aria-label": "Live numbers" }, stats),
        h("section", { class: "panel stack__grow" }, h("h2", null, "Switches"), creation.wrap, aiSw.wrap)),
      h("section", { class: "panel" }, h("h2", null, "Announcement banner"), liveAnn, annForm)),
    h("section", { class: "panel" },
      h("div", { class: "panel__head" }, h("h2", null, "Most recently active rooms"), h("a", { href: "#/rooms", class: "link" }, "All rooms")),
      roomsTable, roomsEmpty),
  );
  roomsTable.hidden = true;
  roomsEmpty.hidden = true;
  const stop = poll(refresh, 2000);
  return { el, destroy: stop };
}
