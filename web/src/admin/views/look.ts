import { AVATAR_STYLE_INFO, avatarDataUri, avatarEl, setAvatarStyle } from "../../avatars";
import { sound } from "../../audio";
import { SOUND_EVENTS, type AdminLook, type AnimationLevel, type SoundEvent, type SoundPackInfo } from "../../net/types";
import { api, apiUpload, ApiError, errorMessage, type UploadProgress } from "../api";
import { confirmDialog, h, icon, setText, toast, type View } from "../dom";
import { range, toggleRow } from "../controls";

/** PackInfo as served: the server also sends versioned file URLs for previews. */
type PackInfo = SoundPackInfo & { urls?: Partial<Record<SoundEvent, string>> };
type Look = Omit<AdminLook, "packs"> & { packs: PackInfo[] };

// Mirrors server/internal/look/packs.go (MaxFile, MaxZip).
const MAX_FILE = 10 * 1024 * 1024;
const MAX_ZIP = 100_000_000;
const MAX_PACKS = 20;
const PREVIEW_SEEDS = ["Ada", "Basil", "Coco", "Dmitri", "Eko", "Fern"];

const EVENT_LABEL: Record<SoundEvent, string> = {
  join: "Player joins", leave: "Player leaves", start: "Game starts", reveal: "Prompt reveal",
  tick: "Timer tick (last seconds)", drawEnd: "Drawing ends", vote: "Vote cast", eliminated: "Player ejected",
  night: "Night falls", turn: "Your turn (One Canvas)", chat: "Chat message", win: "You win", lose: "You lose",
  click: "UI click",
};

const ANIMATIONS: [AnimationLevel, string, string][] = [
  ["off", "Off", "Avatars sit still; no decorative motion. Players with reduced motion get this anyway."],
  ["subtle", "Subtle", "Avatars float gently; transitions stay soft."],
  ["lively", "Lively", "Floating plus a bounce when a player draws, chats or votes, and a wobble when voted out."],
];

function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KiB`;
  return `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

/** Zip upload errors, with the limits spelled out for "too large" (from the server or a proxy). */
function zipError(err: unknown): string {
  if (err instanceof ApiError && err.status === 413) {
    return err.code === "too_large"
      ? "That zip is too large: up to 100 MB per zip, 10 MB per sound and 150 MB unpacked."
      : "The upload was refused as too large (over 100 MB, or over the proxy's body limit).";
  }
  return errorMessage(err);
}

let uid = 0;
const nextId = (p: string): string => `${p}-${++uid}`;

