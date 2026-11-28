import type { LogFrame } from "../../net/codec";
import type { SocketStatus } from "../../net/socket";
import type { AdminAction, RoomDetail, RoomView } from "../../net/types";
import { CanvasView } from "../../canvas/view";
import { ReplayPlayer } from "../../canvas/replay";
import { api, ApiError, errorMessage } from "../api";
import {
  confirmDialog, copyText, fill, fmtAgo, fmtClock, fmtTime, formDialog, h, icon, poll, setText, toast, type View,
} from "../dom";
import { IN_GAME, MODE_LABEL, phaseBadge, settingsForm, tag } from "./common";
import { LiveWall } from "./godview";
import { aiDrawPanel } from "./aidraw";
import { joinLink } from "./rooms";
import { range } from "../controls";
import { avatarEl, setAvatarSeed } from "../../avatars";

type DetailPlayer = RoomDetail["players"][number];

export function roomView(code: string): View {
  let detail: RoomDetail | null = null;
  let live: RoomView | null = null;
  let serverNow: () => number = () => Date.now();
  let gone = false;
  const cleanups: (() => void)[] = [];

  const act = async (a: AdminAction, okMsg: string): Promise<boolean> => {
    try {
      await api("POST", `/rooms/${encodeURIComponent(code)}/action`, a);
      toast(okMsg, "ok");
      void refresh();
      return true;
    } catch (err) {
      toast(errorMessage(err), "error");
      return false;
    }
  };

  // ---------- header ----------
  const phaseSlot = h("span", { class: "rh__phase" });
  const modeEl = h("span", { class: "rh__fact" });
  const roundEl = h("span", { class: "rh__fact" });
  const clockText = h("span", { class: "rh__clock-v" });
  const clockEl = h("span", { class: "rh__clock", role: "timer", "aria-label": "Time left in phase" }, icon("clock"), clockText);
  const markers = h("span", { class: "rh__markers" });
  const liveEl = h("span", { class: "live", "data-status": "connecting" }, h("span", { class: "live__dot", "aria-hidden": "true" }), h("span", { class: "live__text" }, "Connecting"));
  const promptEl = h("dd", null, "—");
  const hintEl = h("dd", null, "—");
  const catEl = h("dd", null, "—");
  const roundStrip = h("dl", { class: "strip", "aria-label": "This round" },
    h("div", null, h("dt", null, "Prompt"), promptEl),
    h("div", null, h("dt", null, "Impostor hint"), hintEl),
    h("div", null, h("dt", null, "Category"), catEl));

  const header = h("header", { class: "rh" },
    h("a", { href: "#/rooms", class: "btn btn--quiet btn--sm rh__back" }, icon("back"), "Rooms"),
    h("div", { class: "rh__main" },
      h("div", { class: "rh__code" }, h("span", { class: "rh__code-k", "aria-hidden": "true" }, "Room"),
        h("h1", { class: "rh__code-v", "aria-label": `Room ${code}` }, code)),
      h("div", { class: "rh__facts" },
        h("div", { class: "rh__line" }, phaseSlot, markers),
        h("div", { class: "rh__line rh__sub" }, roundEl, h("span", { class: "rh__dot", "aria-hidden": "true" }), modeEl)),
      h("button", {
        type: "button", class: "btn btn--ghost btn--sm",
        on: { click: async () => toast((await copyText(joinLink(code))) ? "Join link copied." : "Copy failed.", "ok") },
      }, icon("link"), "Copy join link"),
      h("span", { class: "rh__gap" }),
      liveEl, clockEl),
    roundStrip);

  // ---------- actions ----------
  const btn = (label: string, cls: string, fn: () => void): HTMLButtonElement =>
    h("button", { type: "button", class: `btn ${cls}`, on: { click: fn } }, label);
  const bStart = btn("Start game", "btn--primary", () => void act({ type: "start" }, "Game started."));
  const bSkip = btn("Skip phase", "", () => void act({ type: "skip" }, "Phase skipped."));
  const bEnd = btn("End game", "", async () => {
    if (await confirmDialog({ title: "End the game now?", body: "The game ends with no winner (admin ended). It will not count winners for giveaways.", confirm: "End game", danger: true }))
      void act({ type: "end" }, "Game ended.");
  });
  const bAgain = btn("Back to lobby", "", () => void act({ type: "again" }, "Room is back in the lobby."));
  const bLock = btn("Lock room", "", () => {
    const locked = cur()?.locked ?? false;
    void act({ type: locked ? "unlock" : "lock" }, locked ? "Room unlocked: new players can join." : "Room locked: no new joins.");
  });
  const bClose = btn("Close room", "btn--danger", async () => {
    if (await confirmDialog({ title: `Close room ${code}?`, body: "Everyone is disconnected and the room is deleted. This can't be undone.", confirm: "Close room", danger: true })) {
      if (await act({ type: "close" }, `Room ${code} closed.`)) location.hash = "#/rooms";
    }
  });
  // server-side test bots that play and draw with AI
  const botsPath = `/rooms/${encodeURIComponent(code)}/bots`;
  const bAddBots = btn("Add 2 AI bots", "", async () => {
    try {
      const r = await api<{ bots: number }>("POST", botsPath, { n: 2 });
      toast(`AI bots in the room: ${r.bots}.`, "ok");
      void refresh();
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });
  const bRemoveBots = btn("Remove bots", "", async () => {
    try {
      await api("DELETE", botsPath);
      toast("Test bots left the room.", "ok");
      void refresh();
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });
  const actions = h("div", { class: "actions", role: "toolbar", "aria-label": "Room controls" },
    bStart, bSkip, bEnd, bAgain, h("span", { class: "actions__gap" }), bAddBots, bRemoveBots, bLock, bClose);

  // ---------- live wall ----------
  const wall = new LiveWall(code, {
    onState(room, now) {
      live = room;
      serverNow = now;
      paintHeader();
    },
    onStatus(s: SocketStatus) {
      liveEl.dataset["status"] = s;
      setText(liveEl.querySelector(".live__text") as Element,
        s === "open" ? "Live" : s === "reconnecting" ? "Reconnecting" : s === "connecting" ? "Connecting" : "Offline");
    },
    onReplay(log) {
      showReplay(log);
    },
    onGone(reason) {
      markGone(reason);
    },
  });
  cleanups.push(() => wall.destroy());

  // ---------- chat ----------
  const chatList = h("ol", { class: "chat", "aria-label": "Room chat, all channels" });
  const chatEmpty = h("p", { class: "empty" }, "No messages yet.");
  let lastChatId = -1;
  const noticeInput = h("input", { type: "text", id: "notice", maxlength: 200, placeholder: "Notice to this room", autocomplete: "off" });
  const noticeForm = h("form", { class: "notice" },
    h("label", { for: "notice", class: "visually-hidden" }, "Room notice"), noticeInput,
    h("button", { type: "submit", class: "btn btn--primary" }, "Send notice"));
  noticeForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const text = noticeInput.value.trim();
    if (!text) return;
    if (await act({ type: "notice", text }, "Notice sent to the room.")) noticeInput.value = "";
  });
  // event grant: Golden Nibs / Ink to every player with a profile in this room
  const grantNibs = h("input", { type: "number", id: "grant-nibs", min: 0, max: 100, step: 1, value: 1 });
  const grantInk = h("input", { type: "number", id: "grant-ink", min: 0, max: 10000, step: 50, value: 0 });
  const grantForm = h("form", { class: "notice" },
    h("label", { for: "grant-nibs" }, "Nibs"), grantNibs, h("label", { for: "grant-ink" }, "Ink"), grantInk,
    h("button", { type: "submit", class: "btn btn--ghost" }, icon("economy"), "Grant to room"));
  grantForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const body = { nibs: Math.max(0, Math.round(Number(grantNibs.value) || 0)), ink: Math.max(0, Math.round(Number(grantInk.value) || 0)), note: "room grant" };
    if (!body.nibs && !body.ink) return;
    if (!(await confirmDialog({ title: `Grant to everyone in ${code}?`, body: `${body.nibs} Golden Nibs and ${body.ink} Ink to each player with a profile. This can't be undone from here.`, confirm: "Grant" }))) return;
    try {
      const r = await api<{ granted: number }>("POST", `/rooms/${encodeURIComponent(code)}/grant`, body);
      toast(`Granted to ${r.granted} player${r.granted === 1 ? "" : "s"}.`, "ok");
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });
  const chatPanel = h("section", { class: "panel chatpanel" },
    h("h2", null, "Chat"), chatEmpty, chatList, noticeForm, grantForm);

  function paintChat(d: RoomDetail): void {
    const fresh = d.chat.filter((m) => m.id > lastChatId).sort((a, b) => a.id - b.id);
    if (fresh.length === 0) return;
    const nearBottom = chatList.scrollHeight - chatList.scrollTop - chatList.clientHeight < 40;
    for (const m of fresh) {
      chatList.appendChild(h("li", { class: "chat__msg", "data-channel": m.channel },
        h("time", { class: "chat__time" }, fmtTime(m.ts)),
        h("span", { class: "chat__ch" }, m.channel),
        h("span", { class: "chat__name" }, m.name),
        h("span", { class: "chat__text" }, m.text)));
      lastChatId = m.id;
    }
    while (chatList.childElementCount > 300) chatList.firstElementChild?.remove();
    chatEmpty.hidden = true;
    if (nearBottom) chatList.scrollTop = chatList.scrollHeight;
  }

  // ---------- players ----------
  const pBody = h("tbody");
  const pEmpty = h("p", { class: "empty" }, "No players have joined yet. Share the join link.");
  const pTable = h("table", { class: "table" },
    h("thead", null, h("tr", null,
      ["Slot", "Name", "IP", "Link", "State", "Role", "Chat", "Joined", "Actions"].map((t, i) =>
        h("th", { scope: "col", class: i === 0 ? "num-col" : i === 8 ? "actions-col" : undefined }, t)))),
    pBody);
  interface Row { tr: HTMLTableRowElement; cells: HTMLElement[]; mute: HTMLButtonElement; host: HTMLButtonElement; av: HTMLElement; p: DetailPlayer }
  const rows = new Map<string, Row>();

  function playerRow(p: DetailPlayer): Row {
    const cells = Array.from({ length: 8 }, (_, i) => h("td", { class: i === 0 ? "num-col" : i === 2 ? "mono" : undefined }));
    const row: Row = {
      tr: h("tr"), cells, p,
      mute: h("button", { type: "button", class: "btn btn--sm" }),
      host: h("button", { type: "button", class: "btn btn--sm" }, icon("host"), "Make host"),
      av: avatarEl(p.id, "s", p.id),
    };
    row.mute.addEventListener("click", () => {
      const m = row.p.muted;
      void act({ type: m ? "unmute" : "mute", player: row.p.id }, m ? `${row.p.name} can chat again.` : `${row.p.name} is muted.`);
    });
    row.host.addEventListener("click", () => void act({ type: "host", player: row.p.id }, `${row.p.name} is now host.`));
    const rename = h("button", { type: "button", class: "btn btn--sm" }, "Rename");
    rename.addEventListener("click", async () => {
      const r = await formDialog({
        title: `Rename ${row.p.name}`, confirm: "Rename",
        fields: [{ name: "name", label: "New name", value: row.p.name, maxLength: 20, required: true }],
      });
      if (r && r["name"]?.trim()) void act({ type: "rename", player: row.p.id, text: r["name"].trim() }, "Player renamed.");
    });
    const kick = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Kick");
    kick.addEventListener("click", async () => {
      if (await confirmDialog({ title: `Kick ${row.p.name}?`, body: "They are removed from the room (eliminated if a game is running) and can rejoin with a new name unless the room is locked.", confirm: "Kick", danger: true }))
        void act({ type: "kick", player: row.p.id }, `${row.p.name} was kicked.`);
    });
    const ban = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Ban");
    ban.addEventListener("click", async () => {
      const r = await formDialog({
        title: `Ban ${row.p.name}?`,
        body: `Kicks them and bans IP ${row.p.ip || "(unknown)"} and the name “${row.p.name}”.`,
        confirm: "Ban", danger: true,
        fields: [
          { name: "minutes", label: "Duration (minutes)", type: "number", value: "1440", min: 0, max: 5256000, required: true, hint: "0 = permanent. 1440 = one day." },
          { name: "reason", label: "Reason (optional)", maxLength: 200 },
        ],
      });
      if (!r) return;
      const minutes = Math.max(0, Math.round(Number(r["minutes"]) || 0));
      const a: AdminAction = { type: "ban", player: row.p.id, minutes };
      const reason = r["reason"]?.trim();
      if (reason) a.text = reason;
      void act(a, `${row.p.name} was banned.`);
    });
    row.tr.append(...cells, h("td", { class: "actions-col" }, h("div", { class: "row-actions" }, row.mute, rename, row.host, kick, ban)));
    return row;
  }

  function paintPlayers(d: RoomDetail): void {
    const view = live ?? d.view;
    const seen = new Set<string>();
    const sorted = [...d.players].sort((a, b) => a.slot - b.slot);
    let prev: Element | null = null;
    for (const p of sorted) {
      seen.add(p.id);
      let row = rows.get(p.id);
      if (!row) {
        row = playerRow(p);
        rows.set(p.id, row);
      }
      row.p = p;
      const [cSlot, cName, cIp, cLink, cState, cRole, cChat, cJoined] = row.cells;
      if (cSlot) setText(cSlot, String(p.slot));
      if (cName) {
        setAvatarSeed(row.av, view.players.find((x) => x.id === p.id)?.avatar || p.id);
        row.av.classList.toggle("is-dead", !p.spectator && view.phase !== "lobby" && !p.alive);
        fill(cName, h("span", { class: "who" }, row.av, h("span", { class: "pname" }, p.name), p.id === view.hostId ? tag("Host", "host") : null));
      }
      if (cIp) setText(cIp, p.ip || "—");
      if (cLink) cLink.replaceChildren(p.connected ? tag("Online", "online") : tag("Away", "warn"));
      if (cState) cState.replaceChildren(p.spectator ? tag("Spectator", "muted") : view.phase === "lobby" ? tag("Ready", "muted") : p.alive ? tag("Alive", "ok") : tag("Out", "muted"));
      if (cRole) cRole.replaceChildren(p.role ? tag(p.role === "impostor" ? "Impostor" : "Crew", p.role) : h("span", { class: "muted" }, "—"));
      if (cChat) cChat.replaceChildren(p.muted ? tag("Muted", "warn") : h("span", { class: "muted" }, "On"));
      if (cJoined) setText(cJoined, fmtAgo(p.joinedAt));
      setText(row.mute, p.muted ? "Unmute" : "Mute");
      row.host.hidden = d.adminHosted || p.id === view.hostId;
      const anchor: ChildNode | null = prev ? prev.nextSibling : pBody.firstChild;
      if (anchor !== row.tr) pBody.insertBefore(row.tr, anchor);
      prev = row.tr;
    }
    for (const [id, r] of rows) {
      if (!seen.has(id)) {
        r.tr.remove();
        rows.delete(id);
      }
    }
    pTable.hidden = d.players.length === 0;
    pEmpty.hidden = d.players.length > 0;
    setText(tabPlayers, `Players (${d.players.length})`);
  }

  // ---------- settings ----------
  const sForm = settingsForm(true);
  const sNote = h("p", { class: "note" });
  const sSave = h("button", { type: "submit", class: "btn btn--primary" }, "Save settings");
  const sRevert = h("button", { type: "button", class: "btn btn--ghost" }, "Discard changes");
  const sWrap = h("form", { class: "settings-form" }, sNote, sForm.el, h("div", { class: "row sticky-actions" }, sSave, sRevert));
  sWrap.addEventListener("submit", async (e) => {
    e.preventDefault();
    sSave.disabled = true;
    const settings = sForm.read();
    if (await act({ type: "settings", settings }, "Settings saved.")) sForm.markClean();
    sSave.disabled = false;
  });
  sRevert.addEventListener("click", () => {
    if (detail) sForm.set(detail.settings, (live ?? detail.view).categories);
    appliedSettingsKey = "";
  });

  let appliedSettingsKey = "";
  function paintSettings(d: RoomDetail): void {
    const view = live ?? d.view;
    const key = JSON.stringify([d.settings, view.categories]);
    if (!sForm.dirty && key !== appliedSettingsKey) {
      appliedSettingsKey = key;
      sForm.set(d.settings, view.categories);
    }
    const lobby = view.phase === "lobby";
    sSave.disabled = !lobby;
    setText(sNote, lobby
      ? `Category list is for the saved prompt language. AI: ${view.ai.available ? `${view.ai.status}${view.ai.count ? `, ${view.ai.count} prompts ready` : ""}` : "unavailable"}.`
      : "Settings can only be changed in the lobby. Use Back to lobby after the game, or End game.");
  }

  // ---------- replay ----------
  const rRound = h("select", { id: "replay-round" });
  const rLoad = h("button", { type: "button", class: "btn btn--primary" }, "Load replay");
  const rNote = h("p", { class: "note" });
  const rStage = h("div", { class: "replay" });
  let player: ReplayPlayer | null = null;
  let replayViews: CanvasView[] = [];
  rLoad.addEventListener("click", () => {
    const round = Number(rRound.value);
    if (!round) return;
    setText(rNote, `Loading round ${round}…`);
    wall.requestReplay(round);
  });
  function destroyReplay(): void {
    player?.destroy();
    player = null;
    for (const v of replayViews) v.destroy();
    replayViews = [];
    rStage.replaceChildren();
  }
  cleanups.push(destroyReplay);

  function showReplay(log: LogFrame): void {
    destroyReplay();
    const p = new ReplayPlayer(log);
    player = p;
    const boards = [...p.model.boards().keys()].sort((a, b) => a - b);
    if (boards.length === 0) {
      setText(rNote, `Round ${log.round}: nothing was recorded (empty round, or the log was dropped to save memory).`);
      return;
    }
    setText(rNote, `Round ${log.round} · ${(p.duration / 1000).toFixed(0)} s of drawing.`);
    const names = new Map((detail?.players ?? []).map((x) => [x.slot, x.name] as const));
    const grid = h("div", { class: "wall__grid", "data-size": boards.length === 1 ? "xl" : "m" });
    for (const slot of boards) {
      const c = h("canvas", { class: "tile__canvas", "aria-hidden": "true" });
      replayViews.push(new CanvasView(c, p.model.board(slot)));
      grid.appendChild(h("figure", { class: "tile" }, c,
        h("figcaption", { class: "tile__cap" }, h("span", { class: "tile__name" }, slot === 255 ? "Shared canvas" : names.get(slot) ?? `Slot ${slot}`))));
    }
    const playBtn = h("button", { type: "button", class: "btn btn--primary btn--icon", "aria-label": "Play" }, icon("play"));
    const scrubR = range({ min: 0, max: Math.max(1, Math.round(p.duration)), step: 50, value: 0, "aria-label": "Replay position" }, (v) => fmtClock(v));
    const scrub = scrubR.el;
    const timeEl = h("span", { class: "mono small" });
    const speed = h("select", { "aria-label": "Playback speed" }, [1, 2, 4, 8].map((s) => h("option", { value: s, selected: s === 4 }, `${s}×`)));
    const paint = (ms: number): void => {
      scrub.value = String(Math.round(ms));
      scrubR.sync();
      setText(timeEl, `${fmtClock(ms)} / ${fmtClock(p.duration)}`);
      playBtn.replaceChildren(icon(p.playing ? "pause" : "play"));
      playBtn.setAttribute("aria-label", p.playing ? "Pause" : "Play");
    };
    p.onTick(paint);
    playBtn.addEventListener("click", () => (p.playing ? p.pause() : p.play(Number(speed.value))));
    speed.addEventListener("change", () => {
      if (p.playing) {
        p.pause();
        p.play(Number(speed.value));
      }
    });
    scrub.addEventListener("input", () => p.seek(Number(scrub.value)));
    rStage.append(h("div", { class: "replay__bar" }, playBtn, scrubR.wrap, timeEl, speed), grid);
    p.seek(p.duration); // open on the finished drawings
    paint(p.duration);
  }

  function paintReplayControls(view: RoomView): void {
    const over = view.phase === "gameover";
    rLoad.disabled = !over || view.round < 1;
    rRound.disabled = !over;
    const want = over ? view.round : 0;
    if (rRound.options.length !== want) {
      rRound.replaceChildren(...Array.from({ length: want }, (_, i) => h("option", { value: i + 1 }, `Round ${i + 1}`)));
      if (want > 0) rRound.value = String(want);
    }
    if (!over && !player) setText(rNote, "Replays open once the game is over.");
    else if (over && !player && !rNote.textContent?.startsWith("Loading")) setText(rNote, "Pick a round to watch every canvas being drawn.");
  }

  // ---------- tabs ----------
  const tabPlayers = h("button", { type: "button", role: "tab", id: "tab-players", "aria-controls": "pane-players" }, "Players");
  const tabSettings = h("button", { type: "button", role: "tab", id: "tab-settings", "aria-controls": "pane-settings" }, "Settings");
  const tabReplay = h("button", { type: "button", role: "tab", id: "tab-replay", "aria-controls": "pane-replay" }, "Replay");
  const tabAIDraw = h("button", { type: "button", role: "tab", id: "tab-aidraw", "aria-controls": "pane-aidraw" }, "Draw with AI");
  const aiDraw = aiDrawPanel(code);
  const panes = [
    h("div", { role: "tabpanel", id: "pane-players", "aria-labelledby": "tab-players", class: "pane" }, pTable, pEmpty),
    h("div", { role: "tabpanel", id: "pane-settings", "aria-labelledby": "tab-settings", class: "pane" }, sWrap),
    h("div", { role: "tabpanel", id: "pane-replay", "aria-labelledby": "tab-replay", class: "pane" },
      h("div", { class: "row row--wrap" }, h("label", { for: "replay-round" }, "Round"), rRound, rLoad), rNote, rStage),
    h("div", { role: "tabpanel", id: "pane-aidraw", "aria-labelledby": "tab-aidraw", class: "pane" }, aiDraw.el),
  ];
  const tabs = [tabPlayers, tabSettings, tabReplay, tabAIDraw];
  const select = (i: number, focus = false): void => {
    tabs.forEach((t, j) => {
      t.setAttribute("aria-selected", String(i === j));
      t.tabIndex = i === j ? 0 : -1;
      const pane = panes[j];
      if (pane) pane.hidden = i !== j;
    });
    if (focus) tabs[i]?.focus();
  };
  tabs.forEach((t, i) => {
    t.addEventListener("click", () => select(i));
    t.addEventListener("keydown", (e) => {
      const k = (e as KeyboardEvent).key;
      if (k === "ArrowRight") select((i + 1) % tabs.length, true);
      else if (k === "ArrowLeft") select((i + tabs.length - 1) % tabs.length, true);
      else if (k === "Home") select(0, true);
      else if (k === "End") select(tabs.length - 1, true);
      else return;
      e.preventDefault();
    });
  });
  select(0);

  // ---------- painting ----------
  const cur = (): RoomView | null => live ?? detail?.view ?? null;

  function paintHeader(): void {
    const v = cur();
    if (!v) return;
    phaseSlot.replaceChildren(phaseBadge(v.phase));
    setText(modeEl, MODE_LABEL[v.settings.mode] ?? v.settings.mode);
    setText(roundEl, v.round > 0 ? `Round ${v.round} of ${v.settings.maxRounds}` : "No game yet");
    fill(markers,
      v.locked ? h("span", { class: "tag tag--lock" }, icon("lock"), "Locked") : null,
      v.adminHosted ? tag("Event room", "admin") : null,
    );
    setText(promptEl, v.me.prompt || "—");
    setText(hintEl, v.me.hint || (v.round > 0 && v.settings.hint === "category" ? "(category only)" : "—"));
    setText(catEl, v.me.category || "—");
    roundStrip.hidden = v.phase === "lobby";

    const inGame = IN_GAME.includes(v.phase);
    bStart.disabled = gone || v.phase !== "lobby";
    bSkip.disabled = gone || !inGame;
    bEnd.disabled = gone || !inGame;
    bAgain.disabled = gone || v.phase !== "gameover";
    bLock.disabled = gone;
    bClose.disabled = gone;
    setText(bLock, v.locked ? "Unlock room" : "Lock room");
    paintReplayControls(v);
    tickClock();
  }

  function tickClock(): void {
    const v = cur();
    if (!v || !v.deadline) {
      setText(clockText, "");
      clockEl.hidden = true;
      return;
    }
    clockEl.hidden = false;
    const now = live ? serverNow() : Date.now();
    const left = v.deadline - now;
    setText(clockText, fmtClock(left));
    clockEl.classList.toggle("rh__clock--low", left < 10_000);
  }
  const clockTimer = setInterval(tickClock, 250);
  cleanups.push(() => clearInterval(clockTimer));

  function markGone(reason: string): void {
    if (gone) return;
    gone = true;
    stopPoll();
    wall.socket.close();
    goneBanner.hidden = false;
    setText(goneText, reason);
    paintHeader();
  }
  const goneText = h("span");
  const goneBanner = h("div", { class: "callout callout--danger", role: "alert" }, goneText, " ", h("a", { href: "#/rooms", class: "link" }, "Back to rooms"));
  goneBanner.hidden = true;

  async function refresh(): Promise<void> {
    if (gone) return;
    try {
      const d = await api<RoomDetail>("GET", `/rooms/${encodeURIComponent(code)}`);
      detail = d;
      paintHeader();
      paintPlayers(d);
      paintChat(d);
      paintSettings(d);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) markGone(`Room ${code} doesn't exist (it may have been closed or emptied).`);
      else toast(errorMessage(err), "error");
    }
  }

  const el = h("div", { class: "page page--room" },
    header, goneBanner, actions,
    h("div", { class: "room-live" }, h("section", { class: "panel" }, wall.el), chatPanel),
    h("section", { class: "panel" },
      h("div", { class: "tabs", role: "tablist", "aria-label": "Room details" }, ...tabs),
      ...panes));

  const stopPoll = poll(refresh, 2000);
  cleanups.push(stopPoll);
  // Draw with AI status: fast while its tab is open.
  const stopAIPoll = poll(async () => {
    if (!gone && tabAIDraw.getAttribute("aria-selected") === "true") await aiDraw.refresh();
  }, 700);
  cleanups.push(stopAIPoll);
  tabAIDraw.addEventListener("click", () => void aiDraw.refresh());
  return {
    el,
    destroy() {
      for (const f of cleanups) f();
    },
  };
}