/** "Look & sound": avatar style, animation level, active sound pack and pack management. */
export function lookView(): View {
  const status = h("span", { class: "muted small" }, "Loading…");
  const avatarPanel = h("section", { class: "panel", "aria-labelledby": "lk-av" });
  const animStrip = h("div", { class: "lk-anim", role: "group", "aria-labelledby": "lk-anim" });
  const soundPanel = h("section", { class: "panel", "aria-labelledby": "lk-snd" });
  const packsPanel = h("section", { class: "panel", "aria-labelledby": "lk-packs" });
  let alive = true;
  let state: Look | null = null;
  let syncPrefs: () => void = () => {};
  const player = new Audio();
  player.preload = "none";

  async function load(): Promise<void> {
    try {
      const l = await api<Look>("GET", "/look");
      if (!alive) return;
      render(l);
      setText(status, "");
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  function render(l: Look): void {
    state = l;
    sound.setLook(l.look.sounds);
    setAvatarStyle(l.look.avatarStyle);
    renderAvatars(l);
    renderAnimation(l);
    renderSound(l);
    renderPacks(l);
  }

  async function saveLook(patch: Partial<{ avatarStyle: string; animation: AnimationLevel; soundPack: string }>, done: string): Promise<boolean> {
    try {
      const l = await api<Look>("POST", "/look", patch);
      if (alive) render(l);
      toast(done, "ok");
      return true;
    } catch (err) {
      toast(errorMessage(err), "error");
      if (state && alive) render(state); // put the controls back
      return false;
    }
  }

  // ---- avatars ----
  function renderAvatars(l: Look): void {
    const name = `lk-style-${++uid}`;
    const cards = l.avatarStyles.map((id) => {
      const info = AVATAR_STYLE_INFO.find((s) => s.id === id);
      const inputId = nextId("lk-style");
      const input = h("input", { type: "radio", name, id: inputId, value: id, checked: id === l.look.avatarStyle, class: "visually-hidden" });
      input.addEventListener("change", () => {
        if (input.checked) void saveLook({ avatarStyle: id }, `Avatar style set to ${info?.name ?? id}. Players see it right away.`);
      });
      const faces = h("span", { class: "lk-faces", "aria-hidden": "true" });
      for (const seed of PREVIEW_SEEDS) {
        const img = h("img", { class: "lk-face", alt: "", width: 40, height: 40, decoding: "async" });
        faces.appendChild(img);
        void avatarDataUri(id, seed).then((uri) => {
          if (uri.startsWith("data:image/")) img.src = uri;
        }).catch(() => img.classList.add("lk-face--missing"));
      }
      // "Thumbs (DiceBear)" -> name "Thumbs", credit "DiceBear"
      const m = /^(.*?)\s*\((.+)\)$/.exec(info?.name ?? "");
      const title = m?.[1] ?? info?.name ?? id;
      const credit = m?.[2];
      return h("label", { class: "lk-style", for: inputId },
        input,
        h("span", { class: "lk-style__head" },
          h("span", { class: "lk-style__name" }, title),
          h("span", { class: "tag tag--accent lk-style__on" }, "Active")),
        faces,
        h("small", { class: "field__hint" }, info ? `${credit ? `${credit} · ` : ""}${info.license}` : id));
    });
    avatarPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-av" }, "Avatar style"),
        h("span", { class: "muted small" }, "Each player keeps their own seed; the style applies to everyone.")),
      h("fieldset", { class: "lk-styles" }, h("legend", { class: "visually-hidden" }, "Avatar style"), cards),
      animStrip);
  }

  // ---- animation ----
  // Animation lives in a strip under the styles, with a live preview: one avatar (in the
  // active style) doing what players' avatars will do at the chosen level.
  function renderAnimation(l: Look): void {
    const name = `lk-anim-${++uid}`;
    const hint = h("small", { class: "field__hint lk-anim__hint", id: nextId("lk-anim-hint") });
    const demo = h("div", { class: "lk-demo", "data-level": l.look.animation, "aria-hidden": "true" },
      h("span", { class: "lk-demo__shadow" }), avatarEl("Basil", "l"));
    const seg = h("div", { class: "seg lk-seg", role: "radiogroup", "aria-label": "Animation level", "aria-describedby": hint.id });
    for (const [v, label, desc] of ANIMATIONS) {
      const id = nextId("lk-anim");
      const input = h("input", { type: "radio", name, id, value: v, checked: v === l.look.animation });
      input.addEventListener("change", () => {
        if (!input.checked) return;
        setText(hint, desc);
        demo.dataset["level"] = v;
        void saveLook({ animation: v }, `Animation set to ${label.toLowerCase()}.`);
      });
      seg.append(input, h("label", { for: id }, label));
      if (v === l.look.animation) setText(hint, desc);
    }
    animStrip.replaceChildren(
      demo,
      h("div", { class: "lk-anim__text" }, h("h3", { class: "lk-sub", id: "lk-anim" }, "Animation"), hint),
      seg);
  }

  // ---- active pack + local preview volume ----
  function renderSound(l: Look): void {
    const selId = nextId("lk-pack");
    const sel = h("select", { id: selId },
      h("option", { value: "builtin" }, "Built-in (synthesised)"),
      l.packs.map((p) => h("option", { value: p.id }, `${p.name} (${p.files.length}/${SOUND_EVENTS.length} sounds)`)));
    sel.value = l.look.sounds.pack;
    sel.addEventListener("change", () => {
      const label = sel.selectedOptions[0]?.textContent ?? sel.value;
      void saveLook({ soundPack: sel.value }, `Sound pack set to ${label}. Missing events use the built-in sounds.`);
    });

    const muteRow = toggleRow("Mute previews in this browser", {
      checked: sound.muted, hint: "Only affects this console, not the players.",
    });
    const mute = muteRow.el;
    mute.addEventListener("change", () => sound.setMuted(mute.checked));
    const volId = nextId("lk-vol");
    const volR = range({ id: volId, min: 0, max: 100, step: 5, value: Math.round(sound.volume * 100) }, (v) => `${v}%`);
    const vol = volR.el;
    const volOut = h("output", { class: "lk-vol__v", for: volId }, `${vol.value}%`);
    vol.addEventListener("input", () => {
      sound.setVolume(Number(vol.value) / 100);
      setText(volOut, `${vol.value}%`);
    });
    syncPrefs = () => {
      mute.checked = sound.muted;
      if (document.activeElement !== vol) {
        vol.value = String(Math.round(sound.volume * 100));
        volR.sync();
        setText(volOut, `${vol.value}%`);
      }
    };

    const builtinRows = SOUND_EVENTS.map((ev) =>
      h("li", { class: "lk-chip" },
        playButton(ev, () => previewBuiltin(ev)),
        h("span", null, EVENT_LABEL[ev])));

    soundPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-snd" }, "Sound"),
        h("span", { class: "muted small" }, "Players can mute and set their own volume.")),
      h("div", { class: "lk-sound" },
        h("div", { class: "lk-sound__ctl" },
          h("div", { class: "field" }, h("label", { for: selId }, "Active pack"), sel,
            h("small", { class: "field__hint" }, "Events a custom pack doesn't cover use the built-in sound.")),
          muteRow.wrap,
          h("div", { class: "field lk-vol" },
            h("div", { class: "labelrow" }, h("label", { for: volId }, "Preview volume"), volOut),
            volR.wrap)),
        h("div", { class: "lk-sound__events" },
          h("h3", { class: "lk-sub" }, "Built-in sounds", " ", h("span", { class: "muted small" }, `· ${SOUND_EVENTS.length} events, tap to hear`)),
          h("ul", { class: "lk-chips" }, builtinRows))));
  }

  function playButton(ev: SoundEvent, fn: () => void, label = "Play"): HTMLButtonElement {
    return h("button", {
      type: "button", class: "btn btn--sm btn--ghost btn--icon", "aria-label": `${label}: ${EVENT_LABEL[ev]}`, title: label,
      on: { click: fn },
    }, icon("play"));
  }

  function previewBuiltin(ev: SoundEvent): void {
    if (sound.muted) {
      toast("Previews are muted in this browser. Switch off “Mute previews” to listen.", "info");
      return;
    }
    // Play the builtin version even while a custom pack is active.
    const active = state?.look.sounds;
    sound.unlock();
    sound.setLook({ pack: "builtin", version: 0, files: {} });
    sound.play(ev);
    if (active) sound.setLook(active);
  }

  function previewFile(url: string): void {
    if (sound.muted) {
      toast("Previews are muted in this browser. Switch off “Mute previews” to listen.", "info");
      return;
    }
    if (!url.startsWith("/sounds/")) return;
    player.pause();
    player.src = url;
    player.volume = sound.volume;
    void player.play().catch(() => toast("This browser can't play that file.", "error"));
  }

  // ---- pack management ----
  function renderPacks(l: Look): void {
    const nameId = nextId("lk-new");
    const nameIn = h("input", { id: nameId, type: "text", maxlength: 40, autocomplete: "off", placeholder: "e.g. Retro arcade", required: true });
    const createBtn = h("button", { type: "submit", class: "btn btn--primary", disabled: l.packs.length >= MAX_PACKS }, icon("plus"), "Create pack");
    const form = h("form", { class: "row row--wrap" },
      h("div", { class: "field field--inline" }, h("label", { for: nameId }, "New pack"), nameIn), createBtn);
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const name = nameIn.value.trim();
      if (!name) {
        nameIn.focus();
        return;
      }
      createBtn.disabled = true;
      try {
        const r = await api<{ id: string }>("POST", "/sounds/packs", { name });
        nameIn.value = "";
        toast(`Pack “${name}” created (id ${r.id}). Upload sounds below.`, "ok");
        await load();
      } catch (err) {
        toast(err instanceof ApiError && err.code === "bad_name" ? "Pack names are 1–40 characters." : errorMessage(err), "error");
      } finally {
        createBtn.disabled = (state?.packs.length ?? 0) >= MAX_PACKS;
      }
    });

    const full = l.packs.length >= MAX_PACKS;
    const newZone = dropZone({
      title: full ? "Pack limit reached" : "Drop a .zip to make a new pack",
      sub: full ? `Delete a pack to add another (max ${MAX_PACKS}).` : "or click to choose one. The pack is named after the file.",
      disabled: full,
      big: l.packs.length === 0,
      onFile: zipToNewPack,
    });
    const cards = l.packs.map((p) => packCard(p, l));
    const top = l.packs.length
      ? h("div", { class: "lk-packs__top" }, form, newZone)
      : h("div", { class: "lk-empty" },
        h("div", { class: "lk-empty__text" },
          h("span", { class: "lk-empty__icon", "aria-hidden": "true" }, icon("music")),
          h("h3", { class: "lk-sub" }, "No custom packs yet"),
          h("p", { class: "note" }, "Players hear the built-in sounds. Start an empty pack and upload sounds one by one, or drop a zip of files named after the events."),
          form),
        newZone);
    packsPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-packs" }, "Sound packs"),
        h("span", { class: "muted small" }, `${l.packs.length} / ${MAX_PACKS} packs`)),
      h("p", { class: "note" }, "MP3, OGG or WAV, up to 10 MB per sound; zip up to 100 MB. A zip may hold files named after the events (join.mp3, tick.ogg, …) at its top level."),
      h("p", { class: "note lk-hint" }, "Players download a sound the first time it plays — keep sounds short (a few seconds) so phones load them fast."),
      top,
      ...(cards.length ? [h("div", { class: "lk-packs" }, cards)] : []));
  }

  /** A zip drop target that is also a click-to-pick button. */
  function dropZone(o: { title: string; sub: string; disabled?: boolean; big?: boolean; onFile: (f: File, progress: UploadProgress) => Promise<void> }): HTMLElement {
    const input = h("input", { type: "file", accept: ".zip,application/zip", class: "visually-hidden", disabled: o.disabled ?? false });
    const sub = h("span", { class: "lk-drop__sub" }, o.sub);
    const bar = h("span", { class: "lk-drop__bar" });
    const meter = h("span", {
      class: "lk-drop__progress", role: "progressbar", "aria-label": "Upload progress",
      "aria-valuemin": 0, "aria-valuemax": 100, "aria-valuenow": 0, hidden: true,
    }, bar);
    const zone = h("label", { class: o.big ? "lk-drop lk-drop--big" : "lk-drop" },
      input,
      h("span", { class: "lk-drop__icon", "aria-hidden": "true" }, icon("upload")),
      h("span", { class: "lk-drop__text" },
        h("span", { class: "lk-drop__title" }, o.title),
        sub,
        meter));
    // Width goes through the CSSOM (CSP forbids inline style attributes).
    const progress: UploadProgress = (sent, total) => {
      const pct = total > 0 ? Math.min(100, Math.round((sent / total) * 100)) : 0;
      meter.hidden = false;
      meter.setAttribute("aria-valuenow", String(pct));
      bar.style.setProperty("width", `${pct}%`);
      setText(sub, pct >= 100 ? "Uploaded. Checking the sounds…" : `Uploading… ${pct}% (${fmtBytes(sent)} of ${fmtBytes(total)})`);
    };
    if (o.disabled) zone.dataset["disabled"] = "true";
    let busy = false;
    const take = async (f: File | undefined): Promise<void> => {
      if (!f || busy || o.disabled) return;
      if (!/\.zip$/i.test(f.name) && f.type !== "application/zip" && f.type !== "application/x-zip-compressed") {
        toast("That isn't a .zip file.", "error");
        return;
      }
      if (f.size > MAX_ZIP) {
        toast(`That zip is ${fmtBytes(f.size)}; the limit is 100 MB. Split it or shorten the sounds.`, "error");
        return;
      }
      busy = true;
      zone.dataset["busy"] = "true";
      input.disabled = true;
      progress(0, f.size);
      try {
        await o.onFile(f, progress);
      } finally {
        busy = false;
        delete zone.dataset["busy"];
        input.disabled = o.disabled ?? false;
        meter.hidden = true;
        bar.style.setProperty("width", "0%");
        setText(sub, o.sub);
      }
    };
    input.addEventListener("change", () => {
      const f = input.files?.[0];
      input.value = "";
      void take(f);
    });
    let depth = 0;
    zone.addEventListener("dragenter", (e) => {
      e.preventDefault();
      depth++;
      if (!o.disabled) zone.classList.add("is-over");
    });
    zone.addEventListener("dragover", (e) => {
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = o.disabled ? "none" : "copy";
    });
    zone.addEventListener("dragleave", () => {
      depth = Math.max(0, depth - 1);
      if (depth === 0) zone.classList.remove("is-over");
    });
    zone.addEventListener("drop", (e) => {
      e.preventDefault();
      depth = 0;
      zone.classList.remove("is-over");
      void take(e.dataTransfer?.files[0]);
    });
    return zone;
  }

  async function uploadZip(id: string, name: string, f: File, progress: UploadProgress): Promise<boolean> {
    try {
      const r = await apiUpload<{ added: string[]; skipped: string[] }>("POST", `/sounds/packs/${encodeURIComponent(id)}/zip`, f, "application/zip", progress);
      const skipped = r.skipped.length ? ` Ignored: ${r.skipped.slice(0, 5).join(", ")}${r.skipped.length > 5 ? "…" : ""}.` : "";
      toast(`Added ${r.added.length} sound${r.added.length === 1 ? "" : "s"} to “${name}”.${skipped}`, "ok");
      return true;
    } catch (err) {
      toast(zipError(err), "error");
      return false;
    }
  }

  async function zipToNewPack(f: File, progress: UploadProgress): Promise<void> {
    const name = f.name.replace(/\.zip$/i, "").replace(/[_-]+/g, " ").trim().slice(0, 40) || "New pack";
    let id: string;
    try {
      id = (await api<{ id: string }>("POST", "/sounds/packs", { name })).id;
    } catch (err) {
      toast(err instanceof ApiError && err.code === "bad_name" ? "Pack names are 1–40 characters." : errorMessage(err), "error");
      return;
    }
    await uploadZip(id, name, f, progress);
    await load();
  }

  function packCard(p: PackInfo, l: Look): HTMLElement {
    const active = l.look.sounds.pack === p.id;
    const filled = new Set(p.files);

    const zipZone = dropZone({
      title: `Drop a .zip into “${p.name}”`,
      sub: "or click to choose. Files named after events replace those sounds.",
      onFile: async (f, progress) => {
        if (await uploadZip(p.id, p.name, f, progress)) await load();
      },
    });

    const delPack = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Delete pack");
    delPack.addEventListener("click", async () => {
      const body = active
        ? "It's the active pack: players switch to the built-in sounds. The files are removed from the server."
        : "Its sound files are removed from the server.";
      if (!(await confirmDialog({ title: `Delete “${p.name}”?`, body, confirm: "Delete pack", danger: true }))) return;
      delPack.disabled = true;
      try {
        const nl = await api<Look>("DELETE", `/sounds/packs/${encodeURIComponent(p.id)}`);
        toast(`Pack “${p.name}” deleted.`, "ok");
        if (alive) render(nl);
      } catch (err) {
        toast(errorMessage(err), "error");
        delPack.disabled = false;
      }
    });

    const rows = SOUND_EVENTS.map((ev) => {
      const has = filled.has(ev);
      const url = p.urls?.[ev];
      const fileIn = h("input", { type: "file", accept: ".mp3,.ogg,.wav,audio/mpeg,audio/ogg,audio/wav", class: "visually-hidden", tabindex: -1 });
      const up = h("button", { type: "button", class: "btn btn--sm" }, has ? "Replace…" : "Upload…");
      up.setAttribute("aria-label", `${has ? "Replace" : "Upload"} sound: ${EVENT_LABEL[ev]}`);
      up.addEventListener("click", () => fileIn.click());
      fileIn.addEventListener("change", async () => {
        const f = fileIn.files?.[0];
        fileIn.value = "";
        if (!f) return;
        if (f.size > MAX_FILE) {
          toast(`That file is ${fmtBytes(f.size)}; sounds can be up to 10 MB. Keep them to a few seconds.`, "error");
          return;
        }
        up.disabled = true;
        try {
          const nl = await apiUpload<Look>("PUT", `/sounds/packs/${encodeURIComponent(p.id)}/${ev}`, f);
          toast(`${EVENT_LABEL[ev]}: sound saved.`, "ok");
          if (alive) render(nl);
        } catch (err) {
          toast(errorMessage(err), "error");
          up.disabled = false;
        }
      });
      const actions: Node[] = [fileIn, up];
      if (has && url) actions.unshift(playButton(ev, () => previewFile(url)));
      else actions.unshift(playButton(ev, () => previewBuiltin(ev), "Play built-in"));
      if (has) {
        const del = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Remove");
        del.setAttribute("aria-label", `Remove sound: ${EVENT_LABEL[ev]}`);
        del.addEventListener("click", async () => {
          if (!(await confirmDialog({ title: `Remove “${EVENT_LABEL[ev]}” from ${p.name}?`, body: "Players hear the built-in sound for this event instead.", confirm: "Remove sound", danger: true }))) return;
          del.disabled = true;
          try {
            const nl = await api<Look>("DELETE", `/sounds/packs/${encodeURIComponent(p.id)}/${ev}`);
            toast(`${EVENT_LABEL[ev]}: sound removed.`, "ok");
            if (alive) render(nl);
          } catch (err) {
            toast(errorMessage(err), "error");
            del.disabled = false;
          }
        });
        actions.push(del);
      }
      return h("li", { class: "lk-slot", "data-has": has ? "true" : "false" },
        h("span", { class: "lk-slot__name" }, h("span", { class: "lk-ev" }, EVENT_LABEL[ev]),
          h("span", { class: "lk-slot__meta" }, has ? h("span", { class: "tag tag--ok" }, "Custom") : h("span", { class: "tag tag--muted" }, "Built-in"),
            h("span", { class: "mono muted small" }, ev))),
        h("span", { class: "row-actions" }, actions));
    });

    return h("article", { class: "lk-pack", "aria-label": `Sound pack ${p.name}` },
      h("div", { class: "panel__head" },
        h("h3", { class: "lk-sub" }, p.name, " ", h("span", { class: "mono muted small" }, p.id)),
        h("div", { class: "row" },
          active ? h("span", { class: "tag tag--accent" }, "Active") : null,
          h("span", { class: "muted small" }, `${p.files.length}/${SOUND_EVENTS.length} sounds · ${fmtBytes(p.bytes)}`))),
      h("div", { class: "lk-pack__tools" }, zipZone, delPack),
      h("ul", { class: "lk-slots", "aria-label": `Sounds in ${p.name}` }, rows));
  }

  const offSound = sound.onChange(() => syncPrefs());

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Look & sound"),
      h("div", { class: "row" }, status,
        h("button", { type: "button", class: "btn btn--ghost", on: { click: () => void load() } }, icon("refresh"), "Refresh"))),
    avatarPanel,
    soundPanel,
    packsPanel);
  void load();
  return {
    el,
    destroy() {
      alive = false;
      offSound();
      player.pause();
      player.removeAttribute("src");
    },
  };
}
